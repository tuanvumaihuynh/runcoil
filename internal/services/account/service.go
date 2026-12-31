package account

import (
	"context"
	"errors"
	"time"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/apperr"
	"github.com/runcoil/runcoil/internal/services"
	"github.com/runcoil/runcoil/internal/store"
)

// The errors the service returns to clients.
var (
	ErrWrongLogin       = apperr.Unauthenticated(apperr.CodeUnauthenticated, "wrong login or password")
	ErrNotSignedIn      = apperr.Unauthenticated(apperr.CodeUnauthenticated, "not signed in")
	ErrPermissionDenied = apperr.PermissionDenied(apperr.CodePermissionDenied, "permission denied")
	ErrProjectNotFound  = apperr.NotFound(apperr.CodeNotFound, "project not found")
)

const minSessionMaxInactive = 5 * time.Minute

// Config is the configuration of the accounts and their sessions.
type Config struct {
	SessionMaxLifetime time.Duration
	SessionMaxInactive time.Duration

	BootstrapAdminUsername string
	BootstrapAdminPassword string
}

// RegisterFlags declares every key with its default and help text.
func (c *Config) RegisterFlags(fs *pflag.FlagSet) {
	fs.DurationVar(&c.SessionMaxLifetime, "session.max-lifetime", 30*24*time.Hour, "Longest time a dashboard session lasts.")
	RegisterSessionMaxInactive(fs, &c.SessionMaxInactive)
}

// RegisterSessionMaxInactive declares the one key of the section that the scheduler also
// needs.
func RegisterSessionMaxInactive(fs *pflag.FlagSet, maxInactive *time.Duration) {
	fs.DurationVar(maxInactive, "session.max-inactive", 7*24*time.Hour, "Time without activity after which a dashboard session ends.")
}

// Validate checks the configuration.
func (c *Config) Validate() error {
	if c.SessionMaxLifetime <= 0 {
		return errors.New("max lifetime must be positive")
	}

	return ValidateSessionMaxInactive(c.SessionMaxInactive)
}

// ValidateSessionMaxInactive checks session.max-inactive. A session records its activity at
// most once a minute, so a shorter limit would end sessions in use.
func ValidateSessionMaxInactive(maxInactive time.Duration) error {
	if maxInactive < minSessionMaxInactive {
		return errors.New("max inactive must be at least 5m")
	}

	return nil
}

var _ services.AccountService = (*Service)(nil)

// Service signs users in and out, manages their passwords and decides what they may do.
type Service struct {
	cfg          Config
	userStore    store.UserStore
	sessionStore store.SessionStore
	projectStore store.ProjectStore
	now          func() time.Time

	dummyHash string
}

// New creates the account service.
func New(cfg Config, userStore store.UserStore, sessionStore store.SessionStore, projectStore store.ProjectStore) *Service {
	dummyHash, _ := HashPassword(context.Background(), "")

	return &Service{
		cfg:          cfg,
		userStore:    userStore,
		sessionStore: sessionStore,
		projectStore: projectStore,
		now:          time.Now,
		dummyHash:    dummyHash,
	}
}
