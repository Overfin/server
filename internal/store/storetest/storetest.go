// Package storetest gives tests a database already at Overfin's current
// schema. Migrating a new database runs every migration: about a second,
// and some 16 under the race detector, for each test that opens one. Here
// it's done once per test binary, and each test gets a copy of the file,
// which store.Open opens with nothing left to migrate.
//
// The migrations themselves stay tested from an empty database by the
// store package's own tests.
package storetest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/overfin/server/internal/store"
)

// migrated is the file of a new database, migrated once.
var migrated = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "storetest")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "migrated.db")
	s, err := store.Open(context.Background(), path, nil)
	if err != nil {
		return nil, err
	}
	if err := s.Close(); err != nil {
		return nil, err
	}
	// Closing its last connection folds the write-ahead log into the
	// file: the file alone is the whole database.
	if _, err := os.Stat(path + "-wal"); err == nil {
		return nil, errors.New("storetest: the migrated database kept a write-ahead log after closing")
	}
	return os.ReadFile(path)
})

// Prepare writes a migrated database at path, for store.Open to open.
func Prepare(t testing.TB, path string) {
	t.Helper()
	data, err := migrated()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Path is a migrated database in t's temporary folder.
func Path(t testing.TB) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.db")
	Prepare(t, path)
	return path
}
