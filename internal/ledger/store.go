package ledger

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Store holds an OS-exclusive bbolt file lock for its entire lifetime. This is
// single-host writer coordination, not a distributed lease or consensus system.
type Store struct{ db *bolt.DB }

var buckets = [][]byte{[]byte("deliveries"), []byte("payloads"), []byte("partitions"), []byte("audit")}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: 150 * time.Millisecond})
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, name := range buckets {
			if _, err := tx.CreateBucketIfNotExists(name); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}
func (s *Store) Close() error { return s.db.Close() }
func writeJSON(bucket *bolt.Bucket, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return bucket.Put([]byte(key), raw)
}
func readDelivery(tx *bolt.Tx, key string) (Delivery, error) {
	raw := tx.Bucket([]byte("deliveries")).Get([]byte(key))
	if raw == nil {
		return Delivery{}, fail("unknown_delivery", 404)
	}
	var value Delivery
	err := json.Unmarshal(raw, &value)
	return value, err
}
func readPartition(tx *bolt.Tx, end string) (Partition, error) {
	var value Partition
	raw := tx.Bucket([]byte("partitions")).Get([]byte(end))
	if raw == nil {
		return Partition{IntervalEnd: end}, nil
	}
	err := json.Unmarshal(raw, &value)
	return value, err
}
func audit(tx *bolt.Tx, d Delivery, from State, reason string) error {
	bucket := tx.Bucket([]byte("audit"))
	if bucket.Sequence() >= 4096 {
		return fail("audit_capacity", 429)
	}
	seq, err := bucket.NextSequence()
	if err != nil {
		return err
	}
	key := make([]byte, 8)
	binary.BigEndian.PutUint64(key, seq)
	raw, err := json.Marshal(Audit{Sequence: seq, DeliveryKey: d.Key, From: from, To: d.State, Reason: reason, AtUTC: d.UpdatedUTC})
	if err != nil {
		return err
	}
	return bucket.Put(key, raw)
}

func (s *Store) Admit(request Request, payload []byte) (Delivery, bool, error) {
	if err := request.Validate(); err != nil {
		return Delivery{}, false, err
	}
	if len(payload) == 0 || len(payload) > MaxCompressedBytes {
		return Delivery{}, false, fail("compressed_size_limit", 413)
	}
	digest := Hash(payload) // Actual received bytes, never a caller-supplied hash.
	var delivery Delivery
	replayed := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		existing, err := readDelivery(tx, request.Key)
		if err == nil {
			if existing.Request != request || existing.CompressedSHA256 != digest {
				return fail("delivery_key_conflict", 409)
			}
			delivery, replayed = existing, true
			return nil
		}
		if ErrorCode(err) != "unknown_delivery" {
			return err
		}
		pending, total, spool := 0, 0, 0
		sameHour := false
		if err := tx.Bucket([]byte("deliveries")).ForEach(func(_, raw []byte) error {
			var item Delivery
			if err := json.Unmarshal(raw, &item); err != nil {
				return err
			}
			total++
			if !terminal(item.State) {
				pending++
				spool += item.CompressedBytes
				sameHour = sameHour || item.IntervalEnd == request.IntervalEnd
			}
			return nil
		}); err != nil {
			return err
		}
		if total >= MaxDeliveries {
			return fail("ledger_capacity", 429)
		}
		if sameHour {
			return fail("partition_delivery_pending", 409)
		}
		if pending >= MaxPending || spool+len(payload) > MaxSpoolBytes {
			return fail("admission_backpressure", 429)
		}
		partition, err := readPartition(tx, request.IntervalEnd)
		if err != nil {
			return err
		}
		if partition.Revision != request.ExpectedRevision {
			return fail("partition_revision_conflict", 409)
		}
		seq, err := tx.Bucket([]byte("deliveries")).NextSequence()
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		delivery = Delivery{Request: request, Sequence: seq, Revision: request.ExpectedRevision + 1, CompressedSHA256: digest, CompressedBytes: len(payload), State: Accepted, CreatedUTC: now, UpdatedUTC: now}
		delivery.Stage = stageName(delivery)
		if err := writeJSON(tx.Bucket([]byte("deliveries")), request.Key, delivery); err != nil {
			return err
		}
		if err := tx.Bucket([]byte("payloads")).Put([]byte(request.Key), payload); err != nil {
			return err
		}
		return audit(tx, delivery, "", "payload_and_identity_committed")
	})
	return delivery, replayed, err
}

func (s *Store) Get(key string) (Delivery, error) {
	var d Delivery
	err := s.db.View(func(tx *bolt.Tx) error { var err error; d, err = readDelivery(tx, key); return err })
	return d, err
}
func (s *Store) Partition(end string) (Partition, error) {
	var p Partition
	err := s.db.View(func(tx *bolt.Tx) error { var err error; p, err = readPartition(tx, end); return err })
	return p, err
}
func (s *Store) Payload(key string) ([]byte, error) {
	var data []byte
	err := s.db.View(func(tx *bolt.Tx) error {
		d, err := readDelivery(tx, key)
		if err != nil {
			return err
		}
		raw := tx.Bucket([]byte("payloads")).Get([]byte(key))
		if raw == nil {
			return fail("payload_not_retained", 409)
		}
		data = append([]byte{}, raw...)
		if Hash(data) != d.CompressedSHA256 {
			return fail("spool_integrity_mismatch", 409)
		}
		return nil
	})
	return data, err
}

func (s *Store) Change(key string, expected State, to State, reason string, update func(*Delivery)) (Delivery, error) {
	var result Delivery
	err := s.db.Update(func(tx *bolt.Tx) error {
		d, err := readDelivery(tx, key)
		if err != nil {
			return err
		}
		if d.State != expected {
			return fail("state_conflict", 409)
		}
		legal := map[State]map[State]bool{
			Accepted: {Staging: true, Retryable: true, Rejected: true}, Staging: {Staging: true, Validated: true, Retryable: true, Rejected: true},
			Validated: {Staging: true, Publishing: true, Retryable: true, Rejected: true}, Publishing: {Staging: true, Published: true, Retryable: true, Rejected: true},
			Published: {Acknowledged: true, Retryable: true}, Retryable: {Retryable: true, Staging: true, Publishing: true, Published: true, Rejected: true},
		}
		if !legal[expected][to] {
			return fail("invalid_transition", 409)
		}
		d.State, d.Error, d.UpdatedUTC = to, "", time.Now().UTC()
		if update != nil {
			update(&d)
		}
		if to == Published {
			prior, err := readPartition(tx, d.IntervalEnd)
			if err != nil {
				return err
			}
			alreadyRecorded := prior.Revision == d.Revision && prior.DeliveryKey == d.Key && prior.Stats.RawSHA256 == d.Stats.RawSHA256
			if prior.Revision != d.ExpectedRevision && !alreadyRecorded {
				return fail("partition_revision_conflict", 409)
			}
			if err := writeJSON(tx.Bucket([]byte("partitions")), d.IntervalEnd, Partition{IntervalEnd: d.IntervalEnd, Revision: d.Revision, DeliveryKey: d.Key, Stats: d.Stats}); err != nil {
				return err
			}
		}
		if to == Acknowledged {
			d.Receipt = &Receipt{Key: d.Key, IntervalEnd: d.IntervalEnd, Revision: d.Revision, CompressedSHA256: d.CompressedSHA256, RawSHA256: d.Stats.RawSHA256, Rows: d.Stats.Rows, Views: d.Stats.Views, AcknowledgedUTC: d.UpdatedUTC}
		}
		if terminal(to) {
			if err := tx.Bucket([]byte("payloads")).Delete([]byte(key)); err != nil {
				return err
			}
		}
		if err := writeJSON(tx.Bucket([]byte("deliveries")), key, d); err != nil {
			return err
		}
		if err := audit(tx, d, expected, reason); err != nil {
			return err
		}
		result = d
		return nil
	})
	return result, err
}

func (s *Store) Snapshot() ([]Delivery, []Partition, []Audit, error) {
	deliveries := []Delivery{}
	partitions := []Partition{}
	events := []Audit{}
	err := s.db.View(func(tx *bolt.Tx) error {
		if err := tx.Bucket([]byte("deliveries")).ForEach(func(_, raw []byte) error {
			var d Delivery
			if err := json.Unmarshal(raw, &d); err != nil {
				return err
			}
			deliveries = append(deliveries, d)
			return nil
		}); err != nil {
			return err
		}
		if err := tx.Bucket([]byte("partitions")).ForEach(func(_, raw []byte) error {
			var p Partition
			if err := json.Unmarshal(raw, &p); err != nil {
				return err
			}
			partitions = append(partitions, p)
			return nil
		}); err != nil {
			return err
		}
		return tx.Bucket([]byte("audit")).ForEach(func(_, raw []byte) error {
			var a Audit
			if err := json.Unmarshal(raw, &a); err != nil {
				return err
			}
			events = append(events, a)
			return nil
		})
	})
	sort.Slice(deliveries, func(i, j int) bool { return deliveries[i].Sequence < deliveries[j].Sequence })
	return deliveries, partitions, events, err
}
