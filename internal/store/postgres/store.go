package postgres

import (
	"github.com/runcoil/runcoil/internal/store"
	"github.com/runcoil/runcoil/internal/store/postgres/gen"
)

// Store keeps the tables of every subject on db. A method that queues a Run or stores an
// Event notifies after its commit.
type Store struct {
	db       DB
	queries  gen.Queries
	notifier store.Notifier
}

// NewStore creates a Store on db.
func NewStore(db DB, queries gen.Queries, notifier store.Notifier) *Store {
	return &Store{db: db, queries: queries, notifier: notifier}
}
