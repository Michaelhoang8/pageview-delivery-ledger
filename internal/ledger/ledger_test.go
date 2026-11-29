package ledger

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func archive(t *testing.T, raw string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	w := gzip.NewWriter(&buffer)
	if _, err := w.Write([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
func request(key string, hour int, revision uint32) Request {
	return Request{Key: key, IntervalEnd: fmt.Sprintf("2026-11-28T%02d:00:00Z", hour), ExpectedRevision: revision}
}
func testStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "ledger.bolt"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func TestParserPreservesExactQuotedAndNonUTF8Bytes(t *testing.T) {
	raw := "en \"quote\\\"token\" 00042 0\nfr.m " + string([]byte{0xff, 0xfe}) + " 7 0\n"
	var exported bytes.Buffer
	stats, err := Scan(archive(t, raw), func(row Row) error { exported.Write(row.Raw); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if exported.String() != raw || stats.RawSHA256 != Hash([]byte(raw)) || stats.Rows != 2 || stats.Views != "49" {
		t.Fatal(stats)
	}
}

func TestParserRejectsMalformedAndOverflowInputs(t *testing.T) {
	cases := map[string][]byte{
		"not_gzip": []byte("en A 1 0\n"), "empty": archive(t, ""), "missing_lf": archive(t, "en A 1 0"),
		"extra_field": archive(t, "en A B 1 0\n"), "negative": archive(t, "en A -1 0\n"), "sign": archive(t, "en A +1 0\n"),
		"unsupported_project": archive(t, "xx A 1 0\n"), "overflow": archive(t, "en A 18446744073709551616 0\n"),
		"line_limit": archive(t, "en "+strings.Repeat("a", MaxLineBytes)+" 1 0\n"),
	}
	valid := archive(t, "en A 1 0\n")
	badCRC := append([]byte{}, valid...)
	badCRC[len(badCRC)-8] ^= 1
	cases["bad_crc"], cases["truncated"] = badCRC, valid[:len(valid)-4]
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Scan(value, nil); err == nil {
				t.Fatal("invalid input accepted")
			}
		})
	}
}

func TestCountsBeyondUInt64SumRemainExact(t *testing.T) {
	stats, err := Scan(archive(t, "en A 18446744073709551615 0\nen B 18446744073709551615 0\n"), nil)
	if err != nil || stats.Views != "36893488147419103230" {
		t.Fatal(stats, err)
	}
}

func TestCompressedAdmissionBound(t *testing.T) {
	store := testStore(t)
	if _, _, err := store.Admit(request("too-large", 0, 0), make([]byte, MaxCompressedBytes+1)); ErrorCode(err) != "compressed_size_limit" {
		t.Fatal(err)
	}
}

func TestAuthoritativeDigestConflictAndRequestBinding(t *testing.T) {
	store := testStore(t)
	payload := archive(t, "en A 1 0\n")
	original, replay, err := store.Admit(request("immutable-key", 0, 0), payload)
	if err != nil || replay || original.CompressedSHA256 != Hash(payload) {
		t.Fatal(original, replay, err)
	}
	again, replay, err := store.Admit(request("immutable-key", 0, 0), payload)
	if err != nil || !replay || again.Sequence != original.Sequence {
		t.Fatal(again, replay, err)
	}
	if _, _, err := store.Admit(request("immutable-key", 0, 0), archive(t, "en A 2 0\n")); ErrorCode(err) != "delivery_key_conflict" {
		t.Fatal(err)
	}
	if _, _, err := store.Admit(request("immutable-key", 1, 0), payload); ErrorCode(err) != "delivery_key_conflict" {
		t.Fatal(err)
	}
	if _, _, err := store.Admit(request("immutable-key", 0, 1), payload); ErrorCode(err) != "delivery_key_conflict" {
		t.Fatal(err)
	}
}

func TestPendingAdmissionIsBoundedAndSameHourSerialized(t *testing.T) {
	store := testStore(t)
	payload := archive(t, "en A 1 0\n")
	for i := 0; i < MaxPending; i++ {
		if _, _, err := store.Admit(request(fmt.Sprintf("queued-%d", i), i, 0), payload); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := store.Admit(request("overflow-queue", 5, 0), payload); ErrorCode(err) != "admission_backpressure" {
		t.Fatal(err)
	}
	if _, _, err := store.Admit(request("same-hour", 0, 0), payload); ErrorCode(err) != "partition_delivery_pending" {
		t.Fatal(err)
	}
}

func TestOSFileLockAndDurableAdmissionSurviveReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.bolt")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	payload := archive(t, "en A 2 0\n")
	if _, _, err := store.Admit(request("durable-key", 0, 0), payload); err != nil {
		t.Fatal(err)
	}
	if other, err := Open(path); err == nil {
		other.Close()
		t.Fatal("second process-style handle acquired writer lock")
	}
	store.Close()
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	restored, err := store.Payload("durable-key")
	if err != nil || !bytes.Equal(restored, payload) {
		t.Fatal(err)
	}
	_, _, events, err := store.Snapshot()
	if err != nil || len(events) != 1 || events[0].Reason != "payload_and_identity_committed" {
		t.Fatal(events, err)
	}
}

func TestConcurrentSameKeyAdmissionCreatesOneIdentity(t *testing.T) {
	store := testStore(t)
	payload := archive(t, "fr A 5 0\n")
	var wg sync.WaitGroup
	errors := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _, err := store.Admit(request("shared-key", 0, 0), payload); errors <- err }()
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	deliveries, _, audit, err := store.Snapshot()
	if err != nil || len(deliveries) != 1 || len(audit) != 1 {
		t.Fatal(len(deliveries), len(audit), err)
	}
}

type fakeDatabase struct {
	stages       map[string]Fingerprint
	target       map[string]Fingerprint
	publishes    int
	lostResponse bool
}

func fakeDB() *fakeDatabase {
	return &fakeDatabase{stages: map[string]Fingerprint{}, target: map[string]Fingerprint{}}
}
func (f *fakeDatabase) Init(ctx context.Context) error { return ctx.Err() }
func (f *fakeDatabase) Stage(_ context.Context, d Delivery, payload []byte) error {
	keys := map[string]bool{}
	_, err := Scan(payload, func(r Row) error { keys[string(r.Project)+"\x00"+string(r.Title)] = true; return nil })
	if err != nil {
		return err
	}
	f.stages[d.Stage] = Fingerprint{Rows: d.Stats.Rows, Views: d.Stats.Views, Keys: uint32(len(keys)), Ordinals: d.Stats.Rows, MinOrdinal: 1, MaxOrdinal: d.Stats.Rows, DeliveryIDs: []string{d.Key}, Revisions: []uint32{d.Revision}, DeclaredHashes: []string{d.Stats.RawSHA256}, RawSHA256: d.Stats.RawSHA256, RawBytes: d.Stats.RawBytes}
	return nil
}
func (f *fakeDatabase) Fingerprint(_ context.Context, table, end string) (Fingerprint, error) {
	if table == "pageviews" {
		return f.target[end], nil
	}
	return f.stages[table], nil
}
func (f *fakeDatabase) Publish(_ context.Context, d Delivery) error {
	f.target[d.IntervalEnd] = f.stages[d.Stage]
	f.publishes++
	if f.lostResponse {
		f.lostResponse = false
		return errors.New("response lost after actual fake-state mutation")
	}
	return nil
}
func (f *fakeDatabase) DropStage(_ context.Context, name string) error {
	delete(f.stages, name)
	return nil
}

func TestLostPublishResponseReconcilesWithoutDuplicatePublication(t *testing.T) {
	store := testStore(t)
	db := fakeDB()
	db.lostResponse = true
	engine := &Engine{Store: store, Database: db}
	payload := archive(t, "en A 1 0\n")
	failed, _, err := engine.Deliver(context.Background(), request("lost-response", 0, 0), payload)
	if err == nil || failed.State != Retryable || db.publishes != 1 {
		t.Fatal(failed, err)
	}
	restarted := &Engine{Store: store, Database: db}
	recovered, err := restarted.Process(context.Background(), "lost-response")
	if err != nil || recovered.State != Acknowledged || db.publishes != 1 {
		t.Fatal(recovered, err)
	}
	if _, err := store.Payload(recovered.Key); ErrorCode(err) != "payload_not_retained" {
		t.Fatal(err)
	}
}

func TestOldReceiptReplayCannotRevertACorrection(t *testing.T) {
	store := testStore(t)
	db := fakeDB()
	engine := &Engine{Store: store, Database: db}
	first := archive(t, "en A 1 0\n")
	second := archive(t, "en A 9 0\n")
	original, _, err := engine.Deliver(context.Background(), request("original-v1", 0, 0), first)
	if err != nil {
		t.Fatal(err)
	}
	corrected, _, err := engine.Deliver(context.Background(), request("corrected-v2", 0, 1), second)
	if err != nil {
		t.Fatal(err)
	}
	replay, seen, err := engine.Deliver(context.Background(), request("original-v1", 0, 0), first)
	if err != nil || !seen || *replay.Receipt != *original.Receipt || db.publishes != 2 || !Matches(db.target[corrected.IntervalEnd], corrected) {
		t.Fatal(replay, err)
	}
	if _, _, err := engine.Deliver(context.Background(), request("stale-correction", 0, 1), second); ErrorCode(err) != "partition_revision_conflict" {
		t.Fatal(err)
	}
}

func TestTargetDriftFailsClosedWithoutOverwrite(t *testing.T) {
	store := testStore(t)
	db := fakeDB()
	engine := &Engine{Store: store, Database: db}
	d, _, err := engine.Deliver(context.Background(), request("initial-data", 0, 0), archive(t, "en A 1 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	changed := db.target[d.IntervalEnd]
	changed.RawSHA256 = strings.Repeat("0", 64)
	db.target[d.IntervalEnd] = changed
	rejected, _, err := engine.Deliver(context.Background(), request("new-version", 0, 1), archive(t, "en A 2 0\n"))
	if ErrorCode(err) != "target_partition_drift" || rejected.State != Retryable || db.publishes != 1 {
		t.Fatal(rejected, err)
	}
}

func TestDuplicateSourceKeysNeverPublish(t *testing.T) {
	store := testStore(t)
	db := fakeDB()
	engine := &Engine{Store: store, Database: db}
	result, _, err := engine.Deliver(context.Background(), request("duplicate-data", 0, 0), archive(t, "en A 1 0\nen A 2 0\n"))
	if ErrorCode(err) != "stage_content_mismatch" || result.State != Rejected || db.publishes != 0 {
		t.Fatal(result, err)
	}
	if _, err := store.Payload(result.Key); ErrorCode(err) != "payload_not_retained" {
		t.Fatal(err)
	}
}

func TestUnknownKeysAndInvalidStateTransitions(t *testing.T) {
	store := testStore(t)
	if _, err := store.Get("absent"); ErrorCode(err) != "unknown_delivery" {
		t.Fatal(err)
	}
	d, _, err := store.Admit(request("new-delivery", 0, 0), archive(t, "en A 1 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Change(d.Key, Accepted, Acknowledged, "invalid", nil); ErrorCode(err) != "invalid_transition" {
		t.Fatal(err)
	}
	if _, err := store.Change(d.Key, Staging, Validated, "stale", nil); ErrorCode(err) != "state_conflict" {
		t.Fatal(err)
	}
}

func TestStrictLoopbackDatabaseConfiguration(t *testing.T) {
	for _, endpoint := range []string{"https://example.com:443", "http://0.0.0.0:8123", "http://localhost:8123", "http://127.0.0.1:8123/path", "http://user:pass@127.0.0.1:8123", "http://127.0.0.1:8123?query=DROP"} {
		if _, err := NewClickHouse(endpoint, "test"); err == nil {
			t.Fatal(endpoint)
		}
	}
	if _, err := NewClickHouse("http://127.0.0.1:8123", "bad;DROP"); err == nil {
		t.Fatal("unsafe database name")
	}
	if _, err := NewClickHouse("http://127.0.0.1:8123", "pageview_test"); err != nil {
		t.Fatal(err)
	}
}
