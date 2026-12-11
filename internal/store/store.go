// Package store keeps Overfin's data in SQLite: accounts, profiles and
// sessions. It holds only what Overfin needs to run (SECURITY.md rule 58).
//
// Upstream tokens are sealed before they are written, and sessions are found
// by the SHA-256 of their cookie value, so the database alone yields neither
// usable tokens nor usable sessions.
package store

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/overfin/server/internal/ids"
	"github.com/overfin/server/internal/seal"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

//go:embed migrations/*.sql
var migrations embed.FS

// ErrNotFound is returned when a lookup finds nothing.
var ErrNotFound = errors.New("store: not found")

// Store is the database. It is safe for concurrent use.
type Store struct {
	db     *sql.DB // writes and transactions: one connection
	read   *sql.DB // reads outside a transaction: several, side by side
	box    *seal.Box
	now    func() time.Time
	forget Forgetter
	facts  factsCache
	// related is the library's facts for related titles (related.go).
	related relatedCache
	// details are titles' details, decoded (detailsCache).
	details detailsCache
	// gone is the keys of TMDB IDs TMDB removed (gone.go).
	gone goneCache
	// ages is held while titles' ages are worked out (ages.go): the
	// ratings country read, and the ages written with it, by one at a time.
	ages sync.Mutex
	// path is the database's file ("" for one opened without, in tests);
	// backup is the copy made of it before migrating, if one was
	// (backup.go).
	path   string
	backup string
}

// Open opens (or creates) the database at path and applies any pending
// migrations. box seals upstream tokens.
func Open(ctx context.Context, path string, box *seal.Box) (*Store, error) {
	dsn := "file:" + path +
		"?_pragma=foreign_keys(1)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=busy_timeout(5000)" +
		// Temporary data (sorts, unions) stays in memory: the container's
		// file system is read-only, with no temporary directory.
		"&_pragma=temp_store(2)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	// One connection for writes: SQLite allows one writer at a time anyway,
	// and this keeps every transaction simple and correct at Overfin's
	// scale.
	db.SetMaxOpenConns(1)

	s := &Store{db: db, read: db, box: box, now: time.Now, path: path}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	// Reads have their own connections, so a page's requests don't wait
	// in line for one (in WAL mode, readers go alongside the writer, each
	// seeing what was committed when it started). They can't write.
	read, err := sql.Open("sqlite", "file:"+path+
		"?_pragma=busy_timeout(5000)&_pragma=temp_store(2)&_pragma=query_only(1)")
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("store: %w", err)
	}
	read.SetMaxOpenConns(readers)
	read.SetMaxIdleConns(readers)
	s.read = read
	return s, nil
}

// readers is how many reads run at the same time. Measured under load (25
// people browsing, 16 processors), 6 kept requests waiting for one while
// the processors had room: 12 served 40% more home pages, sooner.
const readers = 12

// Close closes the database.
func (s *Store) Close() error {
	err := s.db.Close()
	if s.read != s.db {
		err = errors.Join(err, s.read.Close())
	}
	return err
}

// migrate applies migrations newer than the database's user_version, each in
// its own transaction.
func (s *Store) migrate(ctx context.Context) error {
	var current int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return fmt.Errorf("store: reading schema version: %w", err)
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	// A database a newer Overfin migrated: this one doesn't know its
	// tables, and running on them could lose or break data. Going back to
	// an older Overfin means restoring the database copied before the
	// newer one first ran.
	if current > len(names) {
		return fmt.Errorf("store: the database is at schema %d, newer than this Overfin knows (%d): run the Overfin that migrated it, or restore the database copied before it ran (%s)", current, len(names), backupHint(s.path))
	}
	// A database with migrations to run is copied first: one that fails
	// leaves it newer than the Overfin it came from, which refuses it, and
	// the copy is the way back. A new database has nothing to lose.
	if current > 0 && current < len(names) && s.path != "" {
		copied, err := backupDatabase(ctx, s.db, s.path, current, s.now())
		if err != nil {
			return fmt.Errorf("store: copying the database before migrating it, so nothing was migrated: %w", err)
		}
		s.backup = copied
	}
	for i, name := range names {
		version := i + 1 // 001_… is version 1, and so on
		if version <= current {
			continue
		}
		if !strings.HasPrefix(name, fmt.Sprintf("migrations/%03d_", version)) {
			return fmt.Errorf("store: migration %s is out of sequence", name)
		}
		body, err := migrations.ReadFile(name)
		if err != nil {
			return err
		}
		if err := s.apply(ctx, name, string(body), version); err != nil {
			return err
		}
	}
	return nil
}

// foreignKeysOff marks a migration that rebuilds a table: it runs with
// foreign keys off (dropping the old table would otherwise delete or
// unlink every row pointing at it), and they're checked before it commits.
// It goes on the first line (TestRebuildsOfReferencedTablesTurnForeignKeysOff
// fails a rebuild of a referenced table without it).
const foreignKeysOff = "-- overfin: foreign keys off\n"

// foreignKeysAreOff says whether the migration body carries the
// foreignKeysOff marker on its first line, whatever its byte-order mark,
// blank lines before it, trailing spaces or line endings.
func foreignKeysAreOff(body string) bool {
	body = strings.TrimLeft(strings.TrimPrefix(body, "\ufeff"), " \t\r\n")
	first, _, _ := strings.Cut(body, "\n")
	return strings.TrimSpace(first) == strings.TrimSpace(foreignKeysOff)
}

// apply runs one migration in its own transaction.
func (s *Store) apply(ctx context.Context, name, body string, version int) (err error) {
	fkOff := foreignKeysAreOff(body)
	// The pragma works only outside a transaction: it's set on the very
	// connection the transaction then runs on, and checked inside it.
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if fkOff {
		if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
			return err
		}
		defer func() {
			if _, ferr := conn.ExecContext(context.Background(), "PRAGMA foreign_keys = ON"); ferr != nil && err == nil {
				err = ferr
			}
		}()
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if fkOff {
		var on bool
		if err := tx.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&on); err != nil {
			return err
		}
		if on {
			return fmt.Errorf("store: applying %s: foreign keys are still on", name)
		}
	}
	if _, err := tx.ExecContext(ctx, body); err != nil {
		return fmt.Errorf("store: applying %s: %w", name, err)
	}
	if fn := goMigrations[version]; fn != nil {
		if err := fn(ctx, tx, s); err != nil {
			return fmt.Errorf("store: applying %s: %w", name, err)
		}
	}
	if fkOff {
		rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
		if err != nil {
			return err
		}
		broken := rows.Next()
		// A check that failed on its way checked nothing.
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("store: applying %s: checking references between tables: %w", name, err)
		}
		rows.Close()
		if broken {
			return fmt.Errorf("store: applying %s: it would break references between tables", name)
		}
	}
	// PRAGMA doesn't take parameters; version is an int we computed.
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
		return err
	}
	return tx.Commit()
}

// ---- Accounts and profiles --------------------------------------------------

// Account is one person from the identity provider.
type Account struct {
	ID       string
	Subject  string
	Created  time.Time
	Disabled bool
	// Set by the operator: a label, and when access ends (zero: never).
	Label   string
	Expires time.Time
	// Template is the account template it follows: what it may do.
	Template Template
	// Language is the account's language (a lang.Choices tag); "" until
	// it's chosen.
	Language string
}

// Template is an account template: what accounts on it may do.
type Template struct {
	ID          string
	Name        string
	MaxStreams  int
	MaxProfiles int
	// ReserveStreams: each profile of the account owns one of its streams,
	// the rest are shared. While it's on, an account has no more profiles
	// than streams.
	ReserveStreams bool
	// Categories, when not nil, are the only categories its accounts'
	// profiles see (any of them), by ID; empty, none.
	Categories []string
	// Accounts is how many accounts follow it (filled by Templates only).
	Accounts int
}

// ProfileLimit is how many profiles an account on the template may have:
// its profile limit, and no more than its streams while each profile has
// one reserved.
func (t Template) ProfileLimit() int {
	if t.ReserveStreams && t.MaxStreams < t.MaxProfiles {
		return t.MaxStreams
	}
	return t.MaxProfiles
}

// DefaultTemplate is the template that exists from the start: five
// profiles, one stream, until the operator edits it (a server set up
// before that keeps its own: one profile, unless edited). Every account without another
// template is on it. It can't be deleted.
const DefaultTemplate = "tmpl_default"

// Expired reports whether the account's access has ended.
func (a *Account) Expired(now time.Time) bool {
	return !a.Expires.IsZero() && !now.Before(a.Expires)
}

const accountSelect = `SELECT a.id, a.subject, a.created_at, a.disabled_at, a.label, a.expires_at, a.language,
		t.id, t.name, t.max_streams, t.max_profiles, t.reserve_streams, t.categories
	FROM accounts a JOIN account_templates t ON t.id = COALESCE(a.template_id, 'tmpl_default')`

func scanAccount(sc scanner) (*Account, error) {
	var a Account
	var created int64
	var disabled, expires sql.NullInt64
	var label, language sql.NullString
	var categories *string
	err := sc.Scan(&a.ID, &a.Subject, &created, &disabled, &label, &expires, &language,
		&a.Template.ID, &a.Template.Name, &a.Template.MaxStreams, &a.Template.MaxProfiles, &a.Template.ReserveStreams, &categories)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.Created = time.Unix(created, 0).UTC()
	a.Disabled = disabled.Valid
	a.Label, a.Language = label.String, language.String
	a.Template.Categories = scanList(categories)
	if expires.Valid {
		a.Expires = time.Unix(expires.Int64, 0).UTC()
	}
	return &a, nil
}

// Profile is one profile of an account.
type Profile struct {
	// TextLanguage is its account's language, for titles' texts: set when
	// a request's caller is known, never stored.
	TextLanguage string
	ID           string
	AccountID    string
	Name         string
	Kind         string // "standard" or "kids"
	Owner        bool
	Language     string
	// MaxAge is a kids profile's age: it sees titles for that age at most
	// (films and series alike); nil until chosen, when it sees nothing.
	MaxAge *int
	// Categories, when not nil, are the only categories the profile sees
	// (any of them), by ID; empty, none.
	Categories []string
	// KidsTitles is whether it wants kids titles in its recommendations;
	// nil, not chosen (off).
	KidsTitles *bool
	// Libraries, when not nil, are the only libraries the profile gets
	// (by library ID); BlockedTags are hidden from it.
	Libraries   []string
	BlockedTags []string
	HasPIN      bool
	Created     time.Time
	// AudioLanguage is the audio it prefers: "" the site's language,
	// "original" each title's own, or a language tag ("fr-CA").
	// SubtitleLanguage, the subtitles: a language tag, "" for none.
	AudioLanguage, SubtitleLanguage string
	// Theme is its look: "light" or "dark"; "" follows the device.
	Theme string
}

// NewOwner describes the owner profile created with an account.
type NewOwner struct {
	Name string
}

// CreateAccount creates an account and its owner profile together: an
// account never exists without its owner.
func (s *Store) CreateAccount(ctx context.Context, subject string, owner NewOwner) (*Account, *Profile, error) {
	return s.MakeAccount(ctx, NewAccount{Subject: subject, Owner: owner})
}

// AccountPlan shapes a new account; zero fields leave the defaults.
type AccountPlan struct {
	// Template is the account template's ID; empty for Default.
	Template string
	// Expires is when its access ends; zero for never.
	Expires time.Time
	Label   string
}

// CopiedHistory is a history read from another server, for a new account's
// owner.
type CopiedHistory struct {
	Server, User string
	States       []Personal
}

// NewAccount is all MakeAccount writes.
type NewAccount struct {
	Subject string
	Owner   NewOwner
	Plan    AccountPlan
	// Copy, when not nil, is recorded as copied into the account and
	// merged into its owner profile.
	Copy *CopiedHistory
	// Writing runs once the account's rows are written, before they're
	// committed: an error leaves nothing of it. It mustn't write through
	// this store, whose one writer the transaction holds.
	Writing func(ctx context.Context, acct *Account, owner *Profile) error
}

// MakeAccount makes an account with its owner profile, its plan and a
// history copied for it, in one transaction: a crash or a failure leaves
// either all of it or none.
func (s *Store) MakeAccount(ctx context.Context, n NewAccount) (*Account, *Profile, error) {
	now := s.now().UTC()
	acct := &Account{ID: ids.New(ids.Account), Subject: n.Subject, Created: now}
	prof := &Profile{
		ID: ids.New(ids.Profile), AccountID: acct.ID, Name: n.Owner.Name, Kind: "standard", Owner: true,
	}
	var copied []Personal
	if n.Copy != nil {
		var err error
		if copied, err = s.ownKeys(ctx, n.Copy.States); err != nil {
			return nil, nil, err
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback() // does nothing once committed

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO accounts (id, subject, created_at) VALUES (?, ?, ?)`,
		acct.ID, n.Subject, now.Unix()); err != nil {
		return nil, nil, fmt.Errorf("store: creating account: %w", err)
	}
	if err := insertProfile(ctx, tx, prof, now); err != nil {
		return nil, nil, err
	}
	if err := planAccount(ctx, tx, acct.ID, n.Plan); err != nil {
		return nil, nil, err
	}
	if n.Copy != nil {
		if err := recordCopy(ctx, tx, n.Copy.Server, n.Copy.User, acct.ID); err != nil {
			return nil, nil, err
		}
		if err := mergePersonal(ctx, tx, prof.ID, copied); err != nil {
			return nil, nil, err
		}
	}
	if n.Writing != nil {
		if err := n.Writing(ctx, acct, prof); err != nil {
			return nil, nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return acct, prof, nil
}

// planAccount writes a new account's plan.
func planAccount(ctx context.Context, tx *sql.Tx, accountID string, plan AccountPlan) error {
	if plan.Template != "" && plan.Template != DefaultTemplate {
		res, err := tx.ExecContext(ctx, `UPDATE accounts SET template_id = ?
			WHERE id = ? AND EXISTS (SELECT 1 FROM account_templates WHERE id = ?)`, plan.Template, accountID, plan.Template)
		if err := oneRow(res, err); err != nil {
			return fmt.Errorf("plan: template %q: %w", plan.Template, err)
		}
	}
	if !plan.Expires.IsZero() {
		if _, err := tx.ExecContext(ctx, `UPDATE accounts SET expires_at = ? WHERE id = ?`, plan.Expires.Unix(), accountID); err != nil {
			return err
		}
	}
	if plan.Label != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE accounts SET label = ? WHERE id = ?`, plan.Label, accountID); err != nil {
			return err
		}
	}
	return nil
}

func insertProfile(ctx context.Context, tx *sql.Tx, p *Profile, now time.Time) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO profiles (id, account_id, name, kind, owner, language, max_age, libraries, blocked_tags,
			categories, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.AccountID, p.Name, p.Kind, boolInt(p.Owner), nullable(p.Language), p.MaxAge,
		jsonList(p.Libraries), jsonList(p.BlockedTags), jsonList(p.Categories), now.Unix())
	if err != nil {
		return fmt.Errorf("store: creating profile: %w", err)
	}
	return nil
}

// AccountBySubject finds the account of an identity provider user.
func (s *Store) AccountBySubject(ctx context.Context, subject string) (*Account, error) {
	return scanAccount(s.read.QueryRowContext(ctx, accountSelect+` WHERE a.subject = ?`, subject))
}

// Profile returns one profile, only if it belongs to accountID (SECURITY.md
// rule 36): another account's profile is simply not found.
func (s *Store) Profile(ctx context.Context, accountID, profileID string) (*Profile, error) {
	row := s.read.QueryRowContext(ctx, profileSelect+` WHERE id = ? AND account_id = ?`, profileID, accountID)
	return s.scanProfile(row)
}

// Profiles lists an account's profiles, owner first.
func (s *Store) Profiles(ctx context.Context, accountID string) ([]*Profile, error) {
	rows, err := s.read.QueryContext(ctx, profileSelect+` WHERE account_id = ? ORDER BY owner DESC, name`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Profile
	for rows.Next() {
		p, err := s.scanProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

const profileSelect = `
	SELECT id, account_id, name, kind, owner, language, max_age, libraries, blocked_tags,
		pin_hash IS NOT NULL, created_at,
		subtitle_language, theme, categories, kids_titles, audio_language
	FROM profiles`

// scanner is what *sql.Row and *sql.Rows have in common.
type scanner interface{ Scan(dest ...any) error }

func (s *Store) scanProfile(sc scanner) (*Profile, error) {
	var p Profile
	var owner int
	var language, subtitles, theme, audio sql.NullString
	var maxAge sql.NullInt64
	var kidsTitles *bool
	var libraries, tags, categories *string
	var created int64
	err := sc.Scan(&p.ID, &p.AccountID, &p.Name, &p.Kind, &owner, &language, &maxAge, &libraries, &tags, &p.HasPIN, &created, &subtitles, &theme, &categories, &kidsTitles, &audio)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.Owner = owner == 1
	p.Language, p.SubtitleLanguage, p.Theme = language.String, subtitles.String, theme.String
	p.AudioLanguage = audio.String
	if maxAge.Valid {
		age := int(maxAge.Int64)
		p.MaxAge = &age
	}
	p.Libraries, p.BlockedTags, p.Categories = scanList(libraries), scanList(tags), scanList(categories)
	p.KidsTitles = kidsTitles
	p.Created = time.Unix(created, 0).UTC()
	return &p, nil
}

// ---- Sessions ---------------------------------------------------------------

// Session is one logged-in browser or device.
type Session struct {
	ID              string
	AccountID       string
	ActiveProfileID string
	Device          string
	Created         time.Time
	LastActive      time.Time
	FreshLogin      time.Time
	Expires         time.Time
	// LoginID is the login the session came from; LoginKids and
	// KidsProfileID its kids mode (Login.Kids), read by SessionByToken.
	LoginID       string
	LoginKids     bool
	KidsProfileID string
}

// CreateSession starts a session and returns it with its secret token, the
// cookie value. Only the token's hash is stored; the token itself can't be
// recovered later.
func (s *Store) CreateSession(ctx context.Context, accountID, profileID, device string, lifetime time.Duration) (*Session, string, error) {
	raw := make([]byte, 32)
	rand.Read(raw)
	token := base64.RawURLEncoding.EncodeToString(raw)

	now := s.now().UTC()
	sess := &Session{
		ID: ids.New(ids.Session), AccountID: accountID, ActiveProfileID: profileID, Device: device,
		Created: now, LastActive: now, Expires: now.Add(lifetime),
	}
	// No fresh login yet: a new session only proves the identity provider
	// still knows the user, not that they just logged in. Only step-up
	// sets it.
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sessions (id, token_hash, account_id, active_profile_id, device,
			created_at, last_active_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.ID, hashToken(token), accountID, nullable(profileID), nullable(device),
		now.Unix(), now.Unix(), sess.Expires.Unix())
	if err != nil {
		return nil, "", fmt.Errorf("store: creating session: %w", err)
	}
	return sess, token, nil
}

// SessionByToken finds a live session by its cookie value. Expired sessions
// are not found.
func (s *Store) SessionByToken(ctx context.Context, token string) (*Session, error) {
	row := s.read.QueryRowContext(ctx, `
		SELECT s.id, s.account_id, s.active_profile_id, s.device, s.created_at, s.last_active_at,
			s.fresh_login_at, s.expires_at,
			coalesce(s.login_id, ''), k.login_id IS NOT NULL, coalesce(k.profile_id, '')
		FROM sessions s LEFT JOIN login_kids k ON k.login_id = s.login_id
		WHERE s.token_hash = ? AND s.expires_at > ?`,
		hashToken(token), s.now().Unix())
	var login, kidsProfile string
	var kids int64
	sess, err := scanSession(row, &login, &kids, &kidsProfile)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	sess.LoginID, sess.LoginKids, sess.KidsProfileID = login, kids != 0, kidsProfile
	return sess, nil
}

// DeleteSession ends a session, only if it belongs to accountID, and the
// login it came from, or the device would start a new session at its next
// request; unless another session uses that login (the same browser, which
// lost its session's cookie): that one's listed, and ended by itself.
func (s *Store) DeleteSession(ctx context.Context, accountID, sessionID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM logins WHERE id = (SELECT login_id FROM sessions WHERE id = ?1 AND account_id = ?2)
		AND NOT EXISTS (SELECT 1 FROM sessions o WHERE o.login_id = logins.id AND o.id != ?1)`, sessionID, accountID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE id = ? AND account_id = ?`, sessionID, accountID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// SetSessionLogin says which login a session came from.
func (s *Store) SetSessionLogin(ctx context.Context, sessionID, loginID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET login_id = ? WHERE id = ? AND login_id IS NOT ?`, loginID, sessionID, loginID)
	return err
}

// DeleteExpiredSessions removes sessions past their expiry and returns how
// many there were.
func (s *Store) DeleteExpiredSessions(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, s.now().Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// hashToken is SHA-256. Session tokens are 256 random bits, so a plain hash
// is enough: there is nothing to guess.
func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// nullable stores empty strings as NULL.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ---- More profiles ------------------------------------------------------------

// ErrNameTaken is returned when an account already has a profile with that
// name (names are unique per account, a namespace of its own).
var ErrNameTaken = errors.New("store: profile name already used in this account")

// ErrProfileLimit is returned when an account has as many profiles as allowed.
var ErrProfileLimit = errors.New("store: profile limit reached")

// NewProfile describes an additional profile.
type NewProfile struct {
	Name        string
	Kind        string   // "standard" or "kids"
	MaxAge      *int     // a kids profile's
	Categories  []string // nil: every category's titles
	Libraries   []string // nil: every library
	BlockedTags []string
}

// AddProfile creates a profile in an account, refusing a name already used
// there or more than maxProfiles profiles in all (0 means no limit).
func (s *Store) AddProfile(ctx context.Context, accountID string, np NewProfile, maxProfiles int) (*Profile, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var count, sameName int
	if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(name = ?), 0) FROM profiles WHERE account_id = ?`,
		np.Name, accountID).Scan(&count, &sameName); err != nil {
		return nil, err
	}
	if sameName > 0 {
		return nil, ErrNameTaken
	}
	if maxProfiles > 0 && count >= maxProfiles {
		return nil, ErrProfileLimit
	}
	p := &Profile{
		ID: ids.New(ids.Profile), AccountID: accountID, Name: np.Name, Kind: np.Kind,
		MaxAge: np.MaxAge, Categories: np.Categories,
		Libraries: np.Libraries, BlockedTags: np.BlockedTags,
	}
	if err := insertProfile(ctx, tx, p, s.now().UTC()); err != nil {
		return nil, err
	}
	return p, tx.Commit()
}

// ProfileNameTaken says whether another of the account's profiles than
// profileID has name, as RenameProfile would find it.
func (s *Store) ProfileNameTaken(ctx context.Context, accountID, profileID, name string) (bool, error) {
	return nameTaken(ctx, s.read, accountID, profileID, name)
}

func nameTaken(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, accountID, profileID, name string) (bool, error) {
	var taken int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM profiles WHERE account_id = ? AND name = ? AND id != ?`,
		accountID, name, profileID).Scan(&taken)
	return taken > 0, err
}

// RenameProfile changes a profile's name, within its account.
func (s *Store) RenameProfile(ctx context.Context, accountID, profileID, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if taken, err := nameTaken(ctx, tx, accountID, profileID, name); err != nil {
		return err
	} else if taken {
		return ErrNameTaken
	}
	res, err := tx.ExecContext(ctx, `UPDATE profiles SET name = ? WHERE id = ? AND account_id = ?`, name, profileID, accountID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// SetProfileTheme sets a profile's look: "light", "dark", or "" to follow
// the device.
func (s *Store) SetProfileTheme(ctx context.Context, accountID, profileID, theme string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE profiles SET theme = ? WHERE id = ? AND account_id = ?`,
		nullable(theme), profileID, accountID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetAudioLanguage sets the audio a profile prefers: "", "original" or a
// language tag (see Profile.AudioLanguage).
func (s *Store) SetAudioLanguage(ctx context.Context, accountID, profileID, language string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE profiles SET audio_language = ? WHERE id = ? AND account_id = ?`,
		nullable(language), profileID, accountID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetSubtitleLanguage sets the subtitles a profile prefers: a language
// tag, "" for none.
func (s *Store) SetSubtitleLanguage(ctx context.Context, accountID, profileID, language string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE profiles SET subtitle_language = ? WHERE id = ? AND account_id = ?`,
		nullable(language), profileID, accountID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- More sessions --------------------------------------------------------------

// Sessions lists an account's live sessions, most recently active first.
func (s *Store) Sessions(ctx context.Context, accountID string) ([]*Session, error) {
	rows, err := s.read.QueryContext(ctx, `
		SELECT id, account_id, active_profile_id, device, created_at, last_active_at, fresh_login_at, expires_at
		FROM sessions WHERE account_id = ? AND expires_at > ? ORDER BY last_active_at DESC`,
		accountID, s.now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// SetActiveProfile switches a session to a profile of the same account.
func (s *Store) SetActiveProfile(ctx context.Context, sessionID, accountID, profileID string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET active_profile_id = ?
		WHERE id = ? AND account_id = ?
		  AND EXISTS (SELECT 1 FROM profiles WHERE id = ? AND account_id = ?)`,
		profileID, sessionID, accountID, profileID, accountID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchSession records activity and slides the expiry forward.
func (s *Store) TouchSession(ctx context.Context, sessionID string, lifetime time.Duration) error {
	now := s.now().UTC()
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_active_at = ?, expires_at = ? WHERE id = ?`,
		now.Unix(), now.Add(lifetime).Unix(), sessionID)
	return err
}

// DeleteOtherSessions ends all of an account's sessions except one.
func (s *Store) DeleteOtherSessions(ctx context.Context, accountID, keepID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE account_id = ? AND id != ?`, accountID, keepID)
	return err
}

func scanSession(sc scanner, extra ...any) (*Session, error) {
	var sess Session
	var profile, device sql.NullString
	var created, active, expires int64
	var fresh sql.NullInt64
	dest := append([]any{&sess.ID, &sess.AccountID, &profile, &device, &created, &active, &fresh, &expires}, extra...)
	if err := sc.Scan(dest...); err != nil {
		return nil, err
	}
	sess.ActiveProfileID = profile.String
	sess.Device = device.String
	sess.Created = time.Unix(created, 0).UTC()
	sess.LastActive = time.Unix(active, 0).UTC()
	sess.Expires = time.Unix(expires, 0).UTC()
	if fresh.Valid {
		sess.FreshLogin = time.Unix(fresh.Int64, 0).UTC()
	}
	return &sess, nil
}

// ---- Kids profiles and PINs -------------------------------------------------------

// ErrPINExists is returned when setting a PIN on a profile that has one;
// changing an existing PIN needs a fresh login (rule 31).
var ErrPINExists = errors.New("store: profile already has a PIN")

// ProfileLimits are the limits a change of a profile's sets: only those
// it names (Set...), so two changes at once, of different limits, keep
// both.
type ProfileLimits struct {
	SetKind bool
	Kind    string
	MaxAge  *int

	SetLibraries  bool
	Libraries     []string // nil: every library
	SetTags       bool
	BlockedTags   []string
	SetCategories bool
	Categories    []string // nil: every category
}

// SetProfileLimits changes a profile's limits, within its account, in one
// statement: all of them or none.
func (s *Store) SetProfileLimits(ctx context.Context, accountID, profileID string, l ProfileLimits) error {
	res, err := s.db.ExecContext(ctx, `UPDATE profiles SET
			kind = CASE WHEN ?1 THEN ?2 ELSE kind END,
			max_age = CASE WHEN ?1 THEN ?3 ELSE max_age END,
			libraries = CASE WHEN ?4 THEN ?5 ELSE libraries END,
			blocked_tags = CASE WHEN ?6 THEN ?7 ELSE blocked_tags END,
			categories = CASE WHEN ?8 THEN ?9 ELSE categories END
		WHERE id = ?10 AND account_id = ?11`,
		l.SetKind, l.Kind, l.MaxAge, l.SetLibraries, jsonList(l.Libraries), l.SetTags, jsonList(l.BlockedTags),
		l.SetCategories, jsonList(l.Categories), profileID, accountID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetPIN stores a PIN's keyed hash on a profile that has none yet.
func (s *Store) SetPIN(ctx context.Context, accountID, profileID string, hash []byte) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE profiles SET pin_hash = ?, pin_failures = 0, pin_failed_at = NULL, pin_locked_until = NULL
		WHERE id = ? AND account_id = ? AND pin_hash IS NULL`, hash, profileID, accountID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.Profile(ctx, accountID, profileID); err != nil {
			return ErrNotFound
		}
		return ErrPINExists
	}
	return nil
}

// PINState is what checking a PIN needs.
type PINState struct {
	Hash        []byte
	Failures    int
	FailedAt    time.Time
	LockedUntil time.Time
}

// PIN returns a profile's PIN state, within its account.
func (s *Store) PIN(ctx context.Context, accountID, profileID string) (*PINState, error) {
	var st PINState
	var failedAt, lockedUntil sql.NullInt64
	err := s.read.QueryRowContext(ctx, `
		SELECT pin_hash, pin_failures, pin_failed_at, pin_locked_until FROM profiles
		WHERE id = ? AND account_id = ?`, profileID, accountID,
	).Scan(&st.Hash, &st.Failures, &failedAt, &lockedUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if failedAt.Valid {
		st.FailedAt = time.Unix(failedAt.Int64, 0).UTC()
	}
	if lockedUntil.Valid {
		st.LockedUntil = time.Unix(lockedUntil.Int64, 0).UTC()
	}
	return &st, nil
}

// RecordPIN stores the outcome of a PIN attempt.
func (s *Store) RecordPIN(ctx context.Context, profileID string, failures int, failedAt, lockedUntil time.Time) error {
	toUnix := func(t time.Time) any {
		if t.IsZero() {
			return nil
		}
		return t.Unix()
	}
	_, err := s.db.ExecContext(ctx, `UPDATE profiles SET pin_failures = ?, pin_failed_at = ?, pin_locked_until = ? WHERE id = ?`,
		failures, toUnix(failedAt), toUnix(lockedUntil), profileID)
	return err
}

// ---- Step-up -----------------------------------------------------------------------

// SetFreshLogin records that the person behind a session just confirmed a
// login with the identity provider.
func (s *Store) SetFreshLogin(ctx context.Context, accountID, sessionID string, at time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET fresh_login_at = ? WHERE id = ? AND account_id = ?`,
		at.Unix(), sessionID, accountID)
	return oneRow(res, err)
}

// UnlockPINs lifts every PIN lock and forgets wrong attempts in an account,
// after its owner logged in again (rule 34).
func (s *Store) UnlockPINs(ctx context.Context, accountID string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE profiles SET pin_failures = 0, pin_failed_at = NULL, pin_locked_until = NULL
		WHERE account_id = ?`, accountID)
	return err
}

// ReplacePIN sets a profile's PIN whether or not it has one; nil removes it.
// Callers make sure a fresh login came first.
func (s *Store) ReplacePIN(ctx context.Context, accountID, profileID string, hash []byte) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE profiles SET pin_hash = ?, pin_failures = 0, pin_failed_at = NULL, pin_locked_until = NULL
		WHERE id = ? AND account_id = ?`, hash, profileID, accountID)
	return oneRow(res, err)
}

// DeleteProfile deletes a profile that isn't the owner's. Sessions using it
// fall back to the owner profile.
func (s *Store) DeleteProfile(ctx context.Context, accountID, profileID string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM profiles WHERE id = ? AND account_id = ? AND owner = 0`,
		profileID, accountID)
	if err := oneRow(res, err); err != nil {
		return err
	}
	s.forgotten(ctx, []string{profileID}, "")
	return nil
}

// oneRow turns "no row changed" into ErrNotFound.
func oneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- Logins (identity mode "oidc") --------------------------------------------------

// Login is a visitor logged in through Overfin's own OpenID Connect login.
type Login struct {
	ID           string
	Subject      string
	Groups       []string
	RefreshToken string
	Checked      time.Time
	LastActive   time.Time
	Expires      time.Time
	// Fresh is when the login was last confirmed; zero if never.
	Fresh time.Time
	// Kids is whether the login is in kids mode (SECURITY.md rule 31): its
	// browser switched to a kids profile, and leaves kids profiles only
	// through a fresh login. Its new sessions start on KidsProfileID, or on
	// no profile when that was deleted ("").
	Kids          bool
	KidsProfileID string
	// ByCode: made through a screen code (CreateCodeLogin), no password
	// typed on its device.
	ByCode bool
}

// groupSep separates stored group names; it can't appear in one.
const groupSep = "\n"

// CreateLogin records a login and returns its secret token, the cookie value.
func (s *Store) CreateLogin(ctx context.Context, subject string, groups []string, refreshToken string, lifetime time.Duration) (*Login, string, error) {
	return s.createLogin(ctx, subject, groups, refreshToken, lifetime, false)
}

// CreateCodeLogin is CreateLogin for a device signed in through a screen
// code (Login.ByCode).
func (s *Store) CreateCodeLogin(ctx context.Context, subject string, lifetime time.Duration) (*Login, string, error) {
	return s.createLogin(ctx, subject, nil, "", lifetime, true)
}

func (s *Store) createLogin(ctx context.Context, subject string, groups []string, refreshToken string, lifetime time.Duration,
	byCode bool) (*Login, string, error) {
	raw := make([]byte, 32)
	rand.Read(raw)
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := s.now().UTC()
	l := &Login{ID: ids.New(ids.Login), Subject: subject, Groups: groups, RefreshToken: refreshToken,
		Checked: now, LastActive: now, Expires: now.Add(lifetime), ByCode: byCode}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO logins (id, token_hash, subject, groups, refresh_token, checked_at, created_at, last_active_at, expires_at, by_code)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		l.ID, hashToken(token), subject, strings.Join(groups, groupSep),
		s.box.Seal([]byte(refreshToken), "login refresh token "+l.ID), now.Unix(), now.Unix(), now.Unix(), l.Expires.Unix(), byCode)
	if err != nil {
		return nil, "", fmt.Errorf("store: creating login: %w", err)
	}
	return l, token, nil
}

// LoginByToken finds a live login by its cookie value.
func (s *Store) LoginByToken(ctx context.Context, token string) (*Login, error) {
	return s.scanLogin(s.read.QueryRowContext(ctx, `
		SELECT id, subject, groups, refresh_token, checked_at, last_active_at, expires_at, coalesce(fresh_at, 0),
			EXISTS (SELECT 1 FROM login_kids WHERE login_id = logins.id),
			coalesce((SELECT profile_id FROM login_kids WHERE login_id = logins.id), ''), by_code
		FROM logins WHERE token_hash = ? AND expires_at > ?`, hashToken(token), s.now().Unix()))
}

// LoginByID finds a live login by its ID.
func (s *Store) LoginByID(ctx context.Context, id string) (*Login, error) {
	return s.scanLogin(s.read.QueryRowContext(ctx, `
		SELECT id, subject, groups, refresh_token, checked_at, last_active_at, expires_at, coalesce(fresh_at, 0),
			EXISTS (SELECT 1 FROM login_kids WHERE login_id = logins.id),
			coalesce((SELECT profile_id FROM login_kids WHERE login_id = logins.id), ''), by_code
		FROM logins WHERE id = ? AND expires_at > ?`, id, s.now().Unix()))
}

func (s *Store) scanLogin(row *sql.Row) (*Login, error) {
	var l Login
	var groups string
	var sealed []byte
	var checked, active, expires, fresh, kids int64
	err := row.Scan(&l.ID, &l.Subject, &groups, &sealed, &checked, &active, &expires, &fresh, &kids, &l.KidsProfileID, &l.ByCode)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	refresh, err := s.box.Open(sealed, "login refresh token "+l.ID)
	if err != nil {
		return nil, fmt.Errorf("store: login %s: %w", l.ID, err)
	}
	l.RefreshToken = string(refresh)
	if groups != "" {
		l.Groups = strings.Split(groups, groupSep)
	}
	l.Kids = kids != 0
	l.Checked = time.Unix(checked, 0).UTC()
	l.LastActive = time.Unix(active, 0).UTC()
	l.Expires = time.Unix(expires, 0).UTC()
	if fresh > 0 {
		l.Fresh = time.Unix(fresh, 0).UTC()
	}
	return &l, nil
}

// SetLoginKids puts a login in kids mode on a kids profile (Login.Kids).
func (s *Store) SetLoginKids(ctx context.Context, id, profileID string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO login_kids (login_id, profile_id) VALUES (?, ?)
		ON CONFLICT (login_id) DO UPDATE SET profile_id = excluded.profile_id`, id, profileID)
	return err
}

// ClearLoginKids takes a login out of kids mode, once it left for a
// standard profile through a fresh login.
func (s *Store) ClearLoginKids(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM login_kids WHERE login_id = ?`, id)
	return err
}

// SetLoginFresh records that a login was just confirmed.
func (s *Store) SetLoginFresh(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE logins SET fresh_at = ? WHERE id = ?`, s.now().Unix(), id)
	return oneRow(res, err)
}

// LoginChecked records a successful re-check: new groups and refresh token,
// and the login's lifetime slides.
func (s *Store) LoginChecked(ctx context.Context, id string, groups []string, refreshToken string, lifetime time.Duration) error {
	now := s.now()
	res, err := s.db.ExecContext(ctx, `
		UPDATE logins SET groups = ?, refresh_token = ?, checked_at = ?, last_active_at = ?, expires_at = ?
		WHERE id = ?`, strings.Join(groups, groupSep), s.box.Seal([]byte(refreshToken), "login refresh token "+id),
		now.Unix(), now.Unix(), now.Add(lifetime).Unix(), id)
	return oneRow(res, err)
}

// SetLoginRefreshToken keeps a login's new refresh token (the provider
// rotated it) without counting it checked.
func (s *Store) SetLoginRefreshToken(ctx context.Context, id, refreshToken string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE logins SET refresh_token = ? WHERE id = ?`,
		s.box.Seal([]byte(refreshToken), "login refresh token "+id), id)
	return oneRow(res, err)
}

// LoginCheckedUnconfirmed records a re-check that couldn't confirm the
// login's groups: they stay as they are, and the login ends within atMost
// at the latest, however often it's checked.
func (s *Store) LoginCheckedUnconfirmed(ctx context.Context, id, refreshToken string, atMost time.Duration) error {
	now := s.now()
	res, err := s.db.ExecContext(ctx, `
		UPDATE logins SET refresh_token = ?, checked_at = ?, last_active_at = ?, expires_at = min(expires_at, ?)
		WHERE id = ?`, s.box.Seal([]byte(refreshToken), "login refresh token "+id),
		now.Unix(), now.Unix(), now.Add(atMost).Unix(), id)
	return oneRow(res, err)
}

// DeleteLogin ends a login.
func (s *Store) DeleteLogin(ctx context.Context, id string) error {
	// Its sessions too, as DeleteOtherLogins: kept, the next login in that
	// browser would take one up again (its profile, past its PIN; as fresh).
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE login_id = ?; DELETE FROM logins WHERE id = ?`, id, id)
	return err
}

// DeleteOtherLogins ends someone's logins but one: after a new password,
// other browsers sign in again, and a code they confirmed that no screen
// collected yet goes too (it would be a login to come), as does a link
// confirming their address (it signs in).
func (s *Store) DeleteOtherLogins(ctx context.Context, subject, keepID string) error {
	// Their sessions too: kept, the next login in that browser would take
	// one up again, on the profile it was on (past its PIN) and as fresh
	// as it was.
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE account_id IN (SELECT id FROM accounts WHERE subject = ?)
			AND login_id IS NOT ?;
		DELETE FROM logins WHERE subject = ? AND id != ?;
		DELETE FROM device_codes WHERE subject = ?;
		DELETE FROM email_links WHERE subject = ? AND purpose = 'verify'`, subject, keepID, subject, keepID, subject, subject)
	return err
}

// DeleteLogins ends every login of a person and their sessions, and those
// to come by a code they confirmed or a link confirming their address.
func (s *Store) DeleteLogins(ctx context.Context, subject string) error {
	// Their sessions too, as DeleteOtherLogins'.
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE account_id IN (SELECT id FROM accounts WHERE subject = ?);
		DELETE FROM logins WHERE subject = ?;
		DELETE FROM device_codes WHERE subject = ?;
		DELETE FROM email_links WHERE subject = ? AND purpose = 'verify'`, subject, subject, subject, subject)
	return err
}

// DeleteExpiredLogins removes logins past their expiry.
func (s *Store) DeleteExpiredLogins(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM logins WHERE expires_at <= ?`, s.now().Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---- Key check and recovery ---------------------------------------------------------

// ErrWrongKey means the secret key isn't the one the database was made with:
// nothing sealed with the old one can be read.
var ErrWrongKey = errors.New("store: OVERFIN_SECRET_KEY is not the key this database was created with")

// CheckKey compares the key's check value with the one stored. A database
// without one (older, or new) records it.
func (s *Store) CheckKey(ctx context.Context, check []byte) error {
	var stored []byte
	err := s.read.QueryRowContext(ctx, `SELECT value FROM meta WHERE name = 'key-check'`).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return s.SetKeyCheck(ctx, check)
	}
	if err != nil {
		return err
	}
	if !hmac.Equal(stored, check) {
		return ErrWrongKey
	}
	return nil
}

// KeyMatches tells whether check is the key check recorded in the database
// at path, opened read-only so nothing changes; true when none is recorded
// yet.
func KeyMatches(ctx context.Context, path string, check []byte) (bool, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return false, fmt.Errorf("store: %w", err)
	}
	defer db.Close()
	var stored []byte
	err = db.QueryRowContext(ctx, `SELECT value FROM meta WHERE name = 'key-check'`).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: reading the key check: %w", err)
	}
	return hmac.Equal(stored, check), nil
}

// SetKeyCheck records the key's check value, replacing any other.
func (s *Store) SetKeyCheck(ctx context.Context, check []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta (name, value) VALUES ('key-check', ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, check)
	return err
}

// ForgetSealed removes what can't be used after a key change: PINs (keyed
// with the old key), logins (their refresh tokens were sealed with it) and
// their sessions,
// and federation as it was: this server's keys were sealed with it, and
// the engine makes new ones at its next start, so peers paired with the
// old ones go (their titles with them), and so do pairing codes, groups
// and downloads, sealed with it or made with those peers.
func (s *Store) ForgetSealed(ctx context.Context) (pins, logins, peers int64, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, 0, err
	}
	defer tx.Rollback()
	count := func(query string) (int64, error) {
		res, err := tx.ExecContext(ctx, query)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}
	if pins, err = count(`UPDATE profiles SET pin_hash = NULL, pin_failures = 0,
		pin_failed_at = NULL, pin_locked_until = NULL WHERE pin_hash IS NOT NULL`); err != nil {
		return 0, 0, 0, err
	}
	// Their sessions with them, as DeleteLogins': kept, they'd stay listed
	// with no login behind them until they expire.
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions`); err != nil {
		return 0, 0, 0, err
	}
	if logins, err = count(`DELETE FROM logins`); err != nil {
		return 0, 0, 0, err
	}
	if peers, err = count(`DELETE FROM peers`); err != nil {
		return 0, 0, 0, err
	}
	for _, q := range []string{`DELETE FROM msfp_server`, `DELETE FROM pairing_codes`,
		`DELETE FROM msfp_groups`, `DELETE FROM msfp_downloads`} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return 0, 0, 0, err
		}
	}
	return pins, logins, peers, tx.Commit()
}

// ---- Account deletion -----------------------------------------------------------------

// DeleteAccount deletes an account and everything the database holds about
// it: profiles, sessions, PINs (by cascade), and the logins of its identity.
func (s *Store) DeleteAccount(ctx context.Context, accountID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var subject string
	if err := tx.QueryRowContext(ctx, `SELECT subject FROM accounts WHERE id = ?`, accountID).Scan(&subject); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var profileIDs []string
	rows, err := tx.QueryContext(ctx, `SELECT id FROM profiles WHERE account_id = ?`, accountID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		profileIDs = append(profileIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// With managed sign-in, the person's email and password go too; never
	// the last admin's (ErrLastAdmin: the server would start on its setup
	// again), checked in the same statement, as DeleteUser does.
	res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE subject = ?
		AND (admin = 0 OR (SELECT count(*) FROM users WHERE admin = 1) > 1)`, subject)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		var last bool
		if err := tx.QueryRowContext(ctx, `SELECT count(*) > 0 FROM users WHERE subject = ? AND admin = 1`, subject).Scan(&last); err != nil {
			return err
		}
		if last {
			return ErrLastAdmin
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM logins WHERE subject = ?`, subject); err != nil {
		return err
	}
	// Its history copies outlive it (rule 87).
	if err := keepCopies(ctx, tx, accountID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM accounts WHERE id = ?`, accountID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Modules' own databases forget them too.
	s.forgotten(ctx, profileIDs, accountID)
	return nil
}

// ---- Feature settings ----------------------------------------------------------

// Features returns the stored feature settings (JSON), and false when none
// are stored yet.
func (s *Store) Features(ctx context.Context) ([]byte, bool, error) {
	var v []byte
	err := s.read.QueryRowContext(ctx, `SELECT value FROM meta WHERE name = 'features'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return v, err == nil, err
}

// SetFeatures stores the feature settings (JSON).
func (s *Store) SetFeatures(ctx context.Context, v []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta (name, value) VALUES ('features', ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, v)
	return err
}

// ---- Transcoding and previews --------------------------------------------------

// Transcoding is the GPU family chosen for converting video, and its
// device; "" until one is chosen.
func (s *Store) Transcoding(ctx context.Context) (family, device string, err error) {
	var v []byte
	err = s.read.QueryRowContext(ctx, `SELECT value FROM meta WHERE name = 'transcoding'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	family, device, _ = strings.Cut(string(v), " ")
	return family, device, nil
}

// SetTranscoding saves the GPU family chosen, and its device.
func (s *Store) SetTranscoding(ctx context.Context, family, device string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta (name, value) VALUES ('transcoding', ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, []byte(family+" "+device))
	return err
}

// Previews is whether Overfin makes seek-bar previews: off
// unless the operator turned them on.
func (s *Store) Previews(ctx context.Context) (bool, error) {
	var v []byte
	err := s.read.QueryRowContext(ctx, `SELECT value FROM meta WHERE name = 'previews'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return string(v) == "on", err
}

// SetPreviews saves whether Overfin makes seek-bar previews.
func (s *Store) SetPreviews(ctx context.Context, on bool) error {
	v := "off"
	if on {
		v = "on"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta (name, value) VALUES ('previews', ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, []byte(v))
	return err
}

// ---- Control panel: accounts --------------------------------------------------------

// AccountByID finds an account by its ID.
func (s *Store) AccountByID(ctx context.Context, id string) (*Account, error) {
	return scanAccount(s.read.QueryRowContext(ctx, accountSelect+` WHERE a.id = ?`, id))
}

// AccountsSince lists the accounts made at or after a time, oldest first.
func (s *Store) AccountsSince(ctx context.Context, since time.Time) ([]*Account, error) {
	rows, err := s.read.QueryContext(ctx, accountSelect+` WHERE a.created_at >= ? ORDER BY a.created_at, a.id`, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Accounts lists every account, newest first.
func (s *Store) Accounts(ctx context.Context) ([]*Account, error) {
	rows, err := s.read.QueryContext(ctx, accountSelect+` ORDER BY a.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SetAccountLabel sets an account's label; empty removes it.
func (s *Store) SetAccountLabel(ctx context.Context, id, label string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE accounts SET label = ? WHERE id = ?`, nullable(label), id)
	return oneRow(res, err)
}

// SetAccountDisabled disables an account, or enables it again.
func (s *Store) SetAccountDisabled(ctx context.Context, id string, disabled bool) error {
	var at any
	if disabled {
		at = s.now().Unix()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE accounts SET disabled_at = ? WHERE id = ?`, at, id)
	return oneRow(res, err)
}

// SetAccountExpiry sets when an account's access ends; zero: never.
func (s *Store) SetAccountExpiry(ctx context.Context, id string, at time.Time) error {
	var v any
	if !at.IsZero() {
		v = at.Unix()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE accounts SET expires_at = ? WHERE id = ?`, v, id)
	return oneRow(res, err)
}

// PINLocks lists the profiles of an account whose PIN is locked now.
func (s *Store) PINLocks(ctx context.Context, accountID string) (map[string]bool, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id FROM profiles WHERE account_id = ? AND pin_locked_until > ?`,
		accountID, s.now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// UnlockPIN lifts one profile's PIN lock and forgets its wrong attempts.
func (s *Store) UnlockPIN(ctx context.Context, profileID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE profiles SET pin_failures = 0, pin_failed_at = NULL, pin_locked_until = NULL
		WHERE id = ?`, profileID)
	return oneRow(res, err)
}

// ---- Modules -------------------------------------------------------------------------

// ---- Account templates ----------------------------------------------------------

// ErrTemplateInUse: a template accounts still follow can't be deleted.
var ErrTemplateInUse = errors.New("store: template in use")

// ErrTemplateNameTaken: another template has that name.
var ErrTemplateNameTaken = errors.New("store: template name already used")

func (s *Store) templateNameTaken(ctx context.Context, name, exceptID string) (bool, error) {
	var n int
	err := s.read.QueryRowContext(ctx, `SELECT count(*) FROM account_templates WHERE name = ? AND id != ?`, name, exceptID).Scan(&n)
	return n > 0, err
}

// Templates lists the account templates, Default first, with how many
// accounts follow each.
func (s *Store) Templates(ctx context.Context) ([]*Template, error) {
	rows, err := s.read.QueryContext(ctx, `
		SELECT t.id, t.name, t.max_streams, t.max_profiles, t.reserve_streams, t.categories,
			(SELECT count(*) FROM accounts a WHERE COALESCE(a.template_id, 'tmpl_default') = t.id)
		FROM account_templates t ORDER BY t.id != 'tmpl_default', t.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Template
	for rows.Next() {
		var t Template
		var categories *string
		if err := rows.Scan(&t.ID, &t.Name, &t.MaxStreams, &t.MaxProfiles, &t.ReserveStreams, &categories, &t.Accounts); err != nil {
			return nil, err
		}
		t.Categories = scanList(categories)
		out = append(out, &t)
	}
	return out, rows.Err()
}

// existingCategories is the SQL of a template's categories (a jsonList,
// the parameter ?n) with those deleted left out, in the write itself: a
// category deleted as the template is saved doesn't stay in it.
func existingCategories(n int) string {
	p := fmt.Sprintf("?%d", n)
	return `CASE WHEN ` + p + ` IS NULL THEN NULL ELSE (SELECT json_group_array(j.value) FROM json_each(` + p + `) j
		WHERE j.value IN (SELECT id FROM categories)) END`
}

// CreateTemplate adds an account template, its profiles limited to some
// categories (nil: no limit; those deleted left out), in one write: never
// half made, and its name checked as it's written.
func (s *Store) CreateTemplate(ctx context.Context, name string, maxStreams, maxProfiles int, reserveStreams bool, categories []string) (*Template, error) {
	t := &Template{ID: ids.New(ids.Template), Name: name, MaxStreams: maxStreams, MaxProfiles: maxProfiles,
		ReserveStreams: reserveStreams, Categories: categories}
	res, err := s.db.ExecContext(ctx, `INSERT INTO account_templates (id, name, max_streams, max_profiles, reserve_streams, categories, created_at)
		SELECT ?1, ?2, ?3, ?4, ?5, `+existingCategories(6)+`, ?7 WHERE NOT EXISTS (SELECT 1 FROM account_templates WHERE name = ?2)`,
		t.ID, name, maxStreams, maxProfiles, reserveStreams, jsonList(categories), s.now().Unix())
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrTemplateNameTaken
	}
	return t, nil
}

// UpdateTemplate changes a template, its categories with the rest, in one
// write; every account on it follows at once.
func (s *Store) UpdateTemplate(ctx context.Context, id, name string, maxStreams, maxProfiles int, reserveStreams bool, categories []string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE account_templates
		SET name = ?1, max_streams = ?2, max_profiles = ?3, reserve_streams = ?4, categories = `+existingCategories(5)+`
		WHERE id = ?6 AND NOT EXISTS (SELECT 1 FROM account_templates WHERE name = ?1 AND id != ?6)`,
		name, maxStreams, maxProfiles, reserveStreams, jsonList(categories), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	if taken, err := s.templateNameTaken(ctx, name, id); err != nil {
		return err
	} else if taken {
		return ErrTemplateNameTaken
	}
	return ErrNotFound
}

// DeleteTemplate deletes a template no account follows. Default can't be
// deleted.
func (s *Store) DeleteTemplate(ctx context.Context, id string) error {
	if id == DefaultTemplate {
		return ErrTemplateInUse
	}
	// In one write: an account moved onto it meanwhile keeps it, "in use".
	res, err := s.db.ExecContext(ctx, `DELETE FROM account_templates
		WHERE id = ?1 AND NOT EXISTS (SELECT 1 FROM accounts WHERE template_id = ?1)`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var inUse bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM account_templates WHERE id = ?)`, id).Scan(&inUse); err != nil {
		return err
	}
	if inUse {
		return ErrTemplateInUse
	}
	return ErrNotFound
}

// SetAccountTemplate puts an account on a template.
func (s *Store) SetAccountTemplate(ctx context.Context, accountID, templateID string) error {
	var v any = templateID
	if templateID == DefaultTemplate {
		v = nil
	}
	res, err := s.db.ExecContext(ctx, `UPDATE accounts SET template_id = ?
		WHERE id = ? AND EXISTS (SELECT 1 FROM account_templates WHERE id = ?)`, v, accountID, templateID)
	return oneRow(res, err)
}
