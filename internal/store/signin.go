package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/overfin/server/internal/ids"
)

// ---- Users (identity mode "managed") ---------------------------------------------

// User is someone who signs in with Overfin itself.
type User struct {
	Subject string
	Email   string
	// PasswordHash is empty when they set no password.
	PasswordHash string
	Admin        bool
	Disabled     bool
	Created      time.Time
	// Confirmed is false until someone who registered themselves opens the
	// link that confirms their email; MustChange, that they choose a new
	// password at their next sign-in.
	Confirmed  bool
	MustChange bool
	// Registered is true for someone who registered themselves with an
	// invitation, false for someone an admin added.
	Registered bool
	// SetupPending: an admin made the account and nobody chose its
	// password yet (it has a random one nobody knows). Unverified: they
	// sign in, but their address isn't proven yet.
	SetupPending bool
	Unverified   bool
}

// ErrEmailTaken: another person has that email.
var ErrEmailTaken = errors.New("store: email already used")

const userColumns = `subject, email, coalesce(password_hash, ''), admin, disabled_at IS NOT NULL, created_at,
	confirmed, must_change, registered, setup_pending, unverified`

func scanUser(sc interface{ Scan(...any) error }) (*User, error) {
	var p User
	var created int64
	err := sc.Scan(&p.Subject, &p.Email, &p.PasswordHash, &p.Admin, &p.Disabled, &created, &p.Confirmed, &p.MustChange, &p.Registered,
		&p.SetupPending, &p.Unverified)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.Created = time.Unix(created, 0).UTC()
	return &p, nil
}

// CreateUser adds someone by email.
func (s *Store) CreateUser(ctx context.Context, email string, admin bool) (*User, error) {
	p := &User{Subject: ids.New(ids.User), Email: email, Admin: admin, Created: s.now().UTC()}
	_, err := s.db.ExecContext(ctx, `INSERT INTO users (subject, email, email_key, admin, created_at) VALUES (?, ?, fold(?), ?, ?)`,
		p.Subject, p.Email, p.Email, boolInt(admin), p.Created.Unix())
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return nil, ErrEmailTaken
	}
	if err != nil {
		return nil, fmt.Errorf("store: creating user: %w", err)
	}
	return p, nil
}

// ImportUser adds someone with the subject they already have, as an
// identity provider's user ID: their account stays theirs when the server
// moves to managed sign-in.
func (s *Store) ImportUser(ctx context.Context, subject, email string, admin bool) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO users (subject, email, admin, created_at) VALUES (?, ?, ?, ?)`,
		subject, email, boolInt(admin), s.now().Unix())
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrEmailTaken
	}
	return err
}

// SubjectsInGroup lists the subjects whose live logins carry a group: who
// the identity provider said was in it, at their last login.
func (s *Store) SubjectsInGroup(ctx context.Context, group string) (map[string]bool, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT subject, groups FROM logins WHERE expires_at > ?`, s.now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var subject, groups string
		if err := rows.Scan(&subject, &groups); err != nil {
			return nil, err
		}
		if slices.Contains(strings.Split(groups, groupSep), group) {
			out[subject] = true
		}
	}
	return out, rows.Err()
}

// UserByEmail finds someone by email, whatever its case.
func (s *Store) UserByEmail(ctx context.Context, email string) (*User, error) {
	// By the folded address; one of two people whose addresses differ only
	// by a letter's case (made before migration 176) by theirs as typed.
	return scanUser(s.read.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE email_key = fold(?) OR email = ?
		ORDER BY email = ? DESC LIMIT 1`, email, email, email))
}

// EmailTwins counts the people whose address differs from another's only
// by the case of a letter outside A to Z, made before addresses were
// compared so (migration 176): each signs in with theirs as typed.
func (s *Store) EmailTwins(ctx context.Context) (int, error) {
	var n int
	err := s.read.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE email_key IS NULL`).Scan(&n)
	return n, err
}

// UserBySubject finds someone by their subject.
func (s *Store) UserBySubject(ctx context.Context, subject string) (*User, error) {
	return scanUser(s.read.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE subject = ?`, subject))
}

// Users lists everyone, by email.
func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT `+userColumns+` FROM users ORDER BY email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		p, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// HasAdmin reports whether anyone is an admin.
func (s *Store) HasAdmin(ctx context.Context) (bool, error) {
	var n int
	err := s.read.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE admin = 1`).Scan(&n)
	return n > 0, err
}

// SetPassword sets someone's password hash; empty removes their password.
func (s *Store) SetPassword(ctx context.Context, subject, hash string) error {
	var v any
	if hash != "" {
		v = hash
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := oneRow(tx.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE subject = ?`, v, subject)); err != nil {
		return err
	}
	// A link to choose a new password, asked before or handed over by an
	// admin (a setup link), no longer works: whoever finds it later can't
	// choose another (rule 109). Nor one confirming the address, which
	// signs in too (a login to come).
	if _, err := tx.ExecContext(ctx, `DELETE FROM email_links WHERE subject = ? AND purpose IN ('reset', 'setup', 'setup-sent', 'verify')`, subject); err != nil {
		return err
	}
	return tx.Commit()
}

// SetEmail changes someone's email.
func (s *Store) SetEmail(ctx context.Context, subject, email string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET email = ?, email_key = fold(?) WHERE subject = ?`, email, email, subject)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrEmailTaken
	}
	return oneRow(res, err)
}

// ErrLastAdmin: the change would leave no admin, so nobody could come in
// (the server would start on its setup again).
var ErrLastAdmin = errors.New("store: the last admin")

// SetUserAdmin makes someone an admin, or not; never the last admin not
// (ErrLastAdmin).
func (s *Store) SetUserAdmin(ctx context.Context, subject string, admin bool) error {
	// The check in the same statement: two admins unmarking each other at
	// once can't both pass.
	res, err := s.db.ExecContext(ctx, `UPDATE users SET admin = ? WHERE subject = ?
		AND (? OR admin = 0 OR (SELECT count(*) FROM users WHERE admin = 1) > 1)`, boolInt(admin), subject, admin)
	if err := oneRow(res, err); !errors.Is(err, ErrNotFound) {
		return err
	}
	if u, err := s.UserBySubject(ctx, subject); err != nil {
		return err
	} else if u.Admin && !admin {
		return ErrLastAdmin
	}
	return ErrNotFound
}

// SetUserDisabled disables someone, ending their logins at once, or
// enables them again.
func (s *Store) SetUserDisabled(ctx context.Context, subject string, disabled bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var at any
	if disabled {
		at = s.now().Unix()
	}
	res, err := tx.ExecContext(ctx, `UPDATE users SET disabled_at = ? WHERE subject = ?`, at, subject)
	if err := oneRow(res, err); err != nil {
		return err
	}
	if disabled {
		// Their sessions too, as DeleteLogins': kept, they'd stay listed,
		// and a login after they're enabled again would take one up.
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE account_id IN (SELECT id FROM accounts WHERE subject = ?1);
			DELETE FROM logins WHERE subject = ?1`, subject); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ErrHasAccount: someone has an account, so they're removed with it.
var ErrHasAccount = errors.New("store: they have an account")

// DeleteUser removes someone who has no account and ends their logins;
// ErrHasAccount when they have one.
func (s *Store) DeleteUser(ctx context.Context, subject string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// In the same statement as the check: an account made meanwhile (they
	// were setting it up) keeps its person.
	res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE subject = ?
		AND NOT EXISTS (SELECT 1 FROM accounts WHERE accounts.subject = users.subject)
		AND (admin = 0 OR (SELECT count(*) FROM users WHERE admin = 1) > 1)`, subject)
	if err := oneRow(res, err); errors.Is(err, ErrNotFound) {
		var admin bool
		if err := tx.QueryRowContext(ctx, `SELECT admin = 1 AND (SELECT count(*) FROM users WHERE admin = 1) = 1 FROM users WHERE subject = ?`,
			subject).Scan(&admin); err == nil && admin {
			return ErrLastAdmin
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM accounts WHERE subject = ?`, subject).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrHasAccount
		}
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM logins WHERE subject = ?`, subject); err != nil {
		return err
	}
	return tx.Commit()
}

// ---- Registration and links by email --------------------------------------------------

// inviteContext binds a sealed invitation code to its person.
func inviteContext(subject string) string { return "invite " + subject }

// RegisterUser adds someone who registered themselves, with an
// invitation: their password's hash, their invitation (sealed: the hold on
// a use of it), and not confirmed until they open the link sent to their
// email.
func (s *Store) RegisterUser(ctx context.Context, email, passwordHash, inviteCode string) (*User, error) {
	p := &User{Subject: ids.New(ids.User), Email: email, PasswordHash: passwordHash, Created: s.now().UTC(), Registered: true}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO users (subject, email, password_hash, created_at, confirmed, invite_code, registered)
		VALUES (?, ?, ?, ?, 0, ?, 1)`,
		p.Subject, p.Email, passwordHash, p.Created.Unix(), s.box.Seal([]byte(inviteCode), inviteContext(p.Subject)))
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return nil, ErrEmailTaken
	}
	if err != nil {
		return nil, fmt.Errorf("store: registering user: %w", err)
	}
	return p, nil
}

// ConfirmUser marks a person's email confirmed (proven, too).
func (s *Store) ConfirmUser(ctx context.Context, subject string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET confirmed = 1, unverified = 0 WHERE subject = ?`, subject)
	return oneRow(res, err)
}

// SetupDone records how someone an admin made chose their password: no
// longer waiting for setup; confirmed, unless held until their address is
// (hold); unverified, when they may sign in before it's proven.
func (s *Store) SetupDone(ctx context.Context, subject string, hold, unverified bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET setup_pending = 0, must_change = 0, confirmed = ?, unverified = ?
		WHERE subject = ?`, boolInt(!hold), boolInt(unverified && !hold), subject)
	return oneRow(res, err)
}

// SetSetupPending marks someone an admin made as waiting for setup.
func (s *Store) SetSetupPending(ctx context.Context, subject string, pending bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET setup_pending = ? WHERE subject = ?`, boolInt(pending), subject)
	return oneRow(res, err)
}

// UserInvitation is the invitation a person registered with: their hold
// on a use of it (or, registered before holds, its code); "" for someone
// an admin added.
func (s *Store) UserInvitation(ctx context.Context, subject string) (string, error) {
	var sealed []byte
	err := s.read.QueryRowContext(ctx, `SELECT invite_code FROM users WHERE subject = ?`, subject).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil || sealed == nil {
		return "", err
	}
	code, err := s.box.Open(sealed, inviteContext(subject))
	if err != nil {
		return "", fmt.Errorf("store: an invitation: %w", err)
	}
	return string(code), nil
}

// SetMustChange says whether a person must choose a new password at their
// next sign-in.
func (s *Store) SetMustChange(ctx context.Context, subject string, must bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET must_change = ? WHERE subject = ?`, boolInt(must), subject)
	return err
}

// DeleteUnconfirmed removes the people who registered before a time and
// never confirmed their email. Someone an admin made stays, even held
// until their address is confirmed: the admin removes them.
func (s *Store) DeleteUnconfirmed(ctx context.Context, before time.Time) (int, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM users WHERE confirmed = 0 AND registered = 1 AND created_at < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// EmailLink is a link sent by email: to confirm the address ("verify"),
// or to choose a new password ("reset"); or a setup link, to choose the
// first password of an account an admin made: copied by the admin
// ("setup") or emailed by Overfin ("setup-sent"). Only a keyed hash is
// kept.
type EmailLink struct {
	Subject  string
	LinkHash []byte
	Purpose  string
	Expires  time.Time
}

// AddEmailLink records a link sent; earlier links of the same purpose to
// that person stop working.
func (s *Store) AddEmailLink(ctx context.Context, l EmailLink) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM email_links WHERE subject = ? AND purpose = ?`, l.Subject, l.Purpose); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO email_links (id, subject, link_hash, purpose, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		ids.New(ids.Code), l.Subject, l.LinkHash, l.Purpose, l.Expires.Unix(), s.now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// TakeEmailLink uses up a link of a purpose, returning whose it is.
func (s *Store) TakeEmailLink(ctx context.Context, purpose string, linkHash []byte) (subject string, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	// Taken by deleting it: of two uses at once, one finds it.
	err = tx.QueryRowContext(ctx, `DELETE FROM email_links WHERE link_hash = ? AND purpose = ? AND expires_at > ?
		RETURNING subject`, linkHash, purpose, s.now().Unix()).Scan(&subject)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM email_links WHERE subject = ? AND purpose = ?`, subject, purpose); err != nil {
		return "", err
	}
	return subject, tx.Commit()
}

// SetupPurposes are a setup link's purposes: one person has one setup
// link at most, whichever way it went.
var SetupPurposes = []string{"setup", "setup-sent"}

// AddSetupLink records a setup link; the person's earlier one, either
// way, stops working.
func (s *Store) AddSetupLink(ctx context.Context, l EmailLink) error {
	if !slices.Contains(SetupPurposes, l.Purpose) {
		return fmt.Errorf("store: %q isn't a setup link", l.Purpose)
	}
	if err := s.CancelSetupLink(ctx, l.Subject); err != nil {
		return err
	}
	return s.AddEmailLink(ctx, l)
}

// CancelSetupLink stops a person's setup link working, if they have one.
func (s *Store) CancelSetupLink(ctx context.Context, subject string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM email_links WHERE subject = ? AND purpose IN ('setup', 'setup-sent')`, subject)
	return err
}

// SetupLinkExpires says when a person's setup link stops working; zero
// when they have none.
func (s *Store) SetupLinkExpires(ctx context.Context, subject string) (time.Time, error) {
	var at sql.NullInt64
	err := s.read.QueryRowContext(ctx, `SELECT max(expires_at) FROM email_links WHERE subject = ? AND purpose IN ('setup', 'setup-sent')
		AND expires_at > ?`, subject, s.now().Unix()).Scan(&at)
	if err != nil || !at.Valid {
		return time.Time{}, err
	}
	return time.Unix(at.Int64, 0).UTC(), nil
}

// PeekEmailLink says whose a link of a purpose is, without using it up.
func (s *Store) PeekEmailLink(ctx context.Context, purpose string, linkHash []byte) (subject string, err error) {
	err = s.read.QueryRowContext(ctx, `SELECT subject FROM email_links WHERE link_hash = ? AND purpose = ? AND expires_at > ?`,
		linkHash, purpose, s.now().Unix()).Scan(&subject)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return subject, err
}

// DeleteOldEmailLinks removes the links past their expiry.
func (s *Store) DeleteOldEmailLinks(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM email_links WHERE expires_at <= ?`, s.now().Unix())
	return err
}
