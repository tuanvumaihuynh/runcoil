package store

import (
	"context"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/internal/domain"
)

// TaskStore reads the Tasks of a project with their schedules.
type TaskStore interface {
	ListApps(ctx context.Context, projectID uuid.UUID) ([]domain.App, error)
	ListTasks(ctx context.Context, params ListTasksParams) ([]domain.TaskSummary, error)
	GetTaskDetail(ctx context.Context, projectID, taskID uuid.UUID) (domain.TaskDetail, error)
	// ArchiveStaleTasks archives the Tasks that no worker declares any more, and returns how
	// many.
	ArchiveStaleTasks(ctx context.Context, params ArchiveStaleTasksParams) (int, error)
}

// ArchiveStaleTasksParams bounds one batch. A Task is stale when no worker declared it for
// Grace while its App has a live worker, or for MaxAge while its App has none.
type ArchiveStaleTasksParams struct {
	Grace     time.Duration
	MaxAge    time.Duration
	BatchSize int
}

// ListTasksParams asks for at most Limit Tasks of a project, oldest first, after AfterID
// when it is set: the archived ones, or the others.
type ListTasksParams struct {
	ProjectID uuid.UUID
	Archived  bool
	AfterID   *uuid.UUID
	Limit     int32
}
