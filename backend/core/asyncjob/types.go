package asyncjob

import (
	"context"
	"encoding/json"
	"gorm.io/gorm"
	"time"
)

type Status string

const (
	StatusPending   Status = "pending"
	StatusRunning   Status = "running"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
	StatusCanceled  Status = "canceled"
)

const (
	ErrorCodeHandlerNotFound = "handler_not_found"
	ErrorCodeHandlerFailed   = "handler_failed"
	ErrorCodeLockExpired     = "lock_expired"
	ErrorCodeCanceled        = "canceled"
)

type Handler func(ctx context.Context, job Job, reporter Reporter) (Result, error)

type Job struct {
	ID             string
	JobType        string
	ResourceType   string
	ResourceID     string
	PayloadJSON    json.RawMessage
	AttemptCount   int
	MaxAttempts    int
	CreateUserID   string
	CreateUserName string
}

type Result struct {
	Permanent bool

	// RetryAt overrides retry backoff only when it is in the future.
	RetryAt time.Time
	// DeferAttempt refunds this attempt for a non-permanent failure with a
	// future RetryAt, e.g. an upstream rate limit. Invalid times use the normal
	// retry budget and backoff, preventing an immediate unbounded retry loop.
	DeferAttempt bool

	ResultJSON       json.RawMessage
	ErrorCode        string
	ErrorDetailsJSON json.RawMessage
}

type Reporter interface {
	SetProgress(ctx context.Context, current, total int64) error
	Heartbeat(ctx context.Context) error
}

type EnqueueRequest struct {
	JobType        string
	ResourceType   string
	ResourceID     string
	IdempotencyKey string
	Payload        any
	MaxAttempts    int
	RunAt          time.Time
	CreateUserID   string
	CreateUserName string

	// SkipSucceeded, when true, stops Enqueue from returning a previously
	// succeeded job with the same idempotency key: the succeeded row is
	// retired (its idempotency key is released so the history row is kept)
	// and a fresh job is created. Callers whose invocation must always re-run
	// (e.g. one-click update-all) set this to true.
	SkipSucceeded bool
}

type Options struct {
	BootstrapKey string
	// RequireLiveLease prevents an expired attempt from renewing its own lease.
	// Opt in for fenced workflows; existing jobs retain their heartbeat behavior.
	RequireLiveLease   bool
	SerializeResources bool
	JobTypes           []string
	ExcludeJobTypes    []string
	YieldToJobTypes    []string

	WorkerID     string
	Concurrency  int
	PollInterval time.Duration
	LockTTL      time.Duration
}

// FencedReporter serializes a short domain checkpoint with cancellation and
// lease takeover. Callbacks must not perform network or filesystem work.
type FencedReporter interface {
	Reporter
	WithLease(context.Context, func(*gorm.DB) error) error
}
