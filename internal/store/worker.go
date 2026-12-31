package store

import (
	"context"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/internal/domain"
)

// WorkerStore keeps the worker sessions, the Tasks they declare, the dispatchers, and the
// claim of queued Runs.
type WorkerStore interface {
	Register(ctx context.Context, keyHash []byte, session domain.WorkerSession) (domain.Worker, error)
	GetWorkerBySessionToken(ctx context.Context, tokenHash []byte) (domain.Worker, error)
	AttachStream(ctx context.Context, params domain.AttachStreamParams) (domain.AttachStreamResult, error)
	FlushHeartbeats(ctx context.Context, ids []uuid.UUID, beats []time.Time) error
	BeatDispatcher(ctx context.Context, id uuid.UUID) error
	ClaimRuns(ctx context.Context, params domain.ClaimRunsParams) (domain.ClaimRunsResult, error)
	// ListPendingCancels lists the cancels of the attempts whose workers have their stream
	// on the dispatcher.
	ListPendingCancels(ctx context.Context, dispatcherID uuid.UUID) ([]domain.LeaseCancel, error)
	Deregister(ctx context.Context, workerID uuid.UUID) (domain.ReleasedLeases, error)
	EndDeadWorkers(ctx context.Context, ttl time.Duration, maxLost, batchSize int) (domain.DeadWorkers, error)
	ListLiveWorkers(ctx context.Context, params ListWorkersParams) ([]domain.WorkerRecord, error)
	ListEndedWorkers(ctx context.Context, params ListWorkersParams) ([]domain.WorkerRecord, error)
	// DeleteEndedWorkers deletes at most batchSize worker sessions that ended longer than
	// maxAge ago, and returns how many.
	DeleteEndedWorkers(ctx context.Context, maxAge time.Duration, batchSize int) (int, error)
}

// ListWorkersParams asks for at most Limit workers of a project, newest first, after
// AfterID when it is set.
type ListWorkersParams struct {
	ProjectID uuid.UUID
	AfterID   *uuid.UUID
	Limit     int32
}
