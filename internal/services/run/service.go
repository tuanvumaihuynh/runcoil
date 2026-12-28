package run

import (
	"errors"
	"time"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/apperr"
	"github.com/runcoil/runcoil/internal/services"
	"github.com/runcoil/runcoil/internal/store"
)

// The errors the service returns to clients.
var (
	ErrRunNotFound      = apperr.NotFound(apperr.CodeNotFound, "run not found")
	ErrInvalidPageToken = apperr.Invalid(apperr.CodeInvalidRequest, "page token is not valid").WithDetail("field", "pageToken")
	ErrTaskNotFound     = apperr.NotFound(apperr.CodeTaskNotFound, "task not found")
	ErrTaskArchived     = apperr.FailedPrecondition(apperr.CodeTaskArchived, "task is archived: no worker declares it any more")
	ErrInputNotJSON     = apperr.Invalid(apperr.CodeInvalidRequest, "input is not JSON").WithDetail("field", "input")
	ErrKeyHasNUL        = apperr.Invalid(apperr.CodeInvalidRequest, "idempotency key must not contain a NUL byte").
				WithDetail("field", "idempotencyKey")
)

// Config is the configuration of the run service.
type Config struct {
	IdempotencyWindow time.Duration
}

// RegisterFlags declares every key with its default and help text.
func (c *Config) RegisterFlags(fs *pflag.FlagSet) {
	fs.DurationVar(&c.IdempotencyWindow, "idempotency.window", 24*time.Hour, "How long an idempotency key of Invoke or SendEvent returns the Run or Event it made.")
}

// Validate checks the configuration.
func (c *Config) Validate() error {
	if c.IdempotencyWindow <= 0 {
		return errors.New("window must be positive")
	}

	return nil
}

var _ services.RunService = (*Service)(nil)

// Service creates and reads the Runs of a project.
type Service struct {
	cfg      Config
	runStore store.RunStore
	notifier store.Notifier
}

// New creates the run service.
func New(cfg Config, runStore store.RunStore, notifier store.Notifier) *Service {
	return &Service{cfg: cfg, runStore: runStore, notifier: notifier}
}
