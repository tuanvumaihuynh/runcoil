package postgres

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/notifier"
	"github.com/runcoil/runcoil/internal/store"
	"github.com/runcoil/runcoil/internal/store/postgres/gen"
)

var _ store.WorkerStore = (*Store)(nil)

// Register stores the Tasks of the registration and the worker session, in one
// transaction. It returns domain.ErrAPIKeyNotFound when no live API key has keyHash.
func (s *Store) Register(ctx context.Context, keyHash []byte, session domain.WorkerSession) (domain.Worker, error) {
	var worker domain.Worker
	err := s.db.WithTx(ctx, func(tx DB) error {
		key, err := s.queries.ApiKeyGetLiveByHash(ctx, tx, keyHash)
		if isNoRowsError(err) {
			return domain.ErrAPIKeyNotFound
		}

		if err != nil {
			return fmt.Errorf("get api key: %w", err)
		}

		reg := session.Registration
		taskIDs := make([]uuid.UUID, 0, len(reg.Tasks))
		for _, i := range byTaskName(reg.Tasks) {
			def := reg.Tasks[i]
			params, err := taskUpsertParams(session.TaskIDs[i], key.ProjectID, reg.App, def)
			if err != nil {
				return fmt.Errorf("task %q: %w", def.Name, err)
			}

			id, err := s.queries.TaskUpsert(ctx, tx, params)
			if err != nil {
				return fmt.Errorf("upsert task %q: %w", def.Name, err)
			}

			if err := s.syncSchedule(ctx, tx, key.ProjectID, id, def.Schedule); err != nil {
				return fmt.Errorf("task %q: %w", def.Name, err)
			}

			if err := s.syncTriggers(ctx, tx, key.ProjectID, id, def.Triggers); err != nil {
				return fmt.Errorf("task %q: %w", def.Name, err)
			}

			taskIDs = append(taskIDs, id)
		}

		err = s.queries.WorkerCreate(ctx, tx, gen.WorkerCreateParams{
			ID:        session.ID,
			ProjectID: key.ProjectID,
			ApiKeyID:  key.ID,
			TokenHash: session.TokenHash,
			App:       reg.App,
			TaskIds:   taskIDs,
			Slots:     int32(reg.Slots), //nolint:gosec // Registration.Validate caps the slots at domain.MaxSlots.
		})
		if err != nil {
			return fmt.Errorf("create worker: %w", err)
		}

		worker = domain.Worker{
			ID:        session.ID,
			ProjectID: key.ProjectID,
			APIKeyID:  key.ID,
			App:       reg.App,
			TaskIDs:   taskIDs,
			Slots:     reg.Slots,
		}

		return nil
	})
	if err != nil {
		return domain.Worker{}, fmt.Errorf("register in transaction: %w", err)
	}

	return worker, nil
}

// syncSchedule stores the Task's schedule, or removes the one it had when it declares
// none. A new or changed cron starts from its first tick after now.
func (s *Store) syncSchedule(ctx context.Context, tx DB, projectID, taskID uuid.UUID, schedule *domain.Schedule) error {
	if schedule == nil {
		if err := s.queries.ScheduleDelete(ctx, tx, taskID); err != nil {
			return fmt.Errorf("delete schedule: %w", err)
		}

		return nil
	}

	c, err := domain.ParseCron(schedule.Cron)
	if err != nil {
		return fmt.Errorf("parse schedule: %w", err)
	}

	now, err := s.queries.ScheduleNow(ctx, tx)
	if err != nil {
		return fmt.Errorf("read database clock: %w", err)
	}

	err = s.queries.ScheduleUpsert(ctx, tx, gen.ScheduleUpsertParams{
		ID:            uuid.NewV7(),
		ProjectID:     projectID,
		TaskID:        taskID,
		Cron:          c.String(),
		OverlapPolicy: string(schedule.Overlap),
		NextTickAt:    c.Next(now),
	})
	if err != nil {
		return fmt.Errorf("upsert schedule: %w", err)
	}

	return nil
}

// syncTriggers makes the Task's triggers exactly eventNames.
func (s *Store) syncTriggers(ctx context.Context, tx DB, projectID, taskID uuid.UUID, eventNames []string) error {
	ids := make([]uuid.UUID, len(eventNames))
	for i := range ids {
		ids[i] = uuid.NewV7()
	}

	err := s.queries.TaskTriggerSync(ctx, tx, gen.TaskTriggerSyncParams{
		ProjectID:  projectID,
		TaskID:     taskID,
		EventNames: append([]string{}, eventNames...), // Never nil: a NULL array would remove no trigger.
		Ids:        ids,
	})
	if err != nil {
		return fmt.Errorf("sync triggers: %w", err)
	}

	return nil
}

// byTaskName returns the indexes of tasks in name order. Every Register locks the Task
// rows in this order, so two Registers of the same Tasks cannot deadlock.
func byTaskName(tasks []domain.TaskDefinition) []int {
	order := make([]int, len(tasks))
	for i := range order {
		order[i] = i
	}

	slices.SortFunc(order, func(a, b int) int { return strings.Compare(tasks[a].Name, tasks[b].Name) })

	return order
}

// GetWorkerBySessionToken returns the live session whose token has tokenHash, or
// domain.ErrSessionEnded.
func (s *Store) GetWorkerBySessionToken(ctx context.Context, tokenHash []byte) (domain.Worker, error) {
	row, err := s.queries.WorkerGetBySessionToken(ctx, s.db, tokenHash)
	if isNoRowsError(err) {
		return domain.Worker{}, domain.ErrSessionEnded
	}

	if err != nil {
		return domain.Worker{}, fmt.Errorf("get worker: %w", err)
	}

	return workerFromRow(row), nil
}

// AttachStream moves the worker to a new stream and reconciles its leases, in one
// transaction: the leases it does not report count as lost and go back to the queue, or
// fail their Run above params.MaxLost, and the reported Runs it no longer holds are
// returned. It returns domain.ErrSessionEnded when the session has ended.
func (s *Store) AttachStream(ctx context.Context, params domain.AttachStreamParams) (domain.AttachStreamResult, error) {
	runIDs := make([]uuid.UUID, 0, len(params.Running))
	epochs := make([]int64, 0, len(params.Running))
	for _, l := range params.Running {
		runIDs = append(runIDs, l.RunID)
		epochs = append(epochs, l.Epoch)
	}

	var result domain.AttachStreamResult
	err := s.db.WithTx(ctx, func(tx DB) error {
		_, err := s.queries.WorkerAttachStream(ctx, tx, gen.WorkerAttachStreamParams{
			ID:           params.WorkerID,
			DispatcherID: params.DispatcherID,
			StreamID:     params.StreamID,
		})
		if isNoRowsError(err) {
			return domain.ErrSessionEnded
		}

		if err != nil {
			return fmt.Errorf("attach stream: %w", err)
		}

		released, err := s.queries.LeaseReleaseUnknown(ctx, tx, gen.LeaseReleaseUnknownParams{
			WorkerID:   params.WorkerID,
			HeldEpochs: epochs,
			MaxLost:    int32(params.MaxLost), //nolint:gosec // Validated against a small cap.
		})
		if err != nil {
			return fmt.Errorf("release unknown leases: %w", err)
		}

		for _, row := range released {
			if row.Failed {
				result.Failed++
			} else {
				result.Requeued++
			}
		}

		// Both lists below are read after this call: an attempt that ends, or a cancel that
		// commits, is in its list or finds the new stream.
		params.Attached()

		rows, err := s.queries.LeaseListNotHeld(ctx, tx, gen.LeaseListNotHeldParams{
			WorkerID:    params.WorkerID,
			RunIds:      runIDs,
			LeaseEpochs: epochs,
		})
		if err != nil {
			return fmt.Errorf("list leases not held: %w", err)
		}

		result.NotHeld = make([]domain.Lease, 0, len(rows))
		for _, row := range rows {
			result.NotHeld = append(result.NotHeld, domain.Lease{RunID: row.RunID, Epoch: row.LeaseEpoch})
		}

		// A cancel may be both in this list and sent on the stream. Told twice, it does
		// nothing more.
		pending, err := s.queries.LeaseListPendingCancels(ctx, tx, params.WorkerID)
		if err != nil {
			return fmt.Errorf("list pending cancels: %w", err)
		}

		for _, row := range pending {
			result.TimedOut = append(result.TimedOut, domain.Lease{RunID: row.RunID, Epoch: row.LeaseEpoch})
		}

		return nil
	})
	if err != nil {
		return domain.AttachStreamResult{}, fmt.Errorf("attach stream in transaction: %w", err)
	}

	if result.Requeued > 0 {
		s.notify(ctx, notifier.TopicRunQueue)
	}

	return result, nil
}

// FlushHeartbeats writes the last heartbeat of each worker. A time older than the stored
// one is ignored.
func (s *Store) FlushHeartbeats(ctx context.Context, ids []uuid.UUID, beats []time.Time) error {
	if err := s.queries.WorkerFlushHeartbeats(ctx, s.db, gen.WorkerFlushHeartbeatsParams{Ids: ids, Beats: beats}); err != nil {
		return fmt.Errorf("flush heartbeats: %w", err)
	}

	return nil
}

// BeatDispatcher records that the dispatcher is alive.
func (s *Store) BeatDispatcher(ctx context.Context, id uuid.UUID) error {
	if err := s.queries.DispatcherBeat(ctx, s.db, id); err != nil {
		return fmt.Errorf("beat dispatcher: %w", err)
	}

	return nil
}

// claimCandidatesPerSlot is how many Runs a claim first looks among for each slot, so that it
// still fills them when claims of other servers hold the oldest ones.
const claimCandidatesPerSlot = 2

// ClaimRuns leases queued Runs to the workers in one transaction, then reads what their
// attempts need. A worker whose row is locked, because it moves to another stream or ends,
// gets nothing and is not in Fenced.
func (s *Store) ClaimRuns(ctx context.Context, params domain.ClaimRunsParams) (domain.ClaimRunsResult, error) {
	var claimed claimedLeases
	err := s.db.WithTx(ctx, func(tx DB) error {
		var err error
		claimed, err = s.claimLeases(ctx, tx, params)
		if err != nil {
			return err
		}

		if len(claimed.runIDs) == 0 {
			return nil
		}

		if err := s.queries.RunMarkStarted(ctx, tx, claimed.runIDs); err != nil {
			return fmt.Errorf("mark runs started: %w", err)
		}

		return nil
	})
	if err != nil {
		return domain.ClaimRunsResult{}, fmt.Errorf("claim in transaction: %w", err)
	}

	res := domain.ClaimRunsResult{Fenced: claimed.fenced, QueueEmpty: claimed.queueEmpty, RunsHeld: claimed.runsHeld}
	if len(claimed.runIDs) == 0 {
		return res, nil
	}

	assigns, err := s.listAssigns(ctx, claimed.runIDs, claimed.epochs)
	if err != nil {
		return domain.ClaimRunsResult{}, fmt.Errorf("read assigns: %w", err)
	}

	res.Assigns = make(map[uuid.UUID][]domain.Assign)
	for _, a := range assigns {
		id := claimed.workers[a.Lease.RunID]
		res.Assigns[id] = append(res.Assigns[id], a)
	}

	return res, nil
}

type claimedLeases struct {
	runIDs     []uuid.UUID
	epochs     map[uuid.UUID]int64     // by Run
	workers    map[uuid.UUID]uuid.UUID // by Run
	fenced     []uuid.UUID
	queueEmpty bool
	runsHeld   bool
}

// claimLeases asks once when nothing is in the way. It asks again for the slots still free
// without the workers that were refused, so that others get their Runs, and among more Runs
// when claims of other servers hold some of those it looked at.
func (s *Store) claimLeases(ctx context.Context, tx DB, params domain.ClaimRunsParams) (claimedLeases, error) {
	claimed := claimedLeases{epochs: make(map[uuid.UUID]int64), workers: make(map[uuid.UUID]uuid.UUID)}
	streams := slices.Clone(params.Streams)
	streamIDs := make([]uuid.UUID, len(streams))
	for i, st := range streams {
		streamIDs[i] = st.StreamID
	}

	served := make(map[uuid.UUID]bool)
	slots := dealSlots(streams)
	maxCandidates := claimCandidatesPerSlot * len(slots)
	for len(slots) > 0 {
		rows, err := s.queries.LeaseClaim(ctx, tx, gen.LeaseClaimParams{
			SlotWorkers:   slots,
			StreamIds:     streamIDs,
			DispatcherID:  params.DispatcherID,
			TaskIds:       params.TaskIDs,
			MaxCandidates: int32(maxCandidates), //nolint:gosec // It grows only while the queue holds as many Runs.
		})
		if err != nil {
			return claimedLeases{}, fmt.Errorf("claim runs: %w", err)
		}

		refused := make(map[uuid.UUID]bool)
		taken := make(map[uuid.UUID]int)
		picked := 0
		for _, r := range rows {
			if r.RunID == nil || r.WorkerID == nil {
				continue
			}

			picked++
			if r.LeaseEpoch == nil {
				refused[*r.WorkerID] = true
				continue
			}

			taken[*r.WorkerID]++
			served[*r.WorkerID] = true
			claimed.runIDs = append(claimed.runIDs, *r.RunID)
			claimed.epochs[*r.RunID] = *r.LeaseEpoch
			claimed.workers[*r.RunID] = *r.WorkerID
		}

		if len(refused) == 0 && picked < len(slots) {
			if candidates := int(rows[0].Candidates); candidates < maxCandidates {
				claimed.queueEmpty = true
				claimed.runsHeld = picked < candidates
				break
			}

			maxCandidates *= 4
		}

		// All that are fenced at once: the Runs they were dealt stay locked until the commit.
		if len(refused) > 0 {
			fenced, err := s.listFenced(ctx, tx, params.DispatcherID, streams)
			if err != nil {
				return claimedLeases{}, err
			}

			for _, id := range fenced {
				refused[id] = true
				// A key revoked since then does not take back the Runs of this claim.
				if !served[id] {
					claimed.fenced = append(claimed.fenced, id)
				}
			}
		}

		streams = slices.DeleteFunc(streams, func(st domain.ClaimStream) bool { return refused[st.WorkerID] })
		for i := range streams {
			streams[i].Slots -= taken[streams[i].WorkerID]
		}

		slots = dealSlots(streams)
	}

	return claimed, nil
}

func (s *Store) listFenced(ctx context.Context, tx DB, dispatcherID uuid.UUID, streams []domain.ClaimStream) ([]uuid.UUID, error) {
	fenced := gen.WorkerListFencedParams{DispatcherID: dispatcherID}
	for _, st := range streams {
		fenced.Ids = append(fenced.Ids, st.WorkerID)
		fenced.StreamIds = append(fenced.StreamIds, st.StreamID)
	}

	ids, err := s.queries.WorkerListFenced(ctx, tx, fenced)
	if err != nil {
		return nil, fmt.Errorf("list fenced workers: %w", err)
	}

	return ids, nil
}

// dealSlots lists the worker of each free slot, one slot of each worker in turn.
func dealSlots(streams []domain.ClaimStream) []uuid.UUID {
	var slots []uuid.UUID
	for n, more := 0, true; more; n++ {
		more = false
		for _, st := range streams {
			if st.Slots > n {
				slots = append(slots, st.WorkerID)
				more = true
			}
		}
	}

	return slots
}

func (s *Store) listAssigns(ctx context.Context, ids []uuid.UUID, epochs map[uuid.UUID]int64) ([]domain.Assign, error) {
	runs, err := s.queries.RunListForAssign(ctx, s.db, ids)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}

	steps, err := s.queries.StepListForRuns(ctx, s.db, ids)
	if err != nil {
		return nil, fmt.Errorf("list steps: %w", err)
	}

	journal := make(map[uuid.UUID][]domain.StepRecord, len(runs))
	for _, st := range steps {
		journal[st.RunID] = append(journal[st.RunID], stepRecord(stepRecordParams{
			StepID:       st.StepID,
			Kind:         st.Kind,
			Status:       st.Status,
			Output:       st.Output,
			ErrorCode:    st.ErrorCode,
			ErrorMessage: st.ErrorMessage,
			WakeAt:       st.WakeAt,
		}))
	}

	assigns := make([]domain.Assign, 0, len(runs))
	for _, r := range runs {
		assigns = append(assigns, assignFromRow(r, epochs[r.ID], journal[r.ID]))
	}

	return assigns, nil
}

func (s *Store) ListPendingCancels(ctx context.Context, dispatcherID uuid.UUID) ([]domain.LeaseCancel, error) {
	rows, err := s.queries.LeaseListPendingCancelsByDispatcher(ctx, s.db, dispatcherID)
	if err != nil {
		return nil, fmt.Errorf("list pending cancels: %w", err)
	}

	cancels := make([]domain.LeaseCancel, 0, len(rows))
	for _, row := range rows {
		cancels = append(cancels, domain.LeaseCancel{
			WorkerID: row.WorkerID,
			StreamID: row.StreamID,
			Lease:    domain.Lease{RunID: row.RunID, Epoch: row.LeaseEpoch},
		})
	}

	return cancels, nil
}

// Deregister ends the worker's session and puts the attempts it still holds back in the
// queue, in one transaction. A drain is not the worker's fault, so they do not count as
// lost; an attempt with a pending timeout cancel ends its Run instead. It returns
// domain.ErrSessionEnded when the session has already ended.
func (s *Store) Deregister(ctx context.Context, workerID uuid.UUID) (domain.ReleasedLeases, error) {
	var released domain.ReleasedLeases
	err := s.db.WithTx(ctx, func(tx DB) error {
		_, err := s.queries.WorkerDeregister(ctx, tx, workerID)
		if isNoRowsError(err) {
			return domain.ErrSessionEnded
		}

		if err != nil {
			return fmt.Errorf("end session: %w", err)
		}

		rows, err := s.queries.LeaseReleaseOfWorker(ctx, tx, workerID)
		if err != nil {
			return fmt.Errorf("release leases: %w", err)
		}

		for _, row := range rows {
			if row.Failed {
				released.Failed++
			} else {
				released.Requeued++
			}
		}

		return nil
	})
	if err != nil {
		return domain.ReleasedLeases{}, fmt.Errorf("deregister in transaction: %w", err)
	}

	if released.Requeued > 0 {
		s.notify(ctx, notifier.TopicRunQueue)
	}

	return released, nil
}

// EndDeadWorkers ends at most batchSize sessions with no heartbeat for longer than ttl,
// and puts the attempts they held back in the queue, in one transaction. Each attempt
// counts as lost; a Run lost more than maxLost times fails with attempt_lost instead.
func (s *Store) EndDeadWorkers(ctx context.Context, ttl time.Duration, maxLost, batchSize int) (domain.DeadWorkers, error) {
	var dead domain.DeadWorkers
	err := s.db.WithTx(ctx, func(tx DB) error {
		ids, err := s.queries.WorkerEndDead(ctx, tx, gen.WorkerEndDeadParams{
			Ttl:       interval(&ttl),
			BatchSize: int32(batchSize), //nolint:gosec // A small batch size.
		})
		if err != nil {
			return fmt.Errorf("end dead sessions: %w", err)
		}

		if len(ids) == 0 {
			return nil
		}

		rows, err := s.queries.LeaseRequeueLost(ctx, tx, gen.LeaseRequeueLostParams{
			WorkerIds: ids,
			MaxLost:   int32(maxLost), //nolint:gosec // Validated against a small cap.
		})
		if err != nil {
			return fmt.Errorf("requeue lost leases: %w", err)
		}

		dead.Ended = len(ids)
		for _, row := range rows {
			if row.Failed {
				dead.Failed++
			} else {
				dead.Requeued++
			}
		}

		return nil
	})
	if err != nil {
		return domain.DeadWorkers{}, fmt.Errorf("end dead workers in transaction: %w", err)
	}

	if dead.Requeued > 0 {
		s.notify(ctx, notifier.TopicRunQueue)
	}

	return dead, nil
}

// ListLiveWorkers returns at most params.Limit live workers of the project, newest first,
// each with the names of its Tasks.
func (s *Store) ListLiveWorkers(ctx context.Context, params store.ListWorkersParams) ([]domain.WorkerRecord, error) {
	rows, err := s.queries.WorkerListLive(ctx, s.db, gen.WorkerListLiveParams{
		ProjectID: params.ProjectID,
		AfterID:   params.AfterID,
		PageLimit: params.Limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list live workers: %w", err)
	}

	ended := make([]gen.WorkerListEndedRow, 0, len(rows))
	for _, row := range rows {
		ended = append(ended, gen.WorkerListEndedRow(row))
	}

	return s.addTaskNames(ctx, params.ProjectID, ended)
}

// ListEndedWorkers returns at most params.Limit ended workers of the project, newest
// first, each with the names of its Tasks.
func (s *Store) ListEndedWorkers(ctx context.Context, params store.ListWorkersParams) ([]domain.WorkerRecord, error) {
	rows, err := s.queries.WorkerListEnded(ctx, s.db, gen.WorkerListEndedParams{
		ProjectID: params.ProjectID,
		AfterID:   params.AfterID,
		PageLimit: params.Limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list ended workers: %w", err)
	}

	return s.addTaskNames(ctx, params.ProjectID, rows)
}

// addTaskNames makes the workers of rows, each with the names of its Tasks in the project.
func (s *Store) addTaskNames(ctx context.Context, projectID uuid.UUID, rows []gen.WorkerListEndedRow) ([]domain.WorkerRecord, error) {
	var taskIDs []uuid.UUID
	for _, row := range rows {
		taskIDs = append(taskIDs, row.TaskIds...)
	}

	names := make(map[uuid.UUID]string, len(taskIDs))
	if len(taskIDs) > 0 {
		tasks, err := s.queries.TaskListNamesByIDs(ctx, s.db, gen.TaskListNamesByIDsParams{ProjectID: projectID, Ids: taskIDs})
		if err != nil {
			return nil, fmt.Errorf("list task names: %w", err)
		}

		for _, task := range tasks {
			names[task.ID] = task.Name
		}
	}

	records := make([]domain.WorkerRecord, 0, len(rows))
	for _, row := range rows {
		records = append(records, workerRecordFromRow(row, names))
	}

	return records, nil
}

func (s *Store) DeleteEndedWorkers(ctx context.Context, maxAge time.Duration, batchSize int) (int, error) {
	n, err := s.queries.WorkerDeleteEnded(ctx, s.db, gen.WorkerDeleteEndedParams{
		MaxAge:    interval(&maxAge),
		BatchSize: int32(batchSize), //nolint:gosec // A small batch size.
	})
	if err != nil {
		return 0, fmt.Errorf("delete ended workers: %w", err)
	}

	return int(n), nil
}
