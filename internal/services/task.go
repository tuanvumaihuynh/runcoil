package services

import (
	"context"
	"uuid"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/pkg/paging"
)

// TaskService reads the Tasks of a project with their schedules.
type TaskService interface {
	ListApps(ctx context.Context, projectID uuid.UUID) ([]domain.App, error)
	ListTasks(ctx context.Context, params ListTasksParams) (paging.List[domain.TaskSummary], error)
	GetTask(ctx context.Context, params GetTaskParams) (domain.TaskDetail, error)
}

// ListTasksParams asks for one page of a project's Tasks, oldest first: the archived
// ones, or the others.
type ListTasksParams struct {
	ProjectID uuid.UUID
	Archived  bool
	Paging    paging.Params
}

// GetTaskParams names one Task of a project.
type GetTaskParams struct {
	ProjectID uuid.UUID
	TaskID    uuid.UUID
}
