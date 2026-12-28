package task

import (
	"context"
	"errors"
	"fmt"
	"uuid"

	"github.com/runcoil/runcoil/internal/apperr"
	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/services"
	"github.com/runcoil/runcoil/internal/store"
	"github.com/runcoil/runcoil/pkg/paging"
)

// The errors the service returns to clients.
var (
	ErrTaskNotFound     = apperr.NotFound(apperr.CodeNotFound, "task not found")
	ErrInvalidPageToken = apperr.Invalid(apperr.CodeInvalidRequest, "page token is not valid").WithDetail("field", "pageToken")
)

var _ services.TaskService = (*Service)(nil)

// Service reads the Tasks of a project with their schedules.
type Service struct {
	taskStore store.TaskStore
}

// New creates the task service.
func New(taskStore store.TaskStore) *Service {
	return &Service{taskStore: taskStore}
}

// ListApps returns every App of the project with its Tasks, both sorted by name.
func (s *Service) ListApps(ctx context.Context, projectID uuid.UUID) ([]domain.App, error) {
	apps, err := s.taskStore.ListApps(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("list apps: %w", err)
	}

	return apps, nil
}

// ListTasks returns one page of the project's Tasks, oldest first.
func (s *Service) ListTasks(ctx context.Context, params services.ListTasksParams) (paging.List[domain.TaskSummary], error) {
	afterID, err := params.Paging.AfterID()
	if err != nil {
		return paging.List[domain.TaskSummary]{}, ErrInvalidPageToken
	}

	tasks, err := s.taskStore.ListTasks(ctx, store.ListTasksParams{
		ProjectID: params.ProjectID,
		Archived:  params.Archived,
		AfterID:   afterID,
		Limit:     params.Paging.Limit(),
	})
	if err != nil {
		return paging.List[domain.TaskSummary]{}, fmt.Errorf("list tasks: %w", err)
	}

	return paging.NewList(params.Paging, tasks, func(task domain.TaskSummary) uuid.UUID { return task.ID }), nil
}

// GetTask returns a Task of the project with its settings, schedule and live workers.
func (s *Service) GetTask(ctx context.Context, params services.GetTaskParams) (domain.TaskDetail, error) {
	task, err := s.taskStore.GetTaskDetail(ctx, params.ProjectID, params.TaskID)
	if err != nil {
		if errors.Is(err, domain.ErrTaskNotFound) {
			return domain.TaskDetail{}, ErrTaskNotFound
		}

		return domain.TaskDetail{}, fmt.Errorf("get task: %w", err)
	}

	return task, nil
}
