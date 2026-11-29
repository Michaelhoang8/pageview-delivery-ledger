package ledger

import (
	"context"
	"errors"
	"sync"
)

type Database interface {
	Init(context.Context) error
	Stage(context.Context, Delivery, []byte) error
	Fingerprint(context.Context, string, string) (Fingerprint, error)
	Publish(context.Context, Delivery) error
	DropStage(context.Context, string) error
}

type Engine struct {
	Store    *Store
	Database Database
	// Hook is a local qualification seam. The HTTP API never exposes failpoints.
	Hook   func(string, Delivery) error
	writer sync.Mutex
}

func (e *Engine) hook(phase string, d Delivery) error {
	if e.Hook != nil {
		return e.Hook(phase, d)
	}
	return nil
}

func (e *Engine) Deliver(ctx context.Context, request Request, payload []byte) (Delivery, bool, error) {
	delivery, replayed, err := e.Store.Admit(request, payload)
	if err != nil {
		return delivery, replayed, err
	}
	if err := e.hook("after_admission", delivery); err != nil {
		return delivery, replayed, err
	}
	result, err := e.Process(ctx, delivery.Key)
	return result, replayed, err
}

func (e *Engine) failed(d Delivery, cause error) (Delivery, error) {
	if terminal(d.State) {
		return d, cause
	}
	result, err := e.Store.Change(d.Key, d.State, Retryable, "attempt_failed", func(next *Delivery) { next.Error = ErrorCode(cause) })
	if err != nil {
		return result, err
	}
	return result, cause
}

// Process owns the local publication mutex across target checks and replacement.
// bbolt's held OS file lock excludes another process using the same ledger. There
// is no transaction across ClickHouse and bbolt: the publishing intent precedes
// the replacement, and recovery distinguishes complete old/new target content.
func (e *Engine) Process(ctx context.Context, key string) (Delivery, error) {
	e.writer.Lock()
	defer e.writer.Unlock()
	d, err := e.Store.Get(key)
	if err != nil {
		return d, err
	}
	if d.State == Acknowledged {
		return d, nil
	}
	if d.State == Rejected {
		return d, fail(d.Error, 422)
	}
	if err := e.Database.Init(ctx); err != nil {
		return e.failed(d, err)
	}
	prior, err := e.Store.Partition(d.IntervalEnd)
	if err != nil {
		return d, err
	}
	current, err := e.Database.Fingerprint(ctx, "pageviews", d.IntervalEnd)
	if err != nil {
		return e.failed(d, err)
	}
	if d.Stats.Rows > 0 && Matches(current, d) {
		// The replacement may have succeeded even when its response was lost.
		if d.State != Publishing && d.State != Published && d.State != Retryable {
			return e.failed(d, fail("unexpected_published_state", 409))
		}
		if d.State != Published {
			d, err = e.Store.Change(d.Key, d.State, Published, "recovered_existing_complete_partition", nil)
			if err != nil {
				return d, err
			}
		}
		return e.acknowledge(ctx, d)
	}
	oldMatches := prior.Revision == 0 && current.Rows == 0 && current.RawBytes == 0
	if prior.Revision > 0 {
		old, err := e.Store.Get(prior.DeliveryKey)
		if err != nil {
			return d, err
		}
		oldMatches = Matches(current, old)
	}
	if !oldMatches || prior.Revision != d.ExpectedRevision || d.State == Published {
		return e.failed(d, fail("target_partition_drift", 409))
	}
	payload, err := e.Store.Payload(key)
	if err != nil {
		return e.failed(d, err)
	}
	stats, err := Scan(payload, nil)
	if err != nil {
		rejected, changeErr := e.Store.Change(d.Key, d.State, Rejected, "input_validation_rejected", func(next *Delivery) { next.Error = ErrorCode(err) })
		if changeErr != nil {
			return rejected, changeErr
		}
		return rejected, err
	}
	d, err = e.Store.Change(d.Key, d.State, Staging, "build_from_authoritative_payload", func(next *Delivery) { next.Stats = stats; next.Attempts++ })
	if err != nil {
		return d, err
	}
	if err := e.Database.Stage(ctx, d, payload); err != nil {
		return e.failed(d, err)
	}
	if err := e.hook("after_stage", d); err != nil {
		return d, err
	}
	staged, err := e.Database.Fingerprint(ctx, d.Stage, d.IntervalEnd)
	if err != nil {
		return e.failed(d, err)
	}
	if !Matches(staged, d) {
		rejected, changeErr := e.Store.Change(d.Key, d.State, Rejected, "stage_validation_rejected", func(next *Delivery) { next.Error = "stage_content_mismatch" })
		if changeErr != nil {
			return rejected, changeErr
		}
		return rejected, fail("stage_content_mismatch", 422)
	}
	d, err = e.Store.Change(d.Key, Staging, Validated, "source_bytes_and_columns_verified", nil)
	if err != nil {
		return d, err
	}
	if err := e.hook("after_validation", d); err != nil {
		return d, err
	}
	d, err = e.Store.Change(d.Key, Validated, Publishing, "publication_intent_committed", nil)
	if err != nil {
		return d, err
	}
	if err := e.hook("before_publish", d); err != nil {
		return d, err
	}
	if err := e.Database.Publish(ctx, d); err != nil {
		return e.failed(d, err)
	}
	if err := e.hook("after_publish", d); err != nil {
		return d, err
	}
	published, err := e.Database.Fingerprint(ctx, "pageviews", d.IntervalEnd)
	if err != nil {
		return e.failed(d, err)
	}
	if !Matches(published, d) {
		return e.failed(d, fail("published_content_mismatch", 409))
	}
	d, err = e.Store.Change(d.Key, Publishing, Published, "complete_partition_recorded", nil)
	if err != nil {
		return d, err
	}
	if err := e.hook("after_ledger_publish", d); err != nil {
		return d, err
	}
	return e.acknowledge(ctx, d)
}

func (e *Engine) acknowledge(ctx context.Context, d Delivery) (Delivery, error) {
	result, err := e.Store.Change(d.Key, Published, Acknowledged, "receipt_committed_payload_released", nil)
	if err != nil {
		return result, err
	}
	if err := e.hook("after_ack", result); err != nil {
		return result, err
	}
	// Cleanup cannot revoke an already committed receipt. Startup GC retries it.
	_ = e.Database.DropStage(ctx, result.Stage)
	return result, nil
}

func (e *Engine) Recover(ctx context.Context) ([]Delivery, error) {
	all, _, _, err := e.Store.Snapshot()
	if err != nil {
		return nil, err
	}
	recovered := []Delivery{}
	failures := []error{}
	for _, d := range all {
		if terminal(d.State) {
			_ = e.Database.DropStage(ctx, d.Stage)
			continue
		}
		result, err := e.Process(ctx, d.Key)
		recovered = append(recovered, result)
		if err != nil {
			failures = append(failures, err)
		}
	}
	return recovered, errors.Join(failures...)
}
