package domain

import (
	"errors"
	"strings"
	"time"
	"uuid"
)

const (
	MaxEventNameBytes = 255
	MaxEventKeyBytes  = 1024
)

// Event starts a Run of each Task triggered by its name, and resolves the waits on its name
// and key. An empty Key resolves none.
type Event struct {
	ID        uuid.UUID
	ProjectID uuid.UUID
	Name      string
	Key       string
	Payload   []byte
}

// Validate refuses NUL bytes, which PostgreSQL cannot store in text.
func (e Event) Validate() error {
	if strings.ContainsRune(e.Name, 0) {
		return errors.New("event name must not contain a NUL byte")
	}

	if strings.ContainsRune(e.Key, 0) {
		return errors.New("event key must not contain a NUL byte")
	}

	return nil
}

type SleepParams struct {
	WorkerID uuid.UUID
	Lease    Lease
	StepID   string
	Duration time.Duration
}

// WaitParams waits for an Event stored at or after Since, or the Run's creation when
// Since is nil.
type WaitParams struct {
	WorkerID  uuid.UUID
	Lease     Lease
	StepID    string
	EventName string
	EventKey  string
	Timeout   time.Duration
	Since     *time.Time
}

func (p WaitParams) Validate() error {
	if strings.ContainsRune(p.StepID, 0) {
		return errors.New("step id must not contain a NUL byte")
	}

	return Event{Name: p.EventName, Key: p.EventKey}.Validate()
}

// SendEventStepParams stores Event as a Step. The store sets Event.ProjectID.
type SendEventStepParams struct {
	WorkerID uuid.UUID
	Lease    Lease
	StepID   string
	Event    Event
}

// WaitOutcome is Resolved when the lookback found the Event; otherwise the Run waits
// until DeadlineAt.
type WaitOutcome struct {
	Resolved   bool
	DeadlineAt time.Time
}

type ProcessedEvents struct {
	Events  int
	Started int
	Resumed int
}
