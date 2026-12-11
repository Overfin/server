package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// Modules keep their data in databases of their own: a module only ever
// sees its own tables, and reaches the core's data through its host, never
// directly (the core has authority over modules).

// OpenModule opens (or creates) a module's own database at path, with the
// same settings as the core's, and applies its migrations (001_….sql,
// 002_….sql…) that haven't run yet, each in its own transaction. A
// database with migrations to run is copied first, like the core's
// (backup.go), and the copy logged to logger (nil: not logged).
func OpenModule(ctx context.Context, module, path string, migrations fs.FS, logger *slog.Logger) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+
		"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=temp_store(2)")
	if err != nil {
		return nil, fmt.Errorf("store: module %s: %w", module, err)
	}
	db.SetMaxOpenConns(1)
	copied, err := migrateModule(ctx, db, module, path, migrations, time.Now())
	if err != nil {
		db.Close()
		return nil, err
	}
	if copied != "" && logger != nil {
		logger.Info("a module's database copied before migrating it", "module", module, "copy", copied)
	}
	return db, nil
}

var moduleMigrationName = regexp.MustCompile(`^(\d{3})_[a-z0-9_]+\.sql$`)

// migrateModule applies a module's migrations; the database's user_version
// counts those applied. It returns the copy made of the database at path
// before migrating it, or "" when nothing needed migrating.
func migrateModule(ctx context.Context, db *sql.DB, module, path string, migrations fs.FS, now time.Time) (string, error) {
	if migrations == nil {
		return "", nil
	}
	var current int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&current); err != nil {
		return "", fmt.Errorf("store: module %s: reading its schema version: %w", module, err)
	}
	entries, err := fs.ReadDir(migrations, ".")
	if err != nil {
		return "", fmt.Errorf("store: module %s migrations: %w", module, err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if current > len(names) {
		return "", fmt.Errorf("store: module %s's database is at schema %d, newer than this Overfin knows (%d): run the Overfin that migrated it, or restore the database copied before it ran (%s)", module, current, len(names), backupHint(path))
	}
	for i, name := range names {
		m := moduleMigrationName.FindStringSubmatch(name)
		if m == nil || m[1] != fmt.Sprintf("%03d", i+1) {
			return "", fmt.Errorf("store: module %s migration %s is misnamed or out of sequence", module, name)
		}
	}
	// Copied first, as the core's is (migrate).
	var copied string
	if current > 0 && current < len(names) {
		copied, err = backupDatabase(ctx, db, path, current, now)
		if err != nil {
			return "", fmt.Errorf("store: module %s: copying its database before migrating it, so nothing was migrated: %w", module, err)
		}
	}
	for i, name := range names {
		version := i + 1
		if version <= current {
			continue
		}
		body, err := fs.ReadFile(migrations, name)
		if err != nil {
			return "", err
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return "", err
		}
		// PRAGMA can't take a parameter; version is a number we made.
		if _, err := tx.ExecContext(ctx, string(body)+fmt.Sprintf(";\nPRAGMA user_version = %d;", version)); err != nil {
			tx.Rollback()
			return "", fmt.Errorf("store: module %s, applying %s: %w", module, name, err)
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
	}
	return copied, nil
}

// MoveModuleTables moves a module's tables from the core's database, where
// modules used to keep them, into its own database at path: once, for
// installs from before modules had databases of their own. A module's
// tables are the ones named after it ("watchlist", "invites_uses"). The
// module's own database must be migrated already; rows are copied column by
// column, then the old tables dropped. It returns how many tables moved.
func (s *Store) MoveModuleTables(ctx context.Context, module, path string) (int, error) {
	var ran bool
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) > 0 FROM module_migrations WHERE module = ?`, module).Scan(&ran); err != nil {
		return 0, err
	}
	if !ran {
		return 0, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM sqlite_master
		WHERE type = 'table' AND (name = ? OR name LIKE ? ESCAPE '\')`, module, strings.ReplaceAll(module, "_", `\_`)+`\_%`)
	if err != nil {
		return 0, err
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return 0, err
		}
		tables = append(tables, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	// One connection: ATTACH stays on it for the whole move.
	if _, err := s.db.ExecContext(ctx, `ATTACH DATABASE ? AS modulestore`, "file:"+path); err != nil {
		return 0, err
	}
	defer s.db.ExecContext(context.Background(), `DETACH DATABASE modulestore`)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// The module's own tables may reference each other: foreign keys are
	// checked at commit only, once every table is copied.
	if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
		return 0, err
	}
	for _, table := range tables {
		cols, err := sharedColumns(ctx, tx, table)
		if err != nil {
			return 0, err
		}
		if len(cols) > 0 {
			list := `"` + strings.Join(cols, `", "`) + `"`
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`INSERT OR IGNORE INTO modulestore."%s" (%s) SELECT %s FROM main."%s"`,
				table, list, list, table)); err != nil {
				return 0, fmt.Errorf("store: moving %s: %w", table, err)
			}
		}
	}
	// Dropped children first, so no foreign key in the core's database
	// stands in the way.
	for _, table := range slices.Backward(tables) {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DROP TABLE main."%s"`, table)); err != nil {
			return 0, fmt.Errorf("store: dropping %s: %w", table, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM module_migrations WHERE module = ?`, module); err != nil {
		return 0, err
	}
	return len(tables), tx.Commit()
}

// sharedColumns lists the columns table has in both the core's database and
// the module's.
func sharedColumns(ctx context.Context, tx *sql.Tx, table string) ([]string, error) {
	columns := func(schema string) ([]string, error) {
		rows, err := tx.QueryContext(ctx, fmt.Sprintf(`SELECT name FROM %s.pragma_table_info(?)`, schema), table)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, err
			}
			out = append(out, name)
		}
		return out, rows.Err()
	}
	old, err := columns("main")
	if err != nil {
		return nil, err
	}
	now, err := columns("modulestore")
	if err != nil {
		return nil, err
	}
	var shared []string
	for _, c := range old {
		if slices.Contains(now, c) {
			shared = append(shared, c)
		}
	}
	return shared, nil
}

// Forgetter is told when profiles and accounts are deleted, so data kept
// elsewhere (modules' own databases) goes with them. Each tells the
// modules named in only, or every one when only is nil, and returns those
// that failed: they're told again later (RetryForgets).
type Forgetter interface {
	ForgetProfiles(ctx context.Context, profileIDs []string, only []string) (failed []string)
	ForgetAccount(ctx context.Context, accountID string, only []string) (failed []string)
}

// SetForgetter sets who's told of deletions. Set it before serving.
func (s *Store) SetForgetter(f Forgetter) { s.forget = f }

// forgotten tells the forgetter, if any, that profiles (and an account)
// are gone. The core's deletion is committed: the request ending now (its
// client gone) must not stop the modules' (rules 66, 89). A module that
// fails is noted, to be told again.
func (s *Store) forgotten(ctx context.Context, profileIDs []string, accountID string) {
	if s.forget == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if len(profileIDs) > 0 {
		for _, m := range s.forget.ForgetProfiles(ctx, profileIDs, nil) {
			s.forgetLater(ctx, m, "", profileIDs)
		}
	}
	if accountID != "" {
		for _, m := range s.forget.ForgetAccount(ctx, accountID, nil) {
			s.forgetLater(ctx, m, accountID, nil)
		}
	}
}

// forgetLater notes that module is to be told again of profiles or an
// account gone.
func (s *Store) forgetLater(ctx context.Context, module, accountID string, profileIDs []string) {
	if profileIDs == nil {
		profileIDs = []string{}
	}
	ids, _ := json.Marshal(profileIDs)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO forgets_pending (module, account_id, profile_ids, failed_at)
		VALUES (?, ?, ?, ?)`, module, accountID, string(ids), s.now().Unix()); err != nil {
		slog.Error("could not note a module's forgetting to try again", "module", module, "err", err)
	}
}

// RetryForgets tells modules again of deletions they failed to forget,
// and returns how many are still waiting.
func (s *Store) RetryForgets(ctx context.Context) (int, error) {
	if s.forget == nil {
		return 0, nil
	}
	type pending struct {
		row             int64
		module, account string
		profiles        []string
	}
	rows, err := s.db.QueryContext(ctx, `SELECT rowid, module, account_id, profile_ids FROM forgets_pending ORDER BY rowid`)
	if err != nil {
		return 0, err
	}
	var all []pending
	for rows.Next() {
		var p pending
		var ids string
		if err := rows.Scan(&p.row, &p.module, &p.account, &ids); err != nil {
			rows.Close()
			return 0, err
		}
		if err := json.Unmarshal([]byte(ids), &p.profiles); err != nil {
			rows.Close()
			return 0, err
		}
		all = append(all, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	left := 0
	for _, p := range all {
		only := []string{p.module}
		var failed []string
		if len(p.profiles) > 0 {
			failed = s.forget.ForgetProfiles(ctx, p.profiles, only)
		}
		if len(failed) == 0 && p.account != "" {
			failed = s.forget.ForgetAccount(ctx, p.account, only)
		}
		if len(failed) > 0 {
			left++
			continue
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM forgets_pending WHERE rowid = ?`, p.row); err != nil {
			return 0, err
		}
	}
	return left, nil
}
