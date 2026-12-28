package dispatcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"uuid"

	"github.com/runcoil/runcoil/internal/apperr"
	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/store"
)

// Sleep ends the attempt and puts its Run to sleep. The worker's slot is free.
func (s *Service) Sleep(ctx context.Context, params domain.SleepParams) error {
	wakeAt, err := s.runStore.Sleep(ctx, params)
	if err != nil {
		return s.leaseCallError(params.WorkerID, params.Lease, "sleep", err)
	}

	s.release(params.WorkerID, params.Lease)
	s.logger.DebugContext(ctx, "run sleeps",
		slog.String("run_id", params.Lease.RunID.String()),
		slog.String("step_id", params.StepID),
		slog.Time("wake_at", wakeAt),
	)

	return nil
}

// WaitForEvent ends the attempt, and its Run waits for the Event or is queued with it.
// The worker's slot is free.
func (s *Service) WaitForEvent(ctx context.Context, params domain.WaitParams) error {
	if err := params.Validate(); err != nil {
		return apperr.Invalid(apperr.CodeInvalidRequest, err.Error())
	}

	outcome, err := s.runStore.WaitForEvent(ctx, params)
	if err != nil {
		return s.leaseCallError(params.WorkerID, params.Lease, "wait for event", err)
	}

	s.release(params.WorkerID, params.Lease)
	if outcome.Resolved {
		s.notifier.Notify(ctx, store.TopicRunQueue)
	}

	s.logger.DebugContext(ctx, "run waits for an event",
		slog.String("run_id", params.Lease.RunID.String()),
		slog.String("step_id", params.StepID),
		slog.String("event_name", params.EventName),
		slog.Bool("resolved", outcome.Resolved),
	)

	return nil
}

// SendEventStep stores an Event as a Step of the attempt, which goes on.
func (s *Service) SendEventStep(ctx context.Context, params domain.SendEventStepParams) (domain.StepRecord, error) {
	if err := params.Event.Validate(); err != nil {
		return domain.StepRecord{}, apperr.Invalid(apperr.CodeInvalidRequest, err.Error())
	}

	if n := len(params.Event.Payload); n > domain.MaxOutputBytes {
		return domain.StepRecord{}, apperr.Invalid(apperr.CodeOutputTooLarge,
			fmt.Sprintf("event payload is %d bytes, over the limit of %d bytes", n, domain.MaxOutputBytes))
	}

	record, err := s.runStore.SendEventStep(ctx, params)
	if err != nil {
		return domain.StepRecord{}, s.leaseCallError(params.WorkerID, params.Lease, "send event", err)
	}

	s.notifier.Notify(ctx, store.TopicEventInbox)

	return record, nil
}

// leaseCallError maps the error of a call on a lease. A lease the worker lost or whose
// Run its cancel ended is no longer the worker's.
func (s *Service) leaseCallError(workerID uuid.UUID, lease domain.Lease, call string, err error) error {
	switch {
	case errors.Is(err, domain.ErrStaleLease):
		s.release(workerID, lease)
		return errStaleLease
	case errors.Is(err, domain.ErrRunCancelled):
		s.release(workerID, lease)
		return errRunCancelled
	default:
		return fmt.Errorf("%s: %w", call, err)
	}
}
