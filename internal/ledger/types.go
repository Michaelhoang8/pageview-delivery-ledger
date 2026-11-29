package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"time"
)

const (
	MaxCompressedBytes = 24 * 1024 * 1024
	MaxRawBytes        = 96 * 1024 * 1024
	MaxRows            = 3_000_000
	MaxLineBytes       = 8192
	MaxPending         = 4
	MaxSpoolBytes      = 96 * 1024 * 1024
	MaxDeliveries      = 128
)

type State string

const (
	Accepted     State = "accepted"
	Staging      State = "staging"
	Validated    State = "validated"
	Publishing   State = "publishing"
	Published    State = "published"
	Acknowledged State = "acknowledged"
	Retryable    State = "retryable"
	Rejected     State = "rejected"
)

type Request struct {
	Key              string `json:"key"`
	IntervalEnd      string `json:"interval_end_utc"`
	ExpectedRevision uint32 `json:"expected_revision"`
}

type Stats struct {
	Rows      uint32            `json:"rows"`
	RawBytes  int64             `json:"raw_bytes"`
	Views     string            `json:"views"`
	RawSHA256 string            `json:"raw_sha256"`
	Projects  map[string]uint32 `json:"projects"`
}

type Delivery struct {
	Request
	Sequence         uint64    `json:"sequence"`
	Revision         uint32    `json:"revision"`
	CompressedSHA256 string    `json:"compressed_sha256"`
	CompressedBytes  int       `json:"compressed_bytes"`
	State            State     `json:"state"`
	Stats            Stats     `json:"stats"`
	Stage            string    `json:"stage_table"`
	Attempts         int       `json:"attempts"`
	Error            string    `json:"error,omitempty"`
	CreatedUTC       time.Time `json:"created_utc"`
	UpdatedUTC       time.Time `json:"updated_utc"`
	Receipt          *Receipt  `json:"receipt,omitempty"`
}

type Receipt struct {
	Key              string    `json:"key"`
	IntervalEnd      string    `json:"interval_end_utc"`
	Revision         uint32    `json:"revision"`
	CompressedSHA256 string    `json:"compressed_sha256"`
	RawSHA256        string    `json:"raw_sha256"`
	Rows             uint32    `json:"rows"`
	Views            string    `json:"views"`
	AcknowledgedUTC  time.Time `json:"acknowledged_utc"`
}

type Partition struct {
	IntervalEnd string `json:"interval_end_utc"`
	Revision    uint32 `json:"revision"`
	DeliveryKey string `json:"delivery_key"`
	Stats       Stats  `json:"stats"`
}

type Audit struct {
	Sequence    uint64    `json:"sequence"`
	DeliveryKey string    `json:"delivery_key"`
	From        State     `json:"from"`
	To          State     `json:"to"`
	Reason      string    `json:"reason"`
	AtUTC       time.Time `json:"at_utc"`
}

type Failure struct {
	Code   string
	Status int
}

func (e *Failure) Error() string         { return e.Code }
func fail(code string, status int) error { return &Failure{code, status} }
func ErrorCode(err error) string {
	var failure *Failure
	if errors.As(err, &failure) {
		return failure.Code
	}
	return "dependency_error"
}
func Hash(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

var keyPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{2,79}$`)

func (r Request) Validate() error {
	if !keyPattern.MatchString(r.Key) {
		return fail("invalid_delivery_key", 400)
	}
	end, err := time.Parse(time.RFC3339, r.IntervalEnd)
	if err != nil || end.Location() != time.UTC || end.Minute() != 0 || end.Second() != 0 || end.Nanosecond() != 0 || end.Year() < 2020 || end.Year() > 2035 {
		return fail("invalid_utc_interval_end", 400)
	}
	if r.IntervalEnd != end.Format("2006-01-02T15:04:05Z") {
		return fail("noncanonical_interval_end", 400)
	}
	if r.ExpectedRevision >= 1000 {
		return fail("revision_limit", 400)
	}
	return nil
}

func terminal(state State) bool   { return state == Acknowledged || state == Rejected }
func stageName(d Delivery) string { return "stage_" + Hash([]byte(d.Key))[:24] }
