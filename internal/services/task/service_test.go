package task

import (
	"context"
	"errors"
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/apperr"
	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/services"
	"github.com/runcoil/runcoil/internal/store"
	"github.com/runcoil/runcoil/pkg/paging"
)

type fakeTaskStore struct {
	store.TaskStore

	apps  []domain.App
	tasks []domain.TaskSummary
	task  domain.TaskDetail
	err   error

	listed store.ListTasksParams
	gotIDs [2]uuid.UUID
}

func (f *fakeTaskStore) ListApps(_ context.Context, projectID uuid.UUID) ([]domain.App, error) {
	f.gotIDs[0] = projectID
	return f.apps, f.err
}

func (f *fakeTaskStore) ListTasks(_ context.Context, params store.ListTasksParams) ([]domain.TaskSummary, error) {
	f.listed = params
	return f.tasks, f.err
}

func (f *fakeTaskStore) GetTaskDetail(_ context.Context, projectID, taskID uuid.UUID) (domain.TaskDetail, error) {
	f.gotIDs = [2]uuid.UUID{projectID, taskID}
	return f.task, f.err
}

func TestListApps(t *testing.T) {
	projectID := uuid.NewV7()
	taskStore := &fakeTaskStore{apps: []domain.App{{Name: "shop", Tasks: []domain.TaskRef{{ID: uuid.NewV7(), Name: "charge"}}}}}

	apps, err := New(taskStore).ListApps(context.Background(), projectID)
	require.NoError(t, err)

	assert.Equal(t, taskStore.apps, apps)
	assert.Equal(t, projectID, taskStore.gotIDs[0])

	storeErr := errors.New("down")
	_, err = New(&fakeTaskStore{err: storeErr}).ListApps(context.Background(), projectID)

	require.ErrorIs(t, err, storeErr)
}

func TestListTasks(t *testing.T) {
	projectID := uuid.NewV7()
	tasks := []domain.TaskSummary{{ID: uuid.NewV7()}, {ID: uuid.NewV7()}, {ID: uuid.NewV7()}}
	taskStore := &fakeTaskStore{tasks: tasks}

	page, err := New(taskStore).ListTasks(context.Background(), services.ListTasksParams{ProjectID: projectID, Paging: paging.Params{PageSize: 2}})
	require.NoError(t, err)

	assert.Equal(t, tasks[:2], page.Items)
	assert.Equal(t, store.ListTasksParams{ProjectID: projectID, Limit: 3}, taskStore.listed)

	_, err = New(taskStore).ListTasks(context.Background(), services.ListTasksParams{ProjectID: projectID, Archived: true, Paging: paging.Params{PageSize: 2, PageToken: page.NextPageToken}})
	require.NoError(t, err)

	assert.Equal(t, &tasks[1].ID, taskStore.listed.AfterID)
	assert.True(t, taskStore.listed.Archived)
}

func TestListTasksRefused(t *testing.T) {
	_, err := New(&fakeTaskStore{}).ListTasks(context.Background(), services.ListTasksParams{ProjectID: uuid.NewV7(), Paging: paging.Params{PageToken: "not a token"}})

	appErr, ok := errors.AsType[*apperr.Error](err)
	require.True(t, ok, err)
	assert.Equal(t, apperr.KindInvalid, appErr.Kind)
	assert.Equal(t, "pageToken", appErr.Details["field"])

	storeErr := errors.New("down")
	_, err = New(&fakeTaskStore{err: storeErr}).ListTasks(context.Background(), services.ListTasksParams{ProjectID: uuid.NewV7()})

	require.ErrorIs(t, err, storeErr)
}

func TestGetTask(t *testing.T) {
	projectID, taskID := uuid.NewV7(), uuid.NewV7()
	taskStore := &fakeTaskStore{task: domain.TaskDetail{TaskSummary: domain.TaskSummary{ID: taskID}}}

	task, err := New(taskStore).GetTask(context.Background(), services.GetTaskParams{ProjectID: projectID, TaskID: taskID})
	require.NoError(t, err)

	assert.Equal(t, taskID, task.ID)
	assert.Equal(t, [2]uuid.UUID{projectID, taskID}, taskStore.gotIDs)

	_, err = New(&fakeTaskStore{err: domain.ErrTaskNotFound}).GetTask(context.Background(), services.GetTaskParams{ProjectID: projectID, TaskID: taskID})

	require.ErrorIs(t, err, ErrTaskNotFound)

	storeErr := errors.New("down")
	_, err = New(&fakeTaskStore{err: storeErr}).GetTask(context.Background(), services.GetTaskParams{ProjectID: projectID, TaskID: taskID})

	require.ErrorIs(t, err, storeErr)
}
