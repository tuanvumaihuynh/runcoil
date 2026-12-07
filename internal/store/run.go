package store

import (
	"context"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/internal/domain"
)

// RunStore keeps the Runs, their leases and their journal.
type RunStore interface {
	CompleteStep(ctx context.Context, params domain.CompleteStepParams, decide domain.RetryDecider) (domain.StepResult, error)
	FinishRun(ctx context.Context, workerID uuid.UUID, lease domain.Lease, end domain.RunEnd) (bool, error)
	PromoteDueDelayed(ctx context.Context, batchSize int) (int, error)
	ExpireStartDeadlines(ctx context.Context, batchSize int) (int, error)
	FireDueSchedules(ctx context.Context, batchSize int) (domain.ScheduleTicks, error)
	ListRuns(ctx context.Context, params ListRunsParams) ([]domain.RunSummary, error)
	GetRunDetail(ctx context.Context, projectID, runID uuid.UUID) (domain.RunDetail, error)
	InvokeTask(ctx context.Context, params InvokeTaskParams) (uuid.UUID, error)
}

// InvokeTaskParams is a new Run of the Task named by App and Task in a project. Input is
// nil for a Run with no input; with Delay the Run waits that long before it is ready.
//
// With an IdempotencyKey, the key is held for KeyTTL by Fingerprint, the hash of the
// request. A later call with the same key and fingerprint returns the Run the key made;
// with another fingerprint it fails with domain.ErrIdempotencyConflict and that Run's ID.
type InvokeTaskParams struct {
	ID             uuid.UUID
	ProjectID      uuid.UUID
	App            string
	Task           string
	Input          []byte
	Delay          *time.Duration
	IdempotencyKey *string
	Fingerprint    []byte
	KeyTTL         time.Duration
}

// ListRunsParams asks for at most Limit Runs of a project that match Filter, newest
// first, after AfterID when it is set.
type ListRunsParams struct {
	ProjectID uuid.UUID
	Filter    domain.RunFilter
	AfterID   *uuid.UUID
	Limit     int32
}
