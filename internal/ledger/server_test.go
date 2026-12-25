package ledger

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func testApp(t *testing.T) *Server {
	t.Helper()
	store := testStore(t)
	client, err := NewClickHouse("http://127.0.0.1:18823", "unit_tests")
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewServer(&Engine{Store: store, Database: &fakeDatabase{}}, client, "127.0.0.1:8857", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return app
}
func callApp(app *Server, method, path string, payload []byte, headers map[string]string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "http://127.0.0.1:8857"+path, bytes.NewReader(payload))
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	app.ServeHTTP(recorder, request)
	return recorder
}
func TestHTTPRejectsCrossOriginAndWrongHost(t *testing.T) {
	app := testApp(t)
	for _, headers := range []map[string]string{{"Origin": "https://example.com"}, {"Sec-Fetch-Site": "cross-site"}} {
		if got := callApp(app, "GET", "/api/state", nil, headers); got.Code != 403 {
			t.Fatal(got.Code)
		}
	}
	req := httptest.NewRequest("GET", "http://attacker.test:8857/api/state", nil)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatal(rec.Code)
	}
	if got := callApp(app, "POST", "/api/deliver", nil, nil); got.Code != 403 {
		t.Fatal(got.Code)
	}
}
func TestHTTPAdmissionBackpressureAndDigestIdentity(t *testing.T) {
	app := testApp(t)
	payload := archive(t, "fr One 2 0\n")
	headers := map[string]string{"Content-Type": "application/gzip", "X-Ledger-Token": app.token, "X-Delivery-Key": "api-batch", "X-Interval-End": "2026-11-28T00:00:00Z", "X-Expected-Revision": "0"}
	for attempt := 0; attempt < 2; attempt++ {
		got := callApp(app, "POST", "/api/deliver", payload, headers)
		if got.Code != 202 {
			t.Fatal(got.Code, got.Body.String())
		}
		var result struct {
			Delivery Delivery `json:"delivery"`
			Replayed bool     `json:"replayed"`
		}
		if err := json.Unmarshal(got.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Replayed != (attempt == 1) || result.Delivery.CompressedSHA256 != Hash(payload) {
			t.Fatal(result)
		}
	}
	if got := callApp(app, "POST", "/api/deliver", archive(t, "fr One 3 0\n"), headers); got.Code != 409 {
		t.Fatal(got.Code)
	}
	app.uploads <- struct{}{}
	app.uploads <- struct{}{}
	if got := callApp(app, "POST", "/api/deliver", payload, headers); got.Code != 429 {
		t.Fatal(got.Code)
	}
	<-app.uploads
	<-app.uploads
}
func TestHTTPStrictMethodsRoutesAndRetry(t *testing.T) {
	app := testApp(t)
	tests := []struct {
		method, path string
		expected     int
	}{
		{"DELETE", "/api/state", 405}, {"GET", "/api/state?x=1", 400}, {"GET", "/api/evidence/../../runtime/private", 404},
		{"GET", "/unknown", 404}, {"POST", "/api/retry/missing", 404}, {"POST", "/api/retry/missing?x=1", 400},
	}
	for _, test := range tests {
		got := callApp(app, test.method, test.path, nil, map[string]string{"X-Ledger-Token": app.token})
		if got.Code != test.expected {
			t.Errorf("%s: %d", test.path, got.Code)
		}
	}
	got := callApp(app, "GET", "/", nil, nil)
	if got.Code != 200 || !strings.Contains(got.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal(got.Code)
	}
}
func TestLookupParametersBoundExactByteQueries(t *testing.T) {
	base := url.Values{"project": {"fr"}, "title_hex": {"3c7363726970743e"}, "from": {"2026-11-27T23:00:00Z"}, "to": {"2026-11-28T02:00:00Z"}}
	if _, err := lookupParameters(base); err != nil {
		t.Fatal(err)
	}
	mutations := []struct {
		key    string
		values []string
	}{
		{"project", []string{"fr' OR 1=1"}}, {"project", []string{"fr", "en"}},
		{"sql", []string{"DROP DATABASE anything"}}, {"title_hex", []string{"GG"}}, {"title_hex", []string{strings.Repeat("00", 4097)}},
		{"from", []string{"2026-11-20T23:00:00Z"}}, {"to", []string{"2026-11-27T23:00:00Z"}},
		{"to", []string{"2026-11-28T02:00:01Z"}}, {"to", []string{"2026-11-28T02:00:00+00:00"}},
	}
	for _, mutation := range mutations {
		values := base.Clone()
		values[mutation.key] = mutation.values
		if _, err := lookupParameters(values); err == nil {
			t.Fatal(mutation.key, mutation.values)
		}
	}
}
func TestSpoolCorruptionFailsBeforeDatabasePublication(t *testing.T) {
	store := testStore(t)
	payload := archive(t, "fr One 2 0\n")
	d, _, err := store.Admit(request("corruption-batch", 0, 0), payload)
	if err != nil {
		t.Fatal(err)
	}
	err = store.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("payloads")).Put([]byte(d.Key), []byte("corrupted")) })
	if err != nil {
		t.Fatal(err)
	}
	db := &fakeDatabase{}
	engine := Engine{Store: store, Database: db}
	_, err = engine.Process(context.Background(), d.Key)
	if ErrorCode(err) != "spool_integrity_mismatch" || db.publishes != 0 {
		t.Fatal(err, db.publishes)
	}
}
func TestAuditCapRollsBackAdmissionAndPayloadTogether(t *testing.T) {
	store := testStore(t)
	if err := store.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("audit")).SetSequence(4096) }); err != nil {
		t.Fatal(err)
	}
	_, _, err := store.Admit(request("audit-full", 0, 0), archive(t, "fr One 2 0\n"))
	if ErrorCode(err) != "audit_capacity" {
		t.Fatal(err)
	}
	if _, err := store.Get("audit-full"); ErrorCode(err) != "unknown_delivery" {
		t.Fatal(err)
	}
	if err := store.db.View(func(tx *bolt.Tx) error {
		if tx.Bucket([]byte("payloads")).Stats().KeyN != 0 {
			return fmt.Errorf("orphan payload")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestClickHouseAggregateRequiresOneCompleteJSONValue(t *testing.T) {
	cases := []struct {
		name, body string
		valid      bool
	}{
		{"one_object", "{\"rows\":1}\n", true},
		{"extra_object", "{\"rows\":1}\n{\"rows\":2}\n", false},
		{"trailing_error", "{\"rows\":1}\nCode: 241. Memory limit", false},
		{"truncated", "{\"rows\":", false},
		{"empty", "", false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(test.body)) }))
			defer server.Close()
			client, err := NewClickHouse(server.URL, "unit_response")
			if err != nil {
				t.Fatal(err)
			}
			var result struct {
				Rows int `json:"rows"`
			}
			err = client.JSON(context.Background(), "SELECT count()", nil, &result)
			if (err == nil) != test.valid {
				t.Fatalf("valid=%v error=%v", test.valid, err)
			}
		})
	}
}

func TestTheFingersPageComesWithItsOwnClosedPolicy(t *testing.T) {
	app := testApp(t)
	page := callApp(app, "GET", "/fingers", nil, nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), "Ten fingers") || !strings.HasPrefix(page.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatal(page.Code, page.Header())
	}
	font := callApp(app, "GET", "/Rammetto.woff2", nil, nil)
	if font.Code != 200 || font.Header().Get("Content-Type") != "font/woff2" {
		t.Fatal(font.Code, font.Header())
	}
	if other := callApp(app, "GET", "/page.js", nil, nil); other.Code != 404 {
		t.Fatal(other.Code)
	}
}
