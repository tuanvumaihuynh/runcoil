package runcoil

import (
	"context"
	"fmt"
	"log/slog"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	runcoilv1 "github.com/runcoil/runcoil/proto/gen/go/runcoil/v1"
	"github.com/runcoil/runcoil/sdks/go/internal/runstate"
)

// suspend sends a sleep or a wait, and ends the attempt either way: the Run runs again
// when it wakes or its Event comes.
func (w *Worker) suspend(a *attempt, s runstate.Suspension) {
	logger := a.logger.With(slog.String("step_id", s.StepID))
	session := w.sessionToken()

	err := w.retryCall(a.ctx, w.reportBudget(), func(ctx context.Context) error {
		if s.Sleep != nil {
			_, err := w.rpc.Sleep(ctx, &runcoilv1.SleepRequest{
				Lease:    a.lease(),
				StepId:   s.StepID,
				Duration: durationpb.New(*s.Sleep),
			})
			if err != nil {
				return fmt.Errorf("sleep: %w", err)
			}

			return nil
		}

		req := &runcoilv1.WaitForEventRequest{
			Lease:     a.lease(),
			StepId:    s.StepID,
			EventName: s.Wait.EventName,
			EventKey:  s.Wait.EventKey,
			Timeout:   durationpb.New(s.Wait.Timeout),
		}
		if s.Wait.Since != nil {
			req.Since = timestamppb.New(*s.Wait.Since)
		}

		if _, err := w.rpc.WaitForEvent(ctx, req); err != nil {
			return fmt.Errorf("wait for event: %w", err)
		}

		return nil
	})
	if err != nil {
		w.stepCallFailed(a, logger, session, s.StepID, err)
		return
	}

	if s.Sleep != nil {
		logger.DebugContext(a.ctx, "run sleeps", slog.Duration("duration", *s.Sleep))
	} else {
		logger.DebugContext(a.ctx, "run waits for an event", slog.String("event_name", s.Wait.EventName))
	}

	a.end()
}

// sendEvent stores an Event as a Step of the attempt and returns the Step's record. It
// returns false when the attempt ended; the handler must then stop.
func (w *Worker) sendEvent(a *attempt, e runstate.SendRequest) (runstate.Record, bool) {
	logger := a.logger.With(slog.String("step_id", e.StepID))
	session := w.sessionToken()

	var resp *runcoilv1.WorkerServiceSendEventResponse
	err := w.retryCall(a.ctx, w.reportBudget(), func(ctx context.Context) error {
		var err error
		resp, err = w.rpc.SendEvent(ctx, &runcoilv1.WorkerServiceSendEventRequest{
			Lease:     a.lease(),
			StepId:    e.StepID,
			EventName: e.EventName,
			EventKey:  e.EventKey,
			Payload:   e.Payload,
		})
		if err != nil {
			return fmt.Errorf("send event: %w", err)
		}

		return nil
	})
	if err != nil {
		w.stepCallFailed(a, logger, session, e.StepID, err)
		return runstate.Record{}, false
	}

	return stepRecordFromProto(resp.GetRecord()), true
}
