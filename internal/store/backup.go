package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Before migrations run on a database that has some to run, Overfin copies
// it next to itself: a migration that fails, or an Overfin that turns out
// wrong, leaves a database the previous Overfin refuses (it's newer), and
// the copy is the way back. The core's database and each module's are
// copied the same way.

// keptBackups is how many copies of each database are kept: the oldest go
// once there are more.
const keptBackups = 3

// backupSuffix ends every copy's name, after the database's own name, the
// time and the schema it was at: overfin.db.20261129-030405.schema141.backup.
const backupSuffix = ".backup"

// backupDatabase copies the database at path, open as db, with VACUUM INTO
// (a whole, consistent copy, even in WAL mode), keeps the last keptBackups
// copies and returns the new copy's path. schema is the version the
// database is at, in the copy's name with the time.
func backupDatabase(ctx context.Context, db *sql.DB, path string, schema int, now time.Time) (string, error) {
	copied := fmt.Sprintf("%s.%s.schema%d%s", path, now.UTC().Format("20060102-150405"), schema, backupSuffix)
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, copied); err != nil {
		return "", fmt.Errorf("copying %s to %s: %w", filepath.Base(path), copied, err)
	}
	// It holds what the database holds: only Overfin reads it.
	if err := os.Chmod(copied, 0o600); err != nil {
		return "", err
	}
	if err := pruneBackups(path); err != nil {
		return "", err
	}
	return copied, nil
}

// pruneBackups deletes the copies of the database at path but the newest
// keptBackups (their names sort by time).
func pruneBackups(path string) error {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return err
	}
	prefix := filepath.Base(path) + "."
	var copies []string
	for _, e := range entries {
		if name := e.Name(); !e.IsDir() && strings.HasPrefix(name, prefix) && strings.HasSuffix(name, backupSuffix) {
			copies = append(copies, name)
		}
	}
	sort.Strings(copies)
	for len(copies) > keptBackups {
		if err := os.Remove(filepath.Join(filepath.Dir(path), copies[0])); err != nil {
			return err
		}
		copies = copies[1:]
	}
	return nil
}

// backupHint says where the copies of the database at path are, for an
// error that sends the operator to them.
func backupHint(path string) string {
	if path == "" {
		return "Overfin copies it before migrating"
	}
	return fmt.Sprintf("Overfin keeps the last %d, next to it: %s.*%s", keptBackups, filepath.Base(path), backupSuffix)
}

// Backup is the copy of the database made before migrating it as it was
// opened, or "" when nothing needed migrating.
func (s *Store) Backup() string { return s.backup }
