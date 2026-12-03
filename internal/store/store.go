// Package store implements the FlowState M1 SQLite-backed event store.
//
// It owns workspace database lifecycle (open, pragmas, forward-only
// versioned migrations), the single serialized event writer per session
// (0-based contiguous seq, canonical sorted-key JSON payloads with
// payload_sha256 enforcement), verified replay, and the derived JSONL
// export. SQLite is the source of truth per specs/DATA-MODEL.md §5.
package store

import (
	"context"
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite" // CGO-free SQLite driver (T019-qualified)
)

// openDSN opens dsn and, when migrate is set, brings the schema up to date.
func openDSN(dsn, path string, migrate bool) (*Store, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Force a single connection so all access shares one serialization
	// domain; the event writer is serialized by design.
	db.SetMaxOpenConns(1)
	if err := db.PingContext(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	s := &Store{db: db, path: path, locks: NewLockTable()}
	if err := s.openORM(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if !migrate {
		return s, nil
	}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Open opens (creating if needed) the workspace database at path and
// applies pragmas: WAL journal mode, synchronous=NORMAL and
// foreign_keys=ON, per DATA-MODEL §1. Callers must Close when done.
func Open(path string) (*Store, error) {
	return openDSN(fileDSN(path, "_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)"), path, true)
}

// OpenMemory opens an in-memory database using the same pragmas and
// migrations; useful for tests.
func OpenMemory() (*Store, error) {
	return openDSN("file::memory:?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)", "", true)
}

// DB returns the open database handle, or nil after Close. Adapters
// that bind their own ORM to the same file (the receipt logs and
// metadata.Emit) use it; the Store keeps ownership, so callers must
// not close the handle themselves. The pool holds one connection.
func (s *Store) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

// Close closes the underlying database handle. Operations after Close
// fail with ErrClosed.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return ErrClosed
	}
	err := s.db.Close()
	s.db = nil
	s.gdb = nil
	return err
}
