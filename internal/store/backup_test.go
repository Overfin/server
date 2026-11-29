package store

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// backups lists the copies kept in dir.
func backups(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), backupSuffix) {
			out = append(out, e.Name())
		}
	}
	return out
}

// migrationCount is how many core migrations there are.
func migrationCount(t *testing.T) int {
	t.Helper()
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	return len(names)
}

// dbFile is the file the store's database is in.
func dbFile(t *testing.T, s *Store) string {
	t.Helper()
	var file string
	if err := s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&file); err != nil {
		t.Fatal(err)
	}
	return file
}

// A database with migrations to run is copied first, whole, at the schema
// it was at; the copy is kept next to it, readable by Overfin alone.
func TestBackupBeforeMigrating(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, migrationCount(t)-1)
	s.path = dbFile(t, s)
	s.now = func() time.Time { return time.Date(2026, 11, 29, 3, 4, 5, 0, time.UTC) }
	acct, _, err := s.CreateAccount(ctx, "subject-1", owner("1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	want := s.path + ".20261129-030405.schema" + strconv.Itoa(migrationCount(t)-1) + backupSuffix
	if s.Backup() != want {
		t.Fatalf("copy: %q, want %q", s.Backup(), want)
	}
	if info, err := os.Stat(want); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("copy: %v %v", info, err)
	}
	copied, err := sql.Open("sqlite", "file:"+want+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer copied.Close()
	var version, accounts int
	copied.QueryRow(`PRAGMA user_version`).Scan(&version)
	copied.QueryRow(`SELECT count(*) FROM accounts WHERE id = ?`, acct.ID).Scan(&accounts)
	if version != migrationCount(t)-1 || accounts != 1 {
		t.Errorf("the copy is at schema %d with %d accounts", version, accounts)
	}

	// Nothing to migrate: no copy.
	s.backup = ""
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Backup() != "" || len(backups(t, filepath.Dir(s.path))) != 1 {
		t.Errorf("copied with nothing to migrate: %q %v", s.Backup(), backups(t, filepath.Dir(s.path)))
	}
}

// A new database isn't copied: it holds nothing yet.
func TestNoBackupOfANewDatabase(t *testing.T) {
	s := openTest(t)
	if s.Backup() != "" || len(backups(t, filepath.Dir(s.path))) != 0 {
		t.Errorf("a new database copied: %q", s.Backup())
	}
}

// When the copy can't be made, nothing is migrated.
func TestNoMigrationWithoutBackup(t *testing.T) {
	ctx := context.Background()
	last := migrationCount(t)
	s := openAt(t, last-1)
	// Where nothing can be written: VACUUM INTO fails.
	s.path = filepath.Join(t.TempDir(), "missing", "old.db")
	if err := s.migrate(ctx); err == nil || !strings.Contains(err.Error(), "nothing was migrated") {
		t.Fatalf("migrated without a copy: %v", err)
	}
	var version int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&version)
	if version != last-1 {
		t.Errorf("schema %d, want %d", version, last-1)
	}
}

// Only the last copies are kept, and only the database's own copies are
// touched.
func TestPruneBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "overfin.db")
	names := []string{
		"overfin.db.20261101-000000.schema100.backup",
		"overfin.db.20261102-000000.schema101.backup",
		"overfin.db.20261103-000000.schema102.backup",
		"overfin.db.20261104-000000.schema103.backup",
		"overfin.db.20261105-000000.schema104.backup",
		"other.db.20261101-000000.schema1.backup",
		"overfin.db",
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneBackups(path); err != nil {
		t.Fatal(err)
	}
	got := backups(t, dir)
	want := []string{
		"other.db.20261101-000000.schema1.backup",
		"overfin.db.20261103-000000.schema102.backup",
		"overfin.db.20261104-000000.schema103.backup",
		"overfin.db.20261105-000000.schema104.backup",
	}
	if !slices.Equal(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("the database itself went")
	}
}

// A module's database is copied the same way before its migrations run.
func TestModuleBackupBeforeMigrating(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "demo.db")
	first := fstest.MapFS{"001_first.sql": {Data: []byte(`CREATE TABLE demo_things (id TEXT PRIMARY KEY) STRICT;`)}}
	db, err := OpenModule(ctx, "demo", path, first, nil)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	if n := len(backups(t, dir)); n != 0 {
		t.Fatalf("a new module database copied: %d", n)
	}
	both := fstest.MapFS{
		"001_first.sql":  first["001_first.sql"],
		"002_second.sql": {Data: []byte(`ALTER TABLE demo_things ADD COLUMN note TEXT;`)},
	}
	db, err = OpenModule(ctx, "demo", path, both, nil)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	got := backups(t, dir)
	if len(got) != 1 || !strings.HasPrefix(got[0], "demo.db.") || !strings.HasSuffix(got[0], ".schema1"+backupSuffix) {
		t.Errorf("copies: %v", got)
	}
}
