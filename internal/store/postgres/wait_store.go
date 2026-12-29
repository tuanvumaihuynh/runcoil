package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/pubsub"
	"github.com/runcoil/runcoil/internal/store/postgres/gen"
)

// withLease runs fn in a transaction that holds the lease. A lease with a pending cancel
// ends its Run instead, and withLease returns domain.ErrRunCancelled after the commit.
func (s *Store) withLease(
	ctx context.Context,
	workerID uuid.UUID,
	lease domain.Lease,
	fn func(tx DB, held gen.LeaseLockRow) error,
) error {
	cancelled := false
	err := s.db.WithTx(ctx, func(tx DB) error {
		held, err := s.queries.LeaseLock(ctx, tx, gen.LeaseLockParams{
			RunID:      lease.RunID,
			LeaseEpoch: lease.Epoch,
			WorkerID:   workerID,
		})
		if isNoRowsError(err) {
			return domain.ErrStaleLease
		}

		if err != nil {
			return fmt.Errorf("lock lease: %w", err)
		}

		if held.CancelReason != nil {
			cancelled = true
			return s.endCancelled(ctx, tx, workerID, lease)
		}

		return fn(tx, held)
	})
	if err != nil {
		return err
	}

	if cancelled {
		return domain.ErrRunCancelled
	}

	return nil
}

// Sleep ends the attempt and puts the Run to sleep until the duration has passed, and
// returns when it wakes.
func (s *Store) Sleep(ctx context.Context, params domain.SleepParams) (time.Time, error) {
	var wakeAt time.Time
	err := s.withLease(ctx, params.WorkerID, params.Lease, func(tx DB, _ gen.LeaseLockRow) error {
		var err error
		wakeAt, err = s.queries.LeaseSuspendSleep(ctx, tx, gen.LeaseSuspendSleepParams{
			Duration:   interval(&params.Duration),
			StepID:     params.StepID,
			RunID:      params.Lease.RunID,
			LeaseEpoch: params.Lease.Epoch,
			WorkerID:   params.WorkerID,
		})
		if err != nil {
			return fmt.Errorf("suspend sleep: %w", err)
		}

		return nil
	})
	if err != nil {
		return time.Time{}, fmt.Errorf("sleep: %w", err)
	}

	return wakeAt, nil
}

// WaitForEvent ends the attempt. An Event already stored resolves the wait and queues the
// Run; otherwise the Run waits in run_waits. The key lock makes the lookback and the
// insert one step for the Event processor, so an Event stored in between is not missed.
func (s *Store) WaitForEvent(ctx context.Context, params domain.WaitParams) (domain.WaitOutcome, error) {
	var outcome domain.WaitOutcome
	err := s.withLease(ctx, params.WorkerID, params.Lease, func(tx DB, held gen.LeaseLockRow) error {
		err := s.queries.EventKeyLock(ctx, tx, gen.EventKeyLockParams{
			ProjectID: held.ProjectID,
			Name:      params.EventName,
			Key:       params.EventKey,
		})
		if err != nil {
			return fmt.Errorf("lock event key: %w", err)
		}

		event, err := s.queries.EventFindSince(ctx, tx, gen.EventFindSinceParams{
			ProjectID: held.ProjectID,
			Name:      params.EventName,
			Key:       params.EventKey,
			Since:     params.Since,
			RunID:     params.Lease.RunID,
		})
		if err == nil {
			_, err = s.queries.LeaseResolveWait(ctx, tx, gen.LeaseResolveWaitParams{
				RunID:      params.Lease.RunID,
				LeaseEpoch: params.Lease.Epoch,
				WorkerID:   params.WorkerID,
				StepID:     params.StepID,
				Payload:    event.Payload,
			})
			if err != nil {
				return fmt.Errorf("resolve wait: %w", err)
			}

			outcome.Resolved = true

			return nil
		}

		if !isNoRowsError(err) {
			return fmt.Errorf("find event: %w", err)
		}

		outcome.DeadlineAt, err = s.queries.LeaseSuspendWait(ctx, tx, gen.LeaseSuspendWaitParams{
			StepID:     params.StepID,
			EventName:  params.EventName,
			EventKey:   params.EventKey,
			Since:      params.Since,
			Timeout:    interval(&params.Timeout),
			RunID:      params.Lease.RunID,
			LeaseEpoch: params.Lease.Epoch,
			WorkerID:   params.WorkerID,
		})
		if err != nil {
			return fmt.Errorf("suspend wait: %w", err)
		}

		return nil
	})
	if err != nil {
		return domain.WaitOutcome{}, fmt.Errorf("wait for event: %w", err)
	}

	if outcome.Resolved {
		s.pubsub.Publish(ctx, pubsub.TopicRunQueue)
	}

	return outcome, nil
}

// SendEventStep stores the Event and its send Step, and returns the Step's record. A send
// Step already stored is returned as it is, and no second Event is stored.
func (s *Store) SendEventStep(ctx context.Context, params domain.SendEventStepParams) (domain.StepRecord, error) {
	var record domain.StepRecord
	stored := false
	err := s.withLease(ctx, params.WorkerID, params.Lease, func(tx DB, held gen.LeaseLockRow) error {
		existing, found, err := s.getStep(ctx, tx, params.Lease.RunID, params.StepID)
		if err != nil {
			return fmt.Errorf("read step: %w", err)
		}

		if found && existing.Kind == domain.StepKindSend {
			record = existing
			return nil
		}

		event := params.Event
		event.ProjectID = held.ProjectID
		if err := s.createEvent(ctx, tx, event); err != nil {
			return err
		}

		output, err := json.Marshal(event.ID.String())
		if err != nil {
			return fmt.Errorf("encode event id: %w", err)
		}

		err = s.queries.StepCreateSend(ctx, tx, gen.StepCreateSendParams{
			RunID:  params.Lease.RunID,
			StepID: params.StepID,
			Output: output,
		})
		if err != nil {
			return fmt.Errorf("create step: %w", err)
		}

		record = domain.StepRecord{StepID: params.StepID, Kind: domain.StepKindSend, Output: output}
		stored = true

		return nil
	})
	if err != nil {
		return domain.StepRecord{}, fmt.Errorf("send event step: %w", err)
	}

	if stored {
		s.pubsub.Publish(ctx, pubsub.TopicEventInbox)
	}

	return record, nil
}

// createEvent stores the Event and puts it in the inbox.
func (s *Store) createEvent(ctx context.Context, tx DB, event domain.Event) error {
	var key *string
	if event.Key != "" {
		key = &event.Key
	}

	err := s.queries.EventCreate(ctx, tx, gen.EventCreateParams{
		ID:        event.ID,
		ProjectID: event.ProjectID,
		Name:      event.Name,
		Key:       key,
		Payload:   event.Payload,
	})
	if err != nil {
		return fmt.Errorf("create event: %w", err)
	}

	if err := s.queries.EventInboxAdd(ctx, tx, gen.EventInboxAddParams{EventID: event.ID, ProjectID: event.ProjectID}); err != nil {
		return fmt.Errorf("add event to inbox: %w", err)
	}

	return nil
}

// ProcessEvents takes at most batchSize Events from the inbox, starts the Runs their
// triggers ask for, and resumes the Runs that wait for them. The key locks come before the
// resolve and in a statement of their own, so the resolve sees every wait committed on
// those keys.
func (s *Store) ProcessEvents(ctx context.Context, batchSize int) (domain.ProcessedEvents, error) {
	var processed domain.ProcessedEvents
	err := s.db.WithTx(ctx, func(tx DB) error {
		ids, err := s.queries.EventInboxTake(ctx, tx, int32(batchSize)) //nolint:gosec // A small batch size.
		if err != nil {
			return fmt.Errorf("take inbox batch: %w", err)
		}

		if len(ids) == 0 {
			return nil
		}

		started, err := s.startTriggeredRuns(ctx, tx, ids)
		if err != nil {
			return err
		}

		if err := s.queries.EventKeysLock(ctx, tx, ids); err != nil {
			return fmt.Errorf("lock event keys: %w", err)
		}

		runs, err := s.queries.WaitResolveForEvents(ctx, tx, ids)
		if err != nil {
			return fmt.Errorf("resolve waits: %w", err)
		}

		processed = domain.ProcessedEvents{Events: len(ids), Started: started, Resumed: len(runs)}

		return nil
	})
	if err != nil {
		return domain.ProcessedEvents{}, fmt.Errorf("process events in transaction: %w", err)
	}

	if processed.Started > 0 || processed.Resumed > 0 {
		s.pubsub.Publish(ctx, pubsub.TopicRunQueue)
	}

	return processed, nil
}

// startTriggeredRuns queues a Run for each Event of eventIDs and each Task triggered by its
// name, and returns how many.
func (s *Store) startTriggeredRuns(ctx context.Context, tx DB, eventIDs []uuid.UUID) (int, error) {
	pairs, err := s.queries.TaskTriggerListForEvents(ctx, tx, eventIDs)
	if err != nil {
		return 0, fmt.Errorf("list triggers: %w", err)
	}

	if len(pairs) == 0 {
		return 0, nil
	}

	params := gen.RunCreateTriggeredParams{
		Ids:      make([]uuid.UUID, len(pairs)),
		EventIds: make([]uuid.UUID, len(pairs)),
		TaskIds:  make([]uuid.UUID, len(pairs)),
	}
	for i, p := range pairs {
		params.Ids[i] = uuid.NewV7()
		params.EventIds[i] = p.EventID
		params.TaskIds[i] = p.TaskID
	}

	if err := s.queries.RunCreateTriggered(ctx, tx, params); err != nil {
		return 0, fmt.Errorf("create triggered runs: %w", err)
	}

	return len(pairs), nil
}

// ExpireWaits times out at most batchSize waits past their deadline, and returns how many.
func (s *Store) ExpireWaits(ctx context.Context, batchSize int) (int, error) {
	ids, err := s.queries.WaitExpire(ctx, s.db, int32(batchSize)) //nolint:gosec // A small batch size.
	if err != nil {
		return 0, fmt.Errorf("expire waits: %w", err)
	}

	if len(ids) > 0 {
		s.pubsub.Publish(ctx, pubsub.TopicRunQueue)
	}

	return len(ids), nil
}
