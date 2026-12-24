package ledger

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type ClickHouse struct {
	Endpoint, Database string
	Client             *http.Client
}

var sqlIdentifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func NewClickHouse(endpoint, database string) (*ClickHouse, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() != "127.0.0.1" || parsed.Port() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") || !sqlIdentifier.MatchString(database) {
		return nil, errors.New("loopback_clickhouse_configuration_required")
	}
	return &ClickHouse{Endpoint: strings.TrimRight(endpoint, "/"), Database: database, Client: &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 4, ResponseHeaderTimeout: 45 * time.Second, DisableCompression: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect_rejected") }}}, nil
}

func (c *ClickHouse) request(ctx context.Context, query string, params map[string]string, body io.Reader) (*http.Response, error) {
	values := url.Values{"query": {query}, "wait_end_of_query": {"1"}, "max_execution_time": {"40"}, "max_memory_usage": {"1200000000"}, "max_threads": {"2"}, "log_queries": {"1"}}
	for key, value := range params {
		values.Set("param_"+key, value)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint+"/?"+values.Encode(), body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("ledger", "local-fixture-only")
	req.Header.Set("Content-Type", "application/octet-stream")
	response, err := c.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(response.Body, 8192))
		response.Body.Close()
		return nil, fail("clickhouse_rejected_query", 503)
	}
	return response, nil
}
func (c *ClickHouse) Exec(ctx context.Context, query string, params map[string]string) error {
	response, err := c.request(ctx, query, params, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 8193))
	if err != nil {
		return err
	}
	if len(raw) > 8192 || len(bytes.TrimSpace(raw)) != 0 {
		return fail("unexpected_clickhouse_response", 503)
	}
	return nil
}
func (c *ClickHouse) JSON(ctx context.Context, query string, params map[string]string, target any) error {
	response, err := c.request(ctx, query+" FORMAT JSONEachRow", params, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(response.Body, 8*1024*1024))
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return fail("unexpected_clickhouse_rows", 503)
	}
	return nil
}
func (c *ClickHouse) table(name string) string {
	if !sqlIdentifier.MatchString(name) {
		panic("internal table identifier")
	}
	return c.Database + "." + name
}
func (c *ClickHouse) Init(ctx context.Context) error {
	if err := c.Exec(ctx, "CREATE DATABASE IF NOT EXISTS "+c.Database+" ENGINE=Atomic", nil); err != nil {
		return err
	}
	return c.create(ctx, "pageviews")
}
func (c *ClickHouse) create(ctx context.Context, name string) error {
	query := `CREATE TABLE IF NOT EXISTS ` + c.table(name) + ` (
        interval_end DateTime('UTC'), source_ordinal UInt32,
        project LowCardinality(String), page_title_token String,
        views UInt64, legacy_placeholder UInt64, raw_line String CODEC(ZSTD(3)),
        delivery_id LowCardinality(String), raw_sha256 FixedString(64), revision UInt32
    ) ENGINE=MergeTree PARTITION BY toYYYYMMDDhhmmss(interval_end)
    ORDER BY (project,page_title_token,source_ordinal)
    SETTINGS index_granularity=8192, fsync_after_insert=1, fsync_part_directory=1`
	return c.Exec(ctx, query, nil)
}
func (c *ClickHouse) DropStage(ctx context.Context, name string) error {
	if !strings.HasPrefix(name, "stage_") {
		return fail("invalid_stage_name", 400)
	}
	return c.Exec(ctx, "DROP TABLE IF EXISTS "+c.table(name)+" SYNC", nil)
}
func (c *ClickHouse) Stage(ctx context.Context, d Delivery, payload []byte) error {
	if err := c.DropStage(ctx, d.Stage); err != nil {
		return err
	}
	if err := c.create(ctx, d.Stage); err != nil {
		return err
	}
	reader, writer := io.Pipe()
	finished := make(chan error, 1)
	go func() { err := rowBinary(writer, payload, d); writer.CloseWithError(err); finished <- err }()
	response, err := c.request(ctx, "INSERT INTO "+c.table(d.Stage)+" FORMAT RowBinary", nil, reader)
	if err != nil {
		reader.CloseWithError(err)
		<-finished
		return err
	}
	defer response.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(response.Body, 8193))
	reader.Close()
	encodedErr := <-finished
	if encodedErr != nil {
		return encodedErr
	}
	if readErr != nil {
		return readErr
	}
	if len(bytes.TrimSpace(raw)) != 0 {
		return fail("unexpected_insert_response", 503)
	}
	return nil
}

type Fingerprint struct {
	Rows           uint32   `json:"rows"`
	Views          string   `json:"views_total"`
	Keys           uint32   `json:"keys"`
	Ordinals       uint32   `json:"ordinals"`
	MinOrdinal     uint32   `json:"min_ordinal"`
	MaxOrdinal     uint32   `json:"max_ordinal"`
	Bad            uint32   `json:"bad"`
	DeliveryIDs    []string `json:"delivery_ids"`
	Revisions      []uint32 `json:"revisions"`
	DeclaredHashes []string `json:"declared_hashes"`
	RawSHA256      string   `json:"raw_sha256"`
	RawBytes       int64    `json:"raw_bytes"`
}

func (c *ClickHouse) Fingerprint(ctx context.Context, table, end string) (Fingerprint, error) {
	var result Fingerprint
	params := map[string]string{"end": strings.ReplaceAll(strings.TrimSuffix(end, "Z"), "T", " ")}
	// Independent SQL parsing checks stored columns against retained source bytes.
	query := `SELECT toUInt32(count()) AS rows,toString(sum(toUInt128(views))) AS views_total,
      toUInt32(uniqExact(tuple(project,page_title_token))) AS keys,
      toUInt32(uniqExact(source_ordinal)) AS ordinals,min(source_ordinal) AS min_ordinal,max(source_ordinal) AS max_ordinal,
      toUInt32(countIf(project!=splitByChar(' ',substring(raw_line,1,length(raw_line)-1))[1]
        OR page_title_token!=splitByChar(' ',substring(raw_line,1,length(raw_line)-1))[2]
        OR views!=toUInt64(splitByChar(' ',substring(raw_line,1,length(raw_line)-1))[3])
        OR legacy_placeholder!=toUInt64(splitByChar(' ',substring(raw_line,1,length(raw_line)-1))[4]))) AS bad,
      groupUniqArray(delivery_id) AS delivery_ids,groupUniqArray(revision) AS revisions,groupUniqArray(raw_sha256) AS declared_hashes
      FROM ` + c.table(table) + ` WHERE interval_end={end:DateTime('UTC')}`
	if err := c.JSON(ctx, query, params, &result); err != nil {
		return result, err
	}
	response, err := c.request(ctx, "SELECT raw_line FROM "+c.table(table)+" WHERE interval_end={end:DateTime('UTC')} ORDER BY source_ordinal FORMAT RawBLOB", params, nil)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	hasher := sha256.New()
	result.RawBytes, err = io.Copy(hasher, io.LimitReader(response.Body, MaxRawBytes+1))
	if err != nil {
		return result, err
	}
	if result.RawBytes > MaxRawBytes {
		return result, fail("partition_size_limit", 409)
	}
	result.RawSHA256 = hex.EncodeToString(hasher.Sum(nil))
	return result, nil
}

func Matches(actual Fingerprint, d Delivery) bool {
	return actual.Rows == d.Stats.Rows && actual.Views == d.Stats.Views && actual.RawBytes == d.Stats.RawBytes && actual.RawSHA256 == d.Stats.RawSHA256 && actual.Keys == actual.Rows && actual.Ordinals == actual.Rows && actual.MinOrdinal == 1 && actual.MaxOrdinal == actual.Rows && actual.Bad == 0 && len(actual.DeliveryIDs) == 1 && actual.DeliveryIDs[0] == d.Key && len(actual.Revisions) == 1 && actual.Revisions[0] == d.Revision && len(actual.DeclaredHashes) == 1 && actual.DeclaredHashes[0] == d.Stats.RawSHA256
}

func (c *ClickHouse) Publish(ctx context.Context, d Delivery) error {
	end, err := time.Parse(time.RFC3339, d.IntervalEnd)
	if err != nil {
		return err
	}
	query := fmt.Sprintf("ALTER TABLE %s REPLACE PARTITION %s FROM %s", c.table("pageviews"), end.Format("20060102150405"), c.table(d.Stage))
	return c.Exec(ctx, query, nil)
}
