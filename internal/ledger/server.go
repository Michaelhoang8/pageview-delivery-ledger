package ledger

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Michaelhoang8/pageview-delivery-ledger/fingers"
)

//go:embed web/*
var assets embed.FS

type Server struct {
	Engine      *Engine
	Client      *ClickHouse
	Host        string
	EvidenceDir string
	token       string
	uploads     chan struct{}
	wake        chan struct{}
}

func NewServer(engine *Engine, client *ClickHouse, host, evidenceDir string) (*Server, error) {
	ip, port, err := net.SplitHostPort(host)
	if err != nil || ip != "127.0.0.1" || port == "" {
		return nil, fail("loopback_listener_required", 400)
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	return &Server{Engine: engine, Client: client, Host: host, EvidenceDir: evidenceDir,
		token: hex.EncodeToString(secret), uploads: make(chan struct{}, 2), wake: make(chan struct{}, 1)}, nil
}

// Worker is the only background processor. Accepted work outlives a disconnected
// HTTP request. Each wake attempts pending deliveries once; dependency failures
// remain durable and require an explicit retry, avoiding unbounded retry storms.
func (s *Server) Worker(ctx context.Context) {
	// A receipt survives a crash immediately before best-effort stage deletion.
	// Startup cleanup is bounded by both the ledger's 128-record cap and a shared
	// ten-second deadline; failure leaves an owned orphan for the next restart.
	cleanup, cancelCleanup := context.WithTimeout(ctx, 10*time.Second)
	all, _, _, snapshotErr := s.Engine.Store.Snapshot()
	if snapshotErr == nil {
		for _, delivery := range all {
			if cleanup.Err() != nil {
				break
			}
			if terminal(delivery.State) {
				_ = s.Engine.Database.DropStage(cleanup, delivery.Stage)
			}
		}
	}
	cancelCleanup()
	s.notify()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
			all, _, _, err := s.Engine.Store.Snapshot()
			if err != nil {
				continue
			}
			for _, d := range all {
				if terminal(d.State) {
					continue
				}
				attempt, cancel := context.WithTimeout(ctx, 90*time.Second)
				_, _ = s.Engine.Process(attempt, d.Key)
				cancel()
			}
		}
	}
}
func (s *Server) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func responseJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func responseError(w http.ResponseWriter, err error) {
	status := 503
	var typed *Failure
	if errors.As(err, &typed) {
		status = typed.Status
	}
	responseJSON(w, status, map[string]string{"error": ErrorCode(err)})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	if r.Host != s.Host || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+s.Host) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		responseError(w, fail("origin_rejected", 403))
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		responseError(w, fail("method_not_allowed", 405))
		return
	}
	if r.Method == http.MethodPost && r.Header.Get("X-Ledger-Token") != s.token {
		responseError(w, fail("csrf_rejected", 403))
		return
	}
	if r.Method == http.MethodGet {
		s.get(w, r)
		return
	}
	if r.URL.RawQuery != "" {
		responseError(w, fail("unexpected_query", 400))
		return
	}
	switch {
	case r.URL.Path == "/api/deliver":
		s.deliver(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/retry/"):
		key := strings.TrimPrefix(r.URL.Path, "/api/retry/")
		d, err := s.Engine.Store.Get(key)
		if err != nil {
			responseError(w, err)
			return
		}
		if terminal(d.State) {
			responseError(w, fail("terminal_delivery", 409))
			return
		}
		s.notify()
		responseJSON(w, 202, map[string]any{"delivery": d})
	default:
		responseError(w, fail("not_found", 404))
	}
}

func (s *Server) deliver(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Content-Type") != "application/gzip" || r.Header.Get("Content-Encoding") != "" {
		responseError(w, fail("gzip_content_type_required", 415))
		return
	}
	revision, err := strconv.ParseUint(r.Header.Get("X-Expected-Revision"), 10, 32)
	if err != nil {
		responseError(w, fail("invalid_expected_revision", 400))
		return
	}
	request := Request{Key: r.Header.Get("X-Delivery-Key"), IntervalEnd: r.Header.Get("X-Interval-End"), ExpectedRevision: uint32(revision)}
	if err := request.Validate(); err != nil {
		responseError(w, err)
		return
	}
	select {
	case s.uploads <- struct{}{}:
		defer func() { <-s.uploads }()
	default:
		// Drain only small known bodies before rejecting admission, so a client
		// already transmitting a small replay can receive the 429 reliably.
		// Large/unknown bodies are not drained; callers may see a closed transport
		// and must replay the same immutable identity to learn its durable state.
		if r.ContentLength >= 0 && r.ContentLength <= 64*1024 {
			_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 64*1024))
		}
		responseError(w, fail("upload_backpressure", 429))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxCompressedBytes)
	payload, err := io.ReadAll(r.Body)
	if err != nil {
		responseError(w, fail("upload_size_or_read_error", 413))
		return
	}
	d, replay, err := s.Engine.Store.Admit(request, payload)
	if err != nil {
		responseError(w, err)
		return
	}
	if !terminal(d.State) {
		s.notify()
	}
	responseJSON(w, 202, map[string]any{"delivery": d, "replayed": replay})
}

func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/query" && r.URL.RawQuery != "" {
		responseError(w, fail("unexpected_query", 400))
		return
	}
	switch r.URL.Path {
	case "/api/state":
		d, p, a, err := s.Engine.Store.Snapshot()
		if err != nil {
			responseError(w, err)
			return
		}
		pending, spool := 0, 0
		for _, item := range d {
			if !terminal(item.State) {
				pending++
				spool += item.CompressedBytes
			}
		}
		responseJSON(w, 200, map[string]any{"deliveries": d, "partitions": p, "audit": a, "token": s.token,
			"database": s.Client.Database, "usage": map[string]int{"pending": pending, "spool_bytes": spool, "records": len(d), "audit_entries": len(a)},
			"limits": map[string]int{"pending": MaxPending, "spool_bytes": MaxSpoolBytes, "records": MaxDeliveries, "upload_bytes": MaxCompressedBytes, "audit_entries": 4096}})
	case "/api/query":
		s.lookup(w, r)
	case "/api/evidence/reconciliation.json":
		for _, name := range []string{"full-reconciliation.json", "ci-reconciliation.json"} {
			path := filepath.Join(s.EvidenceDir, name)
			if _, err := os.Stat(path); err == nil {
				http.ServeFile(w, r, path)
				return
			}
		}
		responseError(w, fail("evidence_unavailable", 404))
	case "/api/evidence/failure-qualification.json", "/api/evidence/full-reconciliation.json", "/api/evidence/ci-reconciliation.json":
		path := filepath.Join(s.EvidenceDir, filepath.Base(r.URL.Path))
		if _, err := os.Stat(path); err != nil {
			responseError(w, fail("evidence_unavailable", 404))
			return
		}
		http.ServeFile(w, r, path)
	case "/fingers":
		// One self-contained file: its own script, style, fonts and data, and nothing from anywhere else.
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; font-src data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		http.ServeFileFS(w, r, fingers.Files, "index.html")
	case "/Rammetto.woff2", "/Manrope.woff2":
		w.Header().Set("Content-Type", "font/woff2")
		http.ServeFileFS(w, r, fingers.Files, "page"+r.URL.Path)
	case "/", "/app.js", "/style.css":
		sub, _ := fs.Sub(assets, "web")
		http.FileServer(http.FS(sub)).ServeHTTP(w, r)
	default:
		responseError(w, fail("not_found", 404))
	}
}

func lookupParameters(values url.Values) (map[string]string, error) {
	allowed := map[string]bool{"project": true, "title_hex": true, "from": true, "to": true}
	for key, items := range values {
		if !allowed[key] || len(items) != 1 {
			return nil, fail("invalid_query_parameters", 400)
		}
	}
	project := values.Get("project")
	if project != "en" && project != "en.m" && project != "fr" && project != "fr.m" {
		return nil, fail("invalid_project", 400)
	}
	title := values.Get("title_hex")
	decoded, err := hex.DecodeString(title)
	if err != nil || len(decoded) == 0 || len(decoded) > 4096 {
		return nil, fail("invalid_title_hex", 400)
	}
	start, e1 := time.Parse(time.RFC3339, values.Get("from"))
	end, e2 := time.Parse(time.RFC3339, values.Get("to"))
	valid := func(t time.Time, input string) bool {
		return t.Location() == time.UTC && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0 && input == t.Format("2006-01-02T15:04:05Z")
	}
	if e1 != nil || e2 != nil || !valid(start, values.Get("from")) || !valid(end, values.Get("to")) || !end.After(start) || end.Sub(start) > 24*time.Hour {
		return nil, fail("invalid_query_interval", 400)
	}
	return map[string]string{"project": project, "title": title, "from": start.Format("2006-01-02 15:04:05"), "to": end.Format("2006-01-02 15:04:05")}, nil
}

func (s *Server) lookup(w http.ResponseWriter, r *http.Request) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		responseError(w, fail("invalid_query_parameters", 400))
		return
	}
	params, err := lookupParameters(values)
	if err != nil {
		responseError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	start := time.Now()
	query := `SELECT interval_end,project,hex(page_title_token) AS title_token_hex,toString(views) AS views,revision,delivery_id
	FROM ` + s.Client.table("pageviews") + ` WHERE project={project:String} AND page_title_token=unhex({title:String})
	AND interval_end>{from:DateTime('UTC')} AND interval_end<={to:DateTime('UTC')}
	ORDER BY interval_end LIMIT 24 FORMAT JSONEachRow`
	response, err := s.Client.request(ctx, query, params, nil)
	if err != nil {
		responseError(w, err)
		return
	}
	defer response.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(response.Body, 128*1024))
	rows := []map[string]any{}
	for {
		var row map[string]any
		if err := decoder.Decode(&row); err == io.EOF {
			break
		} else if err != nil || len(rows) >= 24 {
			responseError(w, fail("invalid_query_response", 503))
			return
		}
		rows = append(rows, row)
	}
	responseJSON(w, 200, map[string]any{"rows": rows, "wall_ms": float64(time.Since(start).Microseconds()) / 1000,
		"interval_semantics": "from exclusive, to inclusive on interval END; at most 24 hourly rows"})
}
