package postgres_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/notifier/inprocess"
	"github.com/runcoil/runcoil/internal/store/postgres"
	"github.com/runcoil/runcoil/internal/store/postgres/gen"
	"github.com/runcoil/runcoil/internal/store/postgres/pgtest"
)

type fixture struct {
	t         *testing.T
	pool      *pgxpool.Pool
	store     *postgres.Store
	projectID uuid.UUID
	taskID    uuid.UUID
	apiKeyID  uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	pool := pgtest.Pool(t)
	f := &fixture{
		t:         t,
		pool:      pool,
		store:     postgres.NewStore(slog.New(slog.DiscardHandler), postgres.NewClient(pool, pool), gen.Queries{}, inprocess.NewNotifier()),
		projectID: uuid.NewV7(),
		taskID:    uuid.NewV7(),
		apiKeyID:  uuid.NewV7(),
	}
	userID := uuid.NewV7()

	f.exec(`INSERT INTO projects (id, name) VALUES ($1, 'default')`, f.projectID)
	f.exec(`INSERT INTO tasks (id, project_id, app, name) VALUES ($1, $2, 'shop', 'orders')`, f.taskID, f.projectID)
	f.exec(`INSERT INTO users (id, username, password_hash) VALUES ($1, 'admin', 'x')`, userID)
	f.exec(`INSERT INTO api_keys (id, project_id, name, key_hash, key_hint, created_by)
	        VALUES ($1, $2, 'test', $3, 'rc_', $4)`, f.apiKeyID, f.projectID, []byte(f.apiKeyID.String()), userID)

	return f
}

func (f *fixture) exec(sql string, args ...any) {
	f.t.Helper()

	_, err := f.pool.Exec(context.Background(), sql, args...)
	require.NoError(f.t, err)
}

func (f *fixture) worker() uuid.UUID {
	f.t.Helper()

	id := uuid.NewV7()
	f.exec(`INSERT INTO workers (id, project_id, api_key_id, token_hash, app, task_ids, slots)
	        VALUES ($1, $2, $3, $4, 'shop', ARRAY[$5::uuid], 10)`,
		id, f.projectID, f.apiKeyID, []byte(id.String()), f.taskID)

	return id
}

// leasedRun makes a running Run that workerID holds, and returns its lease.
func (f *fixture) leasedRun(workerID uuid.UUID) domain.Lease {
	f.t.Helper()

	runID := uuid.NewV7()
	f.exec(`INSERT INTO runs (id, created_at, project_id, task_id, status, config, source, started_at)
	        VALUES ($1, now(), $2, $3, 'running', '{}', 'invoke', now())`, runID, f.projectID, f.taskID)

	var epoch int64
	err := f.pool.QueryRow(context.Background(),
		`INSERT INTO run_leases (run_id, project_id, task_id, worker_id) VALUES ($1, $2, $3, $4) RETURNING lease_epoch`,
		runID, f.projectID, f.taskID, workerID).Scan(&epoch)
	require.NoError(f.t, err)

	return domain.Lease{RunID: runID, Epoch: epoch}
}

// requestCancel gives the lease a pending timeout cancel, as the timeout job does.
func (f *fixture) requestCancel(lease domain.Lease) {
	f.exec(`UPDATE run_leases SET cancel_reason = 'timeout', cancel_requested_at = now() WHERE run_id = $1`, lease.RunID)
}

// table names the hot table that holds the Run, or "" for none. It fails the test when
// more than one does.
func (f *fixture) table(runID uuid.UUID) string {
	f.t.Helper()

	var tables []string
	rows, err := f.pool.Query(context.Background(), `
		SELECT 'queue' FROM run_queue WHERE run_id = $1
		UNION ALL SELECT 'delayed' FROM run_delayed WHERE run_id = $1
		UNION ALL SELECT 'waits' FROM run_waits WHERE run_id = $1
		UNION ALL SELECT 'lease' FROM run_leases WHERE run_id = $1`, runID)
	require.NoError(f.t, err)

	tables, err = pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(f.t, err)
	require.LessOrEqual(f.t, len(tables), 1, "the Run is in %v", tables)

	if len(tables) == 0 {
		return ""
	}

	return tables[0]
}

type storedStep struct {
	Kind   string
	Status string
	Output []byte
	WakeAt *time.Time
}

func (f *fixture) step(runID uuid.UUID, stepID string) (storedStep, bool) {
	f.t.Helper()

	var st storedStep
	err := f.pool.QueryRow(context.Background(),
		`SELECT kind, status, output, wake_at FROM steps WHERE run_id = $1 AND step_id = $2`, runID, stepID).
		Scan(&st.Kind, &st.Status, &st.Output, &st.WakeAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return storedStep{}, false
	}

	require.NoError(f.t, err)

	return st, true
}

func (f *fixture) runEnd(runID uuid.UUID) (status string, code *string) {
	f.t.Helper()

	err := f.pool.QueryRow(context.Background(), `SELECT status, error_code FROM runs WHERE id = $1`, runID).Scan(&status, &code)
	require.NoError(f.t, err)

	return status, code
}

func (f *fixture) count(sql string, args ...any) int {
	f.t.Helper()

	var n int
	require.NoError(f.t, f.pool.QueryRow(context.Background(), sql, args...).Scan(&n))

	return n
}

func (f *fixture) event(name, key string, payload string) domain.Event {
	e := domain.Event{ID: uuid.NewV7(), ProjectID: f.projectID, Name: name, Key: key}
	if payload != "" {
		e.Payload = []byte(payload)
	}

	return e
}
