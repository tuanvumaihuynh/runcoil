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
	FinishRun(ctx context.Context, workerID uuid.UUID, lease domain.Lease, end domain.RunEnd) (domain.FinishedRun, error)
	Sleep(ctx context.Context, params domain.SleepParams) (time.Time, error)
	WaitForEvent(ctx context.Context, params domain.WaitParams) (domain.WaitOutcome, error)
	SendEventStep(ctx context.Context, params domain.SendEventStepParams) (domain.StepRecord, error)
	ProcessEvents(ctx context.Context, batchSize int) (domain.ProcessedEvents, error)
	ExpireWaits(ctx context.Context, batchSize int) (int, error)
	PromoteDueDelayed(ctx context.Context, batchSize int) (int, error)
	ExpireStartDeadlines(ctx context.Context, batchSize int) (int, error)
	RequestTimeoutCancels(ctx context.Context, batchSize int) ([]domain.LeaseCancel, error)
	FinalizeUnackedCancels(ctx context.Context, grace time.Duration, batchSize int) (int, error)
	FireDueSchedules(ctx context.Context, batchSize int) (domain.ScheduleTicks, error)
	ListRuns(ctx context.Context, params ListRunsParams) ([]domain.RunSummary, error)
	GetRunDetail(ctx context.Context, projectID, runID uuid.UUID) (domain.RunDetail, error)
	InvokeTask(ctx context.Context, params InvokeTaskParams) (uuid.UUID, error)
	// FailArchivedRuns fails at most batchSize queued Runs of archived Tasks created longer
	// than maxAge ago, and returns how many.
	FailArchivedRuns(ctx context.Context, maxAge time.Duration, batchSize int) (int, error)
	// DeleteExpiredIdempotencyKeys deletes at most batchSize idempotency keys past their
	// expiry, and returns how many.
	DeleteExpiredIdempotencyKeys(ctx context.Context, batchSize int) (int, error)
}

// InvokeTaskParams is a new Run of the Task with the ID TaskID, or with no TaskID the Task
// named by App and Task, in a project. Input is nil for a Run with no input; with Delay
// the Run waits that long before it is ready. With an IdempotencyKey, the key is held for
// KeyTTL, and a later call with the same key returns the Run the key made.
type InvokeTaskParams struct {
	ID             uuid.UUID
	ProjectID      uuid.UUID
	TaskID         *uuid.UUID
	App            string
	Task           string
	Input          []byte
	Delay          *time.Duration
	IdempotencyKey *string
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
