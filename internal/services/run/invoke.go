package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/internal/apperr"
	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/services"
	"github.com/runcoil/runcoil/internal/store"
)

// InvokeTask creates a Run of a Task of the project and returns its ID. Input is JSON
// text; empty input is no input, and a delay under a microsecond is no delay. With an
// idempotency key, a call within the idempotency window with a key already used returns
// the Run that key made, whatever the rest of the request.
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

	if params.IdempotencyKey != nil && strings.ContainsRune(*params.IdempotencyKey, 0) {
		return uuid.Nil(), ErrKeyHasNUL
	}

	runID, err := s.runStore.InvokeTask(ctx, store.InvokeTaskParams{
		ID:             uuid.NewV7(),
		ProjectID:      params.ProjectID,
		TaskID:         params.TaskID,
		App:            params.App,
		Task:           params.Task,
		Input:          input,
		Delay:          delay,
		IdempotencyKey: params.IdempotencyKey,
		KeyTTL:         s.cfg.IdempotencyWindow,
	})
	if err != nil {
		if errors.Is(err, domain.ErrTaskNotFound) {
			return uuid.Nil(), ErrTaskNotFound
		}

		if errors.Is(err, domain.ErrTaskArchived) {
			return uuid.Nil(), ErrTaskArchived
		}

		return uuid.Nil(), fmt.Errorf("invoke task: %w", err)
	}

	if delay == nil {
		s.notifier.Notify(ctx, store.TopicRunQueue)
	}

	return runID, nil
}
