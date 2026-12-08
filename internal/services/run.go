package services

import (
	"context"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/pkg/paging"
)

// RunService creates and reads the Runs of a project.
type RunService interface {
	ListRuns(ctx context.Context, params ListRunsParams) (paging.List[domain.RunSummary], error)
	GetRun(ctx context.Context, params GetRunParams) (domain.RunDetail, error)
	InvokeTask(ctx context.Context, params InvokeTaskParams) (uuid.UUID, error)
}

// ListRunsParams asks for one page of a project's Runs that match Filter, newest first.
type ListRunsParams struct {
	ProjectID uuid.UUID
	Filter    domain.RunFilter
	Paging    paging.Params
}

// GetRunParams names one Run of a project.
type GetRunParams struct {
	ProjectID uuid.UUID
	RunID     uuid.UUID
}

// InvokeTaskParams asks for a new Run of the Task with the ID TaskID, or with no TaskID
// the Task named by App and Task, in a project. Input is JSON text, or empty for no
// input. IdempotencyKey and Delay are optional.
type InvokeTaskParams struct {
	ProjectID      uuid.UUID
	TaskID         *uuid.UUID
	App            string
	Task           string
	Input          []byte
	IdempotencyKey *string
	Delay          *time.Duration
}
