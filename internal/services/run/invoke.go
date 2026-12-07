package run

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/internal/apperr"
	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/services"
	"github.com/runcoil/runcoil/internal/store"
)

// InvokeTask creates a Run of a Task of the project and returns its ID. Input is JSON
// text; empty input is no input, and a delay under a microsecond is no delay. With an
// idempotency key, a resend of the same request within the idempotency window returns the
// same Run, and the same key with another request is refused with the ID of the Run that
// holds it.
func (s *Service) InvokeTask(ctx context.Context, params services.InvokeTaskParams) (uuid.UUID, error) {
	input := params.Input
	if len(input) == 0 {
		input = nil
	}

	// PostgreSQL keeps an interval in microseconds, so a shorter delay would be stored as
	// zero yet still send the Run through run_delayed.
	var delay *time.Duration
	if params.Delay != nil && *params.Delay >= time.Microsecond {
		d := params.Delay.Truncate(time.Microsecond)
		delay = &d
	}

	if len(input) > domain.MaxInputBytes {
		return uuid.Nil(), apperr.Invalid(apperr.CodeInputTooLarge,
			fmt.Sprintf("input is %d bytes, over the limit of %d bytes", len(input), domain.MaxInputBytes))
	}

	if input != nil && !json.Valid(input) {
		return uuid.Nil(), ErrInputNotJSON
	}

	runID, err := s.runStore.InvokeTask(ctx, store.InvokeTaskParams{
		ID:             uuid.NewV7(),
		ProjectID:      params.ProjectID,
		App:            params.App,
		Task:           params.Task,
		Input:          input,
		Delay:          delay,
		IdempotencyKey: params.IdempotencyKey,
		Fingerprint:    fingerprint(params.App, params.Task, input, delay),
		KeyTTL:         s.cfg.IdempotencyWindow,
	})
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrTaskNotFound):
			return uuid.Nil(), ErrTaskNotFound
		case errors.Is(err, domain.ErrIdempotencyConflict):
			return uuid.Nil(), apperr.Conflict(apperr.CodeIdempotencyConflict,
				"idempotency key was sent with another request").WithDetail("run_id", runID.String())
		}

		return uuid.Nil(), fmt.Errorf("invoke task: %w", err)
	}

	return runID, nil
}

// fingerprint is the hash of what an Invoke asks for, so a resend matches its first call
// and another request with the same key does not. Each part is prefixed by its length,
// so two different requests never hash the same parts.
func fingerprint(app, task string, input []byte, delay *time.Duration) []byte {
	h := sha256.New()
	for _, part := range [][]byte{[]byte(app), []byte(task), input} {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(part))))
		h.Write(part)
	}

	if delay != nil {
		h.Write([]byte{1})
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(*delay))) //nolint:gosec // A delay is never negative.
	} else {
		h.Write([]byte{0})
	}

	return h.Sum(nil)
}
