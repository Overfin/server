// Package invites is the invites module: links that let people set up an
// account (https://site/invite/<code>), made in the control panel from
// invite templates, for a number of people or any number, until a date or
// with no end.
//
// The core serves the link's page and asks this module whether its code
// works (Invitation); the page leaves the code in a cookie. When the
// person's account is set up, the invitation shapes it (its account
// template, when its access ends, a label) and counts as used. With
// Overfin's own sign-in, a registration takes its use at once (Hold), and
// its account gets that use later. With "accounts only by invitation" on,
// nobody gets an account without one, except people bringing their
// previous account over, whose old account is proof enough, the site's
// admins, and people an admin added to Overfin's own sign-in.
package invites

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/overfin/server/internal/cookie"
	"github.com/overfin/server/internal/feature"
)

//go:embed migrations/*.sql
var files embed.FS

// cookieName carries an opened invitation's code to the account's creation.
const cookieName = feature.InviteCookie

// codePattern is a code's form: 16 random bytes, base64url; holdPattern,
// a hold's: 32 random bytes.
var (
	codePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
	holdPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
)

// usesOf counts an invitation's uses: those of accounts, and the holds of
// registrations that haven't lapsed.
const usesOf = `(SELECT count(*) FROM invites_uses
	WHERE invite_id = invites.id AND (held_until IS NULL OR held_until > unixepoch()))`

// uses takes one use of an invitation at a time, so two never take its
// last one.
var uses sync.Mutex

// Module is the invites module.
type Feature struct{}

func (Feature) Info() feature.Info {
	migrations, _ := fs.Sub(files, "migrations")
	return feature.Info{
		Name:        "invites",
		Description: "Invitation links that let people set up an account, made from invite templates",
		Settings: []feature.Setting{{
			Key:   "required",
			Label: "Accounts only by invitation",
			Hint:  "Without one, nobody can set up an account; bringing a previous account still works",
		}},
		Migrations: migrations,
	}
}

func (Feature) Setup(h feature.Host) error {
	a := admin{h: h, db: h.DB()}
	for pattern, fn := range map[string]http.HandlerFunc{
		"GET /account-templates": a.accountTemplates,
		"GET /templates":         a.templates,
		"POST /templates":        a.saveTemplate,
		"PUT /templates/{id}":    a.saveTemplate,
		"DELETE /templates/{id}": a.deleteTemplate,
		"GET /invites":           a.invites,
		"POST /invites":          a.createInvite,
		"DELETE /invites/{id}":   a.deleteInvite,
		"GET /uses":              a.usesSince,
	} {
		if err := h.HandleAdmin(pattern, fn); err != nil {
			return err
		}
	}
	return nil
}

// ---- The link and the account gate ------------------------------------------

// Invitation says whether code opens an invitation that still works, and
// its sign-up link at an identity provider that makes them.
func (Feature) Invitation(ctx context.Context, h feature.Host, code string) (bool, string, error) {
	inv, err := usable(ctx, h.DB(), code)
	if err != nil || inv == nil {
		return false, "", err
	}
	link, err := (admin{h: h, db: h.DB()}).signUpLink(ctx, inv)
	if err != nil {
		h.Logger().Error("getting the invitation's sign-up link failed", "err", err)
	}
	return true, link, nil
}

// signUps keeps two people opening the same invitation at once from
// getting two sign-up links.
var signUps sync.Mutex

// signUpLink is the invitation's sign-up link at the identity provider,
// for its uses left: the same one each time, while it works.
func (a admin) signUpLink(ctx context.Context, inv *invite) (string, error) {
	signUps.Lock()
	defer signUps.Unlock()
	var previous string
	if err := a.db.QueryRowContext(ctx, `SELECT signup_token_id FROM invites WHERE id = ?`, inv.ID).Scan(&previous); err != nil {
		return "", err
	}
	uses, until := inv.MaxUses-inv.Uses, time.Unix(inv.expires, 0)
	if inv.MaxUses == 0 {
		uses = 1000 // any number: as many as a provider's link allows
	}
	if inv.expires == 0 {
		until = time.Now().AddDate(1, 0, 0) // no end: a year at a time
	}
	link, id, err := a.h.SignUpLink(ctx, previous, uses, until)
	if err != nil {
		return "", err
	}
	if id != previous {
		if _, err := a.db.ExecContext(ctx, `UPDATE invites SET signup_token_id = ? WHERE id = ?`, id, inv.ID); err != nil {
			return "", err
		}
	}
	return link, nil
}

// Hold takes a use of the invitation code opens for a registration, until
// a time; "" when the invitation no longer works.
func (Feature) Hold(ctx context.Context, h feature.Host, code string, until time.Time) (string, error) {
	if !codePattern.MatchString(code) {
		return "", nil
	}
	uses.Lock()
	defer uses.Unlock()
	hold := newToken(32)
	res, err := h.DB().ExecContext(ctx, `
		INSERT INTO invites_uses (invite_id, used_at, hold_hash, held_until)
		SELECT id, ?, ?, ? FROM invites
		WHERE code_hash = ? AND (expires_at = 0 OR expires_at > ?) AND (max_uses = 0 OR `+usesOf+` < max_uses)`,
		time.Now().Unix(), hash(hold), until.Unix(), hash(code), time.Now().Unix())
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", nil
	}
	return hold, nil
}

// Keep holds a registration's use until a later time (never sooner), if
// it's still held.
func (Feature) Keep(ctx context.Context, h feature.Host, hold string, until time.Time) error {
	if !holdPattern.MatchString(hold) {
		return nil // a code kept by a registration from before holds
	}
	_, err := h.DB().ExecContext(ctx, `UPDATE invites_uses SET held_until = max(held_until, ?)
		WHERE hold_hash = ? AND held_until > unixepoch()`, until.Unix(), hash(hold))
	return err
}

// Release gives back a use held for a registration.
func (Feature) Release(ctx context.Context, h feature.Host, hold string) error {
	if !holdPattern.MatchString(hold) {
		return nil // a code kept by a registration from before holds
	}
	_, err := h.DB().ExecContext(ctx, `DELETE FROM invites_uses WHERE hold_hash = ?`, hash(hold))
	return err
}

// NewAccount shapes a new account by the visitor's invitation, or refuses
// it when invitations are required and there's none. Someone who
// registered brings the hold their registration took (feature.Held): its
// invitation shapes the account, even if its link has expired since.
// Otherwise the invitation's cookie carries a code, whose invitation must
// still work.
func (Feature) NewAccount(ctx context.Context, h feature.Host, r *http.Request) (*feature.AccountPlan, error) {
	inv, held, registered, err := invitationOf(ctx, h.DB(), r)
	if err != nil {
		return nil, err
	}
	if inv != nil {
		ok, err := templateExists(ctx, h, inv.AccountTemplate)
		if err != nil {
			return nil, err
		}
		if !ok {
			// Refused, even when invitations aren't required: an account on
			// Default would have none of the limits or the end of access
			// this invitation was made with.
			h.Logger().Warn("an invitation's account template no longer exists; make a new invitation", "invite", inv.ID)
			return nil, &feature.Refusal{Type: feature.InvitationRequired}
		}
	}
	if inv == nil {
		// Someone who registered gets an account only with their
		// invitation (rules 91, 92), required or not: once it's deleted,
		// or their hold lapsed, none.
		if (registered || h.Setting("required") == "on") && !feature.Adopting(ctx) && !feature.Admin(ctx) && !feature.Admitted(ctx) {
			return nil, &feature.Refusal{Type: feature.InvitationRequired}
		}
		return nil, nil
	}
	plan := &feature.AccountPlan{Template: inv.AccountTemplate, Label: inv.Label, Ref: inv.ID}
	if held != "" {
		plan.Ref = "held " + held
	}
	if inv.AccessDays > 0 {
		plan.Expires = time.Now().AddDate(0, 0, inv.AccessDays)
	}
	return plan, nil
}

// AccountCreated counts the invitation as used: a registration's held use
// becomes the account's; otherwise the account takes one, if one is left.
// It runs under the core's account-creation lock, so a single-use
// invitation can't be used twice.
func (Feature) AccountCreated(ctx context.Context, h feature.Host, _ *http.Request, accountID string, plan *feature.AccountPlan) error {
	if plan == nil {
		return nil
	}
	uses.Lock()
	defer uses.Unlock()
	var res sql.Result
	var err error
	if held, ok := strings.CutPrefix(plan.Ref, "held "); ok {
		res, err = h.DB().ExecContext(ctx, `
			UPDATE invites_uses SET account_id = ?, used_at = ?, hold_hash = NULL, held_until = NULL
			WHERE hold_hash = ? AND held_until > unixepoch()`,
			accountID, time.Now().Unix(), held)
	} else {
		res, err = h.DB().ExecContext(ctx, `
			INSERT INTO invites_uses (invite_id, account_id, used_at)
			SELECT id, ?, ? FROM invites
			WHERE id = ? AND (expires_at = 0 OR expires_at > ?) AND (max_uses = 0 OR `+usesOf+` < max_uses)`,
			accountID, time.Now().Unix(), plan.Ref, time.Now().Unix())
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("invites: the invitation ran out meanwhile")
	}
	dropUsedUp(ctx, h, accountID)
	return nil
}

// dropUsedUp deletes the sign-up link of the invitation the account used,
// when that use was its last: the link would still make accounts at the
// identity provider. In the background, as the account is being made; a
// failure is logged.
func dropUsedUp(ctx context.Context, h feature.Host, accountID string) {
	var token string
	err := h.DB().QueryRowContext(ctx, `SELECT i.signup_token_id FROM invites_uses u JOIN invites i ON i.id = u.invite_id
		WHERE u.account_id = ? AND i.max_uses > 0 AND i.signup_token_id != ''
			AND (SELECT count(*) FROM invites_uses WHERE invite_id = i.id AND (held_until IS NULL OR held_until > unixepoch())) >= i.max_uses`,
		accountID).Scan(&token)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			h.Logger().Error("invites: reading whether an invitation is used up failed", "err", err)
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if err := h.DropSignUpLink(ctx, token); err != nil {
			h.Logger().Error("invites: a used-up invitation's sign-up link couldn't be deleted", "err", err)
		}
	}()
}

// ForgetProfiles has nothing to do: invitations belong to accounts.
func (Feature) ForgetProfiles(context.Context, *sql.DB, []string) error { return nil }

// ForgetAccount cuts a deleted account's link to the invitation it used; the
// use stays counted, so a used single-use link never works again.
func (Feature) ForgetAccount(ctx context.Context, db *sql.DB, accountID string) error {
	_, err := db.ExecContext(ctx, `UPDATE invites_uses SET account_id = NULL WHERE account_id = ?`, accountID)
	return err
}

type invite struct {
	ID              string `json:"id"`
	Label           string `json:"label"`
	AccountTemplate string `json:"accountTemplate"`
	AccessDays      int    `json:"accessDays"`
	// MaxUses is 0 for any number of people; ExpiresAt is "" for no end.
	MaxUses   int    `json:"maxUses"`
	Uses      int    `json:"uses"`
	ExpiresAt string `json:"expiresAt"`
	CreatedAt string `json:"createdAt"`
	expires   int64
}

const inviteColumns = `id, label, account_template, access_days, max_uses, ` + usesOf + `, expires_at, created_at`

func scanInvite(sc interface{ Scan(...any) error }) (*invite, error) {
	var inv invite
	var created int64
	if err := sc.Scan(&inv.ID, &inv.Label, &inv.AccountTemplate, &inv.AccessDays, &inv.MaxUses, &inv.Uses,
		&inv.expires, &created); err != nil {
		return nil, err
	}
	if inv.expires != 0 {
		inv.ExpiresAt = time.Unix(inv.expires, 0).UTC().Format(time.RFC3339)
	}
	inv.CreatedAt = time.Unix(created, 0).UTC().Format(time.RFC3339)
	return &inv, nil
}

// usable returns the invitation a code opens, or nil when it opens none that
// still works.
func usable(ctx context.Context, db *sql.DB, code string) (*invite, error) {
	if !codePattern.MatchString(code) {
		return nil, nil
	}
	inv, err := scanInvite(db.QueryRowContext(ctx, `SELECT `+inviteColumns+` FROM invites WHERE code_hash = ?`, hash(code)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if (inv.expires != 0 && inv.expires <= time.Now().Unix()) || (inv.MaxUses != 0 && inv.Uses >= inv.MaxUses) {
		return nil, nil
	}
	return inv, nil
}

// invitationOf is the invitation that shapes the visitor's new account,
// nil for none, with the hash of the hold that brings it ("" when it came
// by a code); registered says the visitor registered holding a use of one.
func invitationOf(ctx context.Context, db *sql.DB, r *http.Request) (inv *invite, held string, registered bool, err error) {
	stored, err := feature.Held(ctx)
	if err != nil {
		return nil, "", false, err
	}
	switch {
	case holdPattern.MatchString(stored):
		// Someone who registered: their invitation only, never another's
		// cookie in their browser (rule 91), even once the hold is over.
		inv, err = heldBy(ctx, db, hash(stored))
		return inv, hash(stored), true, err
	case stored != "":
		// A registration from before holds kept the code itself: its
		// invitation only, as with a hold.
		// (Not counted as registered: whether its registration took a
		// use isn't known, so a used-up invitation may be its own.)
		inv, err = usable(ctx, db, stored)
		return inv, "", false, err
	}
	if c, err := cookie.Get(r, cookieName); err == nil {
		inv, err := usable(ctx, db, c.Value)
		return inv, "", false, err
	}
	return nil, "", false, nil
}

// heldBy returns the invitation whose use a registration holds, by the
// hold's hash, or nil when it holds none any more (the hold lapsed, or the
// invitation was deleted).
func heldBy(ctx context.Context, db *sql.DB, holdHash string) (*invite, error) {
	inv, err := scanInvite(db.QueryRowContext(ctx, `SELECT `+inviteColumns+` FROM invites WHERE id =
		(SELECT invite_id FROM invites_uses WHERE hold_hash = ? AND held_until > unixepoch())`, holdHash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return inv, err
}

func templateExists(ctx context.Context, h feature.Host, id string) (bool, error) {
	ts, err := h.Templates(ctx)
	if err != nil {
		return false, err
	}
	for _, t := range ts {
		if t.ID == id {
			return true, nil
		}
	}
	return false, nil
}

func hash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// ---- The control panel ------------------------------------------------------

type admin struct {
	h  feature.Host
	db *sql.DB
}

func (a admin) fail(w http.ResponseWriter, err error) {
	if errors.Is(err, context.Canceled) {
		return // the client left: nobody to answer, nothing wrong
	}
	a.h.Logger().Error("invites: request failed", "err", err)
	feature.Problem(w, feature.Internal, "")
}

func (a admin) accountTemplates(w http.ResponseWriter, r *http.Request) {
	ts, err := a.h.Templates(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	type tj struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		MaxStreams  int    `json:"maxStreams"`
		MaxProfiles int    `json:"maxProfiles"`
	}
	out := []tj{}
	for _, t := range ts {
		out = append(out, tj{t.ID, t.Name, t.MaxStreams, t.MaxProfiles})
	}
	feature.JSON(w, map[string]any{"items": out})
}

type template struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	AccountTemplate string `json:"accountTemplate"`
	AccessDays      int    `json:"accessDays"`
	// ValidDays is 0 for links with no end; MaxUses, 0 for any number of
	// people.
	ValidDays int `json:"validDays"`
	MaxUses   int `json:"maxUses"`
}

func (a admin) templates(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, name, account_template, access_days, valid_days, max_uses FROM invites_templates ORDER BY name`)
	if err != nil {
		a.fail(w, err)
		return
	}
	defer rows.Close()
	out := []template{}
	for rows.Next() {
		var t template
		if err := rows.Scan(&t.ID, &t.Name, &t.AccountTemplate, &t.AccessDays, &t.ValidDays, &t.MaxUses); err != nil {
			a.fail(w, err)
			return
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		a.fail(w, err)
		return
	}
	feature.JSON(w, map[string]any{"items": out})
}

// saveTemplate creates an invite template (POST) or changes one (PUT).
func (a admin) saveTemplate(w http.ResponseWriter, r *http.Request) {
	var t template
	if !decode(w, r, &t) {
		return
	}
	exists, err := templateExists(r.Context(), a.h, t.AccountTemplate)
	if err != nil {
		a.fail(w, err)
		return
	}
	switch {
	case !plain(t.Name, 64) || t.Name == "":
		feature.Problem(w, feature.InvalidRequest, "a name is plain text, 1 to 64 characters")
		return
	case !exists:
		feature.Problem(w, feature.InvalidRequest, "unknown account template")
		return
	case t.AccessDays < 0 || t.AccessDays > 3650:
		feature.Problem(w, feature.InvalidRequest, "access: 0 (no end) to 3650 days")
		return
	case t.ValidDays < 0 || t.ValidDays > 3650:
		feature.Problem(w, feature.InvalidRequest, "a link works 1 to 3650 days, or 0 for no end")
		return
	case t.MaxUses < 0 || t.MaxUses > 100000:
		feature.Problem(w, feature.InvalidRequest, "uses: 1 to 100000, or 0 for any number")
		return
	}
	if id := r.PathValue("id"); id != "" {
		var res sql.Result
		res, err = a.db.ExecContext(r.Context(), `
			UPDATE invites_templates SET name = ?, account_template = ?, access_days = ?, valid_days = ?, max_uses = ?
			WHERE id = ?`, t.Name, t.AccountTemplate, t.AccessDays, t.ValidDays, t.MaxUses, id)
		if err == nil {
			if n, _ := res.RowsAffected(); n == 0 {
				feature.Problem(w, feature.NotFound, "")
				return
			}
		}
		t.ID = id
	} else {
		t.ID = newID("itmpl_")
		_, err = a.db.ExecContext(r.Context(), `
			INSERT INTO invites_templates (id, name, account_template, access_days, valid_days, max_uses)
			VALUES (?, ?, ?, ?, ?, ?)`, t.ID, t.Name, t.AccountTemplate, t.AccessDays, t.ValidDays, t.MaxUses)
	}
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		feature.Problem(w, feature.InvalidRequest, "another invite template has that name")
		return
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	feature.JSON(w, t)
}

func (a admin) deleteTemplate(w http.ResponseWriter, r *http.Request) {
	if _, err := a.db.ExecContext(r.Context(), `DELETE FROM invites_templates WHERE id = ?`, r.PathValue("id")); err != nil {
		a.fail(w, err)
		return
	}
	feature.NoContent(w)
}

func (a admin) invites(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT `+inviteColumns+` FROM invites ORDER BY created_at DESC, id`)
	if err != nil {
		a.fail(w, err)
		return
	}
	defer rows.Close()
	out := []*invite{}
	for rows.Next() {
		inv, err := scanInvite(rows)
		if err != nil {
			a.fail(w, err)
			return
		}
		out = append(out, inv)
	}
	if err := rows.Err(); err != nil {
		a.fail(w, err)
		return
	}
	feature.JSON(w, map[string]any{"items": out})
}

// usesSince (GET /uses?since=Unix seconds) lists the invitations used by
// a registration since then (its account comes later, when its person
// sets it up): the invitation's name and the account template it gives,
// for the control panel to say so. An account made from an invitation is
// the core's news, not this.
func (a admin) usesSince(w http.ResponseWriter, r *http.Request) {
	since, err := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	if err != nil || since <= 0 {
		feature.Problem(w, feature.InvalidRequest, "since: a time in Unix seconds")
		return
	}
	ts, err := a.h.Templates(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	names := map[string]string{}
	for _, t := range ts {
		names[t.ID] = t.Name
	}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT u.rowid, i.label, i.account_template FROM invites_uses u JOIN invites i ON i.id = u.invite_id
		WHERE u.hold_hash IS NOT NULL AND u.used_at >= ? ORDER BY u.used_at, u.rowid`, since)
	if err != nil {
		a.fail(w, err)
		return
	}
	defer rows.Close()
	type use struct {
		ID         string `json:"id"`
		Invitation string `json:"invitation"`
		Template   string `json:"template"`
	}
	out := []use{}
	for rows.Next() {
		var id int64
		var label, tmpl string
		if err := rows.Scan(&id, &label, &tmpl); err != nil {
			a.fail(w, err)
			return
		}
		out = append(out, use{ID: strconv.FormatInt(id, 10), Invitation: label, Template: names[tmpl]})
	}
	if err := rows.Err(); err != nil {
		a.fail(w, err)
		return
	}
	feature.JSON(w, map[string]any{"items": out})
}

// createInvite makes an invitation from a template, for someone. Its link
// is given this once: only the code's hash is kept.
func (a admin) createInvite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Template string `json:"template"`
		Label    string `json:"label"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !plain(req.Label, 64) {
		feature.Problem(w, feature.InvalidRequest, "who it's for is plain text, 64 characters at most")
		return
	}
	var t template
	err := a.db.QueryRowContext(r.Context(), `
		SELECT account_template, access_days, valid_days, max_uses FROM invites_templates WHERE id = ?`, req.Template).
		Scan(&t.AccountTemplate, &t.AccessDays, &t.ValidDays, &t.MaxUses)
	if errors.Is(err, sql.ErrNoRows) {
		feature.Problem(w, feature.InvalidRequest, "unknown invite template")
		return
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	// A link that could never work isn't made.
	if exists, err := templateExists(r.Context(), a.h, t.AccountTemplate); err != nil {
		a.fail(w, err)
		return
	} else if !exists {
		feature.Problem(w, feature.InvalidRequest, "this invite template's account template no longer exists")
		return
	}
	code := newCode()
	now := time.Now()
	id := newID("inv_")
	expires := int64(0) // no end
	if t.ValidDays > 0 {
		expires = now.AddDate(0, 0, t.ValidDays).Unix()
	}
	if _, err := a.db.ExecContext(r.Context(), `
		INSERT INTO invites (id, code_hash, label, account_template, access_days, max_uses, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, hash(code), req.Label, t.AccountTemplate, t.AccessDays, t.MaxUses,
		expires, now.Unix()); err != nil {
		a.fail(w, err)
		return
	}
	inv, err := scanInvite(a.db.QueryRowContext(r.Context(), `SELECT `+inviteColumns+` FROM invites WHERE id = ?`, id))
	if err != nil {
		a.fail(w, err)
		return
	}
	feature.JSON(w, map[string]any{"invite": inv, "link": a.h.SiteURL() + "/invite/" + code})
}

// deleteInvite deletes an invitation, its sign-up link at the identity
// provider first: a link left there would still make accounts. The link
// not deleted, the invitation stays, to try again.
func (a admin) deleteInvite(w http.ResponseWriter, r *http.Request) {
	signUps.Lock()
	defer signUps.Unlock()
	var token string
	err := a.db.QueryRowContext(r.Context(), `SELECT signup_token_id FROM invites WHERE id = ?`, r.PathValue("id")).Scan(&token)
	if errors.Is(err, sql.ErrNoRows) {
		feature.NoContent(w)
		return
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	if err := a.h.DropSignUpLink(r.Context(), token); err != nil {
		a.h.Logger().Error("invites: an invitation's sign-up link couldn't be deleted, so the invitation stays", "err", err)
		feature.Problem(w, feature.Internal, "Its sign-up link at the identity provider couldn't be deleted, so the invitation stays: try again (Overfin's log says why).")
		return
	}
	if _, err := a.db.ExecContext(r.Context(), `DELETE FROM invites WHERE id = ?`, r.PathValue("id")); err != nil {
		a.fail(w, err)
		return
	}
	feature.NoContent(w)
}

// ---- Helpers ----------------------------------------------------------------

// decode reads a small JSON body strictly, answering the problem itself.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		feature.Problem(w, feature.InvalidRequest, "")
		return false
	}
	return true
}

// plain reports whether s is plain text of at most max characters.
func plain(s string, max int) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max || strings.TrimSpace(s) != s {
		return false
	}
	for _, c := range s {
		if unicode.IsControl(c) || unicode.Is(unicode.Bidi_Control, c) {
			return false
		}
	}
	return true
}

func newCode() string { return newToken(16) }

// newToken is n random bytes, base64url.
func newToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func newID(prefix string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}
