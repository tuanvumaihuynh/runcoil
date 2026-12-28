package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/store"
	"github.com/runcoil/runcoil/internal/store/postgres/gen"
)

var _ store.RunStore = (*Store)(nil)

// CompleteStep stores the outcome of a Do Step in one transaction and returns the stored
// record. A record of the same kind already stored is returned as it is: a resend
// changes nothing. A failed try that decide sends to a retry ends the attempt instead:
// the Run waits in run_delayed and no record is stored. It returns domain.ErrStaleLease
// when the lease is not this attempt's.
func (s *Store) CompleteStep(
	ctx context.Context,
	params domain.CompleteStepParams,
	decide domain.RetryDecider,
) (domain.StepResult, error) {
	lease := params.Lease
	var result domain.StepResult
	cancelled := false
	err := s.db.WithTx(ctx, func(tx DB) error {
		held, err := s.queries.LeaseLock(ctx, tx, gen.LeaseLockParams{
			RunID:      lease.RunID,
			LeaseEpoch: lease.Epoch,
			WorkerID:   params.WorkerID,
		})
		if isNoRowsError(err) {
			return domain.ErrStaleLease
		}

		if err != nil {
			return fmt.Errorf("lock lease: %w", err)
		}

		if held.CancelReason != nil {
			cancelled = true
			return s.endCancelled(ctx, tx, params.WorkerID, lease)
		}

		stored, found, err := s.getStep(ctx, tx, lease.RunID, params.StepID)
		if err != nil {
			return fmt.Errorf("read step: %w", err)
		}

		if found && stored.Kind == domain.StepKindDo {
			result.Record = stored
			return nil
		}

		tries := 1
		if held.RetryStepID != nil && *held.RetryStepID == params.StepID {
			tries = int(held.RetryCount) + 1
		}

		if params.Outcome.Failure != nil {
			retry, err := s.scheduleRetry(ctx, tx, scheduleRetryParams{
				Step:   params,
				Tries:  tries,
				Config: held.Config,
				Decide: decide,
			})
			if err != nil {
				return fmt.Errorf("schedule retry: %w", err)
			}

			if retry != nil {
				result.Retry = retry
				return nil
			}
		}

		record, err := s.createStep(ctx, tx, params, tries)
		if err != nil {
			return fmt.Errorf("create step: %w", err)
		}

		result.Record = record

		return nil
	})
	if err != nil {
		return domain.StepResult{}, fmt.Errorf("complete step in transaction: %w", err)
	}

	if cancelled {
		return domain.StepResult{}, domain.ErrRunCancelled
	}

	return result, nil
}

// endCancelled ends the Run of a lease with a pending cancel as the cancel says. The
// worker's call stores nothing else.
func (s *Store) endCancelled(ctx context.Context, tx DB, workerID uuid.UUID, lease domain.Lease) error {
	_, err := s.queries.LeaseEndCancelled(ctx, tx, gen.LeaseEndCancelledParams{
		RunID:      lease.RunID,
		LeaseEpoch: lease.Epoch,
		WorkerID:   workerID,
	})
	if err != nil {
		return fmt.Errorf("end cancelled lease: %w", err)
	}

	return nil
}

// scheduleRetryParams is a failed try of a Step that may be tried again.
type scheduleRetryParams struct {
	Step domain.CompleteStepParams
	// Tries counts the tries of the Step, this one included.
	Tries int
	// Config is the Run's runs.config.
	Config json.RawMessage
	Decide domain.RetryDecider
}

// scheduleRetry asks Decide whether the failed try is tried again and, when it is, moves
// the Run to run_delayed. It returns nil when the failure is final.
func (s *Store) scheduleRetry(ctx context.Context, tx DB, params scheduleRetryParams) (*domain.ScheduledRetry, error) {
	runPolicy, err := runRetryPolicy(params.Config)
	if err != nil {
		return nil, fmt.Errorf("read run retry policy: %w", err)
	}

	delay, retry := params.Decide(params.Tries, runPolicy)
	if !retry {
		return nil, nil //nolint:nilnil // No retry is not an error.
	}

	step := params.Step
	row, err := s.queries.LeaseScheduleStepRetry(ctx, tx, gen.LeaseScheduleStepRetryParams{
		Delay:      interval(&delay),
		StepID:     step.StepID,
		RunID:      step.Lease.RunID,
		LeaseEpoch: step.Lease.Epoch,
		WorkerID:   step.WorkerID,
	})
	if err != nil {
		return nil, fmt.Errorf("move run to run_delayed: %w", err)
	}

	return &domain.ScheduledRetry{NextAttemptAt: row.ReadyAt, TryCount: int(row.RetryCount)}, nil
}

// createStep stores the record of a Step that succeeded, or failed for good, at its try
// number tries.
func (s *Store) createStep(ctx context.Context, tx DB, params domain.CompleteStepParams, tries int) (domain.StepRecord, error) {
	step := gen.StepCreateParams{
		RunID:    params.Lease.RunID,
		StepID:   params.StepID,
		Status:   string(params.Outcome.Status()),
		Output:   params.Outcome.Output,
		TryCount: int32(tries), //nolint:gosec // retry_count is a smallint.
	}
	if failure := params.Outcome.Failure; failure != nil {
		code := string(failure.Code)
		step.Output = nil
		step.ErrorCode = &code
		step.ErrorMessage = &failure.Message
	}

	if _, err := s.queries.StepCreate(ctx, tx, step); err != nil {
		return domain.StepRecord{}, fmt.Errorf("insert step: %w", err)
	}

	err := s.queries.LeaseResetStepRetry(ctx, tx, gen.LeaseResetStepRetryParams{RunID: params.Lease.RunID, StepID: params.StepID})
	if err != nil {
		return domain.StepRecord{}, fmt.Errorf("reset step retry: %w", err)
	}

	return stepRecord(stepRecordParams{
		StepID:       step.StepID,
		Kind:         string(domain.StepKindDo),
		Status:       step.Status,
		Output:       step.Output,
		ErrorCode:    step.ErrorCode,
		ErrorMessage: step.ErrorMessage,
	}), nil
}

func (s *Store) getStep(ctx context.Context, tx DB, runID uuid.UUID, stepID string) (domain.StepRecord, bool, error) {
	row, err := s.queries.StepGet(ctx, tx, gen.StepGetParams{RunID: runID, StepID: stepID})
	if isNoRowsError(err) {
		return domain.StepRecord{}, false, nil
	}

	if err != nil {
		return domain.StepRecord{}, false, fmt.Errorf("get step: %w", err)
	}

	return stepRecord(stepRecordParams(row)), true, nil
}

// FinishRun ends the Run of the attempt that holds lease and reports whether this call
// ended it. A Run that has already ended is not changed, and the call succeeds, so a
// resend is safe. It returns domain.ErrStaleLease when the lease is not this attempt's and
// the Run has not ended.
func (s *Store) FinishRun(ctx context.Context, workerID uuid.UUID, lease domain.Lease, end domain.RunEnd) (domain.FinishedRun, error) {
	params := gen.RunFinishParams{
		RunID:      lease.RunID,
		LeaseEpoch: lease.Epoch,
		WorkerID:   workerID,
		Status:     string(end.Status),
		Output:     end.Output,
	}
	if end.Failure != nil {
		code := string(end.Failure.Code)
		params.Output = nil
		params.ErrorCode = &code
		params.ErrorMessage = &end.Failure.Message
	}

	row, err := s.queries.RunFinish(ctx, s.db, params)
	if err == nil {
		finished := domain.FinishedRun{Ended: true, Status: domain.RunStatus(row.Status)}
		if row.ErrorCode != nil {
			code := domain.FailureCode(*row.ErrorCode)
			finished.Code = &code
		}

		return finished, nil
	}

	if !isNoRowsError(err) {
		return domain.FinishedRun{}, fmt.Errorf("finish run: %w", err)
	}

	status, err := s.queries.RunGetStatus(ctx, s.db, lease.RunID)
	if isNoRowsError(err) {
		return domain.FinishedRun{}, domain.ErrStaleLease
	}

	if err != nil {
		return domain.FinishedRun{}, fmt.Errorf("get run status: %w", err)
	}

	if !domain.RunStatus(status).Ended() {
		return domain.FinishedRun{}, domain.ErrStaleLease
	}

	return domain.FinishedRun{}, nil
}

// RequestTimeoutCancels gives at most batchSize attempts past their timeout a pending
// cancel, and returns them so that their workers are told.
func (s *Store) RequestTimeoutCancels(ctx context.Context, batchSize int) ([]domain.LeaseCancel, error) {
	rows, err := s.queries.LeaseRequestTimeoutCancels(ctx, s.db, int32(batchSize)) //nolint:gosec // A small batch size.
	if err != nil {
		return nil, fmt.Errorf("request timeout cancels: %w", err)
	}

	cancels := make([]domain.LeaseCancel, 0, len(rows))
	for _, row := range rows {
		cancels = append(cancels, domain.LeaseCancel{
			WorkerID: row.WorkerID,
			Lease:    domain.Lease{RunID: row.RunID, Epoch: row.LeaseEpoch},
		})
	}

	return cancels, nil
}

// FinalizeUnackedCancels ends at most batchSize Runs whose worker did not answer their
// cancel within grace, and returns how many it ended.
func (s *Store) FinalizeUnackedCancels(ctx context.Context, grace time.Duration, batchSize int) (int, error) {
	ids, err := s.queries.LeaseFinalizeUnackedCancels(ctx, s.db, gen.LeaseFinalizeUnackedCancelsParams{
		Grace:     interval(&grace),
		BatchSize: int32(batchSize), //nolint:gosec // A small batch size.
	})
	if err != nil {
		return 0, fmt.Errorf("finalize unacked cancels: %w", err)
	}

	return len(ids), nil
}

// PromoteDueDelayed moves at most batchSize Runs whose wait in run_delayed is over to
// run_queue, and returns how many it moved.
func (s *Store) PromoteDueDelayed(ctx context.Context, batchSize int) (int, error) {
	ids, err := s.queries.DelayedPromoteDue(ctx, s.db, int32(batchSize)) //nolint:gosec // A small batch size.
	if err != nil {
		return 0, fmt.Errorf("promote due delayed runs: %w", err)
	}

	return len(ids), nil
}

// ExpireStartDeadlines fails at most batchSize queued Runs past their start deadline, and
// returns how many it failed.
func (s *Store) ExpireStartDeadlines(ctx context.Context, batchSize int) (int, error) {
	ids, err := s.queries.QueueExpireStartDeadlines(ctx, s.db, int32(batchSize)) //nolint:gosec // A small batch size.
	if err != nil {
		return 0, fmt.Errorf("expire start deadlines: %w", err)
	}

	return len(ids), nil
}

// FailArchivedRuns fails at most batchSize queued Runs of archived Tasks created longer than
// maxAge ago, and returns how many it failed.
func (s *Store) FailArchivedRuns(ctx context.Context, maxAge time.Duration, batchSize int) (int, error) {
	n, err := s.queries.QueueFailArchived(ctx, s.db, gen.QueueFailArchivedParams{
		MaxAge:    interval(&maxAge),
		BatchSize: int32(batchSize), //nolint:gosec // A small batch size.
	})
	if err != nil {
		return 0, fmt.Errorf("fail runs of archived tasks: %w", err)
	}

	return int(n), nil
}

// FireDueSchedules fires at most batchSize schedules whose tick has come, in one
// transaction: each makes a queued Run, unless it skips overlaps and its last Run has not
// ended, and moves to its first tick after the database clock. So a schedule that missed
// ticks while the server was down fires once (catch-up latest). A Run of a Task with no
// start deadline gets scheduledStartDeadline.
//
// A last Run queued past its start deadline counts as ended only once this transaction
// has failed it: a claim that began before the deadline holds its queue row, and
// QueueExpireRuns waits for that claim, so a Run that a worker took still skips the tick.
func (s *Store) FireDueSchedules(ctx context.Context, batchSize int) (domain.ScheduleTicks, error) {
	var ticks domain.ScheduleTicks
	err := s.db.WithTx(ctx, func(tx DB) error {
		rows, err := s.queries.ScheduleTakeDue(ctx, tx, int32(batchSize)) //nolint:gosec // A small batch size.
		if err != nil {
			return fmt.Errorf("take due schedules: %w", err)
		}

		if len(rows) == 0 {
			return nil
		}

		now := rows[0].Now
		active, err := s.listActiveLastRuns(ctx, tx, rows)
		if err != nil {
			return err
		}

		advance := gen.ScheduleAdvanceParams{}
		runs := gen.RunCreateScheduledParams{}
		for _, row := range rows {
			c, err := domain.ParseCron(row.Cron)
			if err != nil {
				// Register parses every cron before it stores it, so only a changed parser
				// gets here. The schedule stays due and is reported at each sweep.
				ticks.Broken++
				continue
			}

			next := c.Next(now)
			runID := uuid.Nil()
			if domain.OverlapPolicy(row.OverlapPolicy) == domain.OverlapSkip && row.LastRunID != nil && active[*row.LastRunID] {
				ticks.Skipped++
			} else {
				runID = uuid.NewV7()
				runs.Ids = append(runs.Ids, runID)
				runs.TaskIds = append(runs.TaskIds, row.TaskID)
				runs.StartDeadlineAts = append(runs.StartDeadlineAts, scheduledStartDeadline(row.NextTickAt, now, next))
				ticks.Fired++
			}

			advance.Ids = append(advance.Ids, row.ID)
			advance.NextTickAts = append(advance.NextTickAts, next)
			advance.RunIds = append(advance.RunIds, runID)
		}

		if len(runs.Ids) > 0 {
			if err := s.queries.RunCreateScheduled(ctx, tx, runs); err != nil {
				return fmt.Errorf("create scheduled runs: %w", err)
			}
		}

		if len(advance.Ids) > 0 {
			if err := s.queries.ScheduleAdvance(ctx, tx, advance); err != nil {
				return fmt.Errorf("advance schedules: %w", err)
			}
		}

		return nil
	})
	if err != nil {
		return domain.ScheduleTicks{}, fmt.Errorf("fire due schedules in transaction: %w", err)
	}

	return ticks, nil
}

// minScheduledStartWait is the least time a scheduled Run of a Task with no start deadline
// may wait for a worker, so a cron with seconds does not fail its Runs between two claims.
const minScheduledStartWait = time.Minute

// scheduledStartDeadline is the start deadline of a Run made at now for tick, when its
// Task sets none: the schedule's next tick, and no sooner than minScheduledStartWait after
// tick (or after now, when a tick fires more than minScheduledStartWait late after
// downtime).
func scheduledStartDeadline(tick, now, next time.Time) time.Time {
	base := tick
	if now.Sub(tick) > minScheduledStartWait {
		base = now
	}

	floor := base.Add(minScheduledStartWait)
	if next.After(floor) {
		return next
	}

	return floor
}

// listActiveLastRuns returns which last Runs of the skip schedules among rows have not
// ended. It reads them after ScheduleTakeDue holds the schedules' locks, fails any that
// are queued past their start deadline, and checks runs.status for any that QueueExpireRuns
// did not fail.
func (s *Store) listActiveLastRuns(ctx context.Context, tx DB, rows []gen.ScheduleTakeDueRow) (map[uuid.UUID]bool, error) {
	var lastIDs []uuid.UUID
	for _, row := range rows {
		if domain.OverlapPolicy(row.OverlapPolicy) == domain.OverlapSkip && row.LastRunID != nil {
			lastIDs = append(lastIDs, *row.LastRunID)
		}
	}

	if len(lastIDs) == 0 {
		return nil, nil
	}

	states, err := s.queries.RunListLastState(ctx, tx, lastIDs)
	if err != nil {
		return nil, fmt.Errorf("list last run states: %w", err)
	}

	active := make(map[uuid.UUID]bool, len(states))
	var expired []uuid.UUID
	for _, state := range states {
		if state.Active {
			active[state.ID] = true
		} else if state.Expired {
			expired = append(expired, state.ID)
		}
	}

	if len(expired) == 0 {
		return active, nil
	}

	failed, err := s.queries.QueueExpireRuns(ctx, tx, expired)
	if err != nil {
		return nil, fmt.Errorf("expire last runs: %w", err)
	}

	rest := slices.DeleteFunc(expired, func(id uuid.UUID) bool { return slices.Contains(failed, id) })
	if len(rest) == 0 {
		return active, nil
	}

	stillActive, err := s.queries.RunListActive(ctx, tx, rest)
	if err != nil {
		return nil, fmt.Errorf("list active last runs: %w", err)
	}

	for _, id := range stillActive {
		active[id] = true
	}

	return active, nil
}

// ListRuns returns at most params.Limit Runs of the project that match the filter, newest
// first, each with its Task.
func (s *Store) ListRuns(ctx context.Context, params store.ListRunsParams) ([]domain.RunSummary, error) {
	statuses := make([]string, 0, len(params.Filter.Statuses))
	for _, status := range params.Filter.Statuses {
		statuses = append(statuses, string(status))
	}

	rows, err := s.queries.RunList(ctx, s.db, gen.RunListParams{
		ProjectID: params.ProjectID,
		Statuses:  statuses,
		TaskID:    params.Filter.TaskID,
		AfterID:   params.AfterID,
		PageLimit: params.Limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}

	runs := make([]domain.RunSummary, 0, len(rows))
	for _, row := range rows {
		runs = append(runs, runSummaryFromRow(row))
	}

	return runs, nil
}

// GetRunDetail returns the Run of the project with its Steps, and the queue, delay or
// lease it is in. It returns domain.ErrRunNotFound when the project has no such Run.
// Both reads share one snapshot, so the Steps match the Run's state.
func (s *Store) GetRunDetail(ctx context.Context, projectID, runID uuid.UUID) (domain.RunDetail, error) {
	var (
		row   gen.RunGetWithAttemptRow
		steps []gen.StepListByRunRow
	)
	err := s.db.WithTx(ctx, func(tx DB) error {
		if err := s.queries.RunReadSnapshot(ctx, tx); err != nil {
			return fmt.Errorf("set snapshot: %w", err)
		}

		var err error
		row, err = s.queries.RunGetWithAttempt(ctx, tx, gen.RunGetWithAttemptParams{ProjectID: projectID, ID: runID})
		if err != nil {
			if isNoRowsError(err) {
				return domain.ErrRunNotFound
			}

			return fmt.Errorf("get run: %w", err)
		}

		steps, err = s.queries.StepListByRun(ctx, tx, runID)
		if err != nil {
			return fmt.Errorf("list steps: %w", err)
		}

		return nil
	})
	if err != nil {
		return domain.RunDetail{}, err
	}

	run, err := runDetailFromRow(row, steps)
	if err != nil {
		return domain.RunDetail{}, fmt.Errorf("read run %s: %w", runID, err)
	}

	return run, nil
}

// idempotencyScopeInvoke is the scope of the idempotency keys of Invoke.
const idempotencyScopeInvoke = "invoke"

// InvokeTask creates a Run of a Task in one transaction with the claim of its idempotency
// key, so a Run is never made without its key or a key kept without its Run. A key another
// call already holds returns that call's Run. It returns domain.ErrTaskNotFound when the
// project has no such Task, and domain.ErrTaskArchived when it is archived.
func (s *Store) InvokeTask(ctx context.Context, params store.InvokeTaskParams) (uuid.UUID, error) {
	var runID uuid.UUID
	err := s.db.WithTx(ctx, func(tx DB) error {
		if params.IdempotencyKey != nil {
			heldBy, claimed, err := s.claimIdempotencyKey(ctx, tx, idempotencyClaim{
				ProjectID: params.ProjectID,
				Scope:     idempotencyScopeInvoke,
				Key:       *params.IdempotencyKey,
				TargetID:  params.ID,
				TTL:       params.KeyTTL,
			})
			if err != nil {
				return err
			}

			if !claimed {
				runID = heldBy
				return nil
			}
		}

		id, err := s.queries.RunCreateInvoked(ctx, tx, gen.RunCreateInvokedParams{
			ProjectID: params.ProjectID,
			TaskID:    params.TaskID,
			App:       params.App,
			Name:      params.Task,
			ID:        params.ID,
			Input:     params.Input,
			Delay:     interval(params.Delay),
		})
		if isNoRowsError(err) {
			return s.taskRefusal(ctx, tx, params)
		}

		if err != nil {
			return fmt.Errorf("create run: %w", err)
		}

		runID = id

		return nil
	})
	if err != nil {
		if errors.Is(err, domain.ErrTaskNotFound) {
			return uuid.Nil(), domain.ErrTaskNotFound
		}

		if errors.Is(err, domain.ErrTaskArchived) {
			return uuid.Nil(), domain.ErrTaskArchived
		}

		return uuid.Nil(), fmt.Errorf("invoke task in transaction: %w", err)
	}

	return runID, nil
}

// taskRefusal returns why no Run of the Task could be made.
func (s *Store) taskRefusal(ctx context.Context, tx DB, params store.InvokeTaskParams) error {
	archived, err := s.queries.TaskIsArchived(ctx, tx, gen.TaskIsArchivedParams{
		ProjectID: params.ProjectID,
		TaskID:    params.TaskID,
		App:       params.App,
		Name:      params.Task,
	})
	if isNoRowsError(err) {
		return domain.ErrTaskNotFound
	}

	if err != nil {
		return fmt.Errorf("get archived task: %w", err)
	}

	if !archived {
		return domain.ErrTaskNotFound
	}

	return domain.ErrTaskArchived
}

type idempotencyClaim struct {
	ProjectID uuid.UUID
	Scope     string
	Key       string
	TargetID  uuid.UUID
	TTL       time.Duration
}

// claimIdempotencyKey claims the key for TargetID. When another call holds the key, it
// returns that call's target and claimed false.
func (s *Store) claimIdempotencyKey(ctx context.Context, tx DB, claim idempotencyClaim) (uuid.UUID, bool, error) {
	_, err := s.queries.IdempotencyKeyClaim(ctx, tx, gen.IdempotencyKeyClaimParams{
		ProjectID: claim.ProjectID,
		Scope:     claim.Scope,
		Key:       claim.Key,
		TargetID:  claim.TargetID,
		ExpiresIn: interval(&claim.TTL),
	})
	if err == nil {
		return claim.TargetID, true, nil
	}

	if !isNoRowsError(err) {
		return uuid.Nil(), false, fmt.Errorf("claim idempotency key: %w", err)
	}

	heldBy, err := s.queries.IdempotencyKeyGet(ctx, tx, gen.IdempotencyKeyGetParams{
		ProjectID: claim.ProjectID,
		Scope:     claim.Scope,
		Key:       claim.Key,
	})
	if err != nil {
		return uuid.Nil(), false, fmt.Errorf("get idempotency key: %w", err)
	}

	return heldBy, false, nil
}

func (s *Store) DeleteExpiredIdempotencyKeys(ctx context.Context, batchSize int) (int, error) {
	n, err := s.queries.IdempotencyKeyDeleteExpired(ctx, s.db, int32(batchSize)) //nolint:gosec // A small batch size.
	if err != nil {
		return 0, fmt.Errorf("delete expired idempotency keys: %w", err)
	}

	return int(n), nil
}
