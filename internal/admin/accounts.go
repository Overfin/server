package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/overfin/server/internal/connector"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/textclean"
)

// Users: every account with its profiles and devices, and what the operator
// can do about them.

type accountJSON struct {
	ID string `json:"id"`
	// Subject is the identity provider's ID for the person, to look them up
	// there until a connector shows names.
	Subject   string      `json:"subject"`
	Label     string      `json:"label,omitempty"`
	CreatedAt string      `json:"createdAt"`
	Status    string      `json:"status"` // active, disabled, expired
	ExpiresAt string      `json:"expiresAt,omitempty"`
	Template  templateRef `json:"template"`
	// HistoryCopiedAt is when a history from another server was copied
	// in (migration), which it may do once until allowed again.
	HistoryCopiedAt string `json:"historyCopiedAt,omitempty"`
	// Person is who the identity provider says this is, live from the
	// connector; absent without one, or when the provider doesn't know.
	Person   *connector.Person `json:"person,omitempty"`
	Profiles []adminProfile    `json:"profiles"`
	Sessions []adminSession    `json:"sessions"`
}

type adminProfile struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Owner     bool   `json:"owner"`
	MaxAge    *int   `json:"maxAge,omitempty"`
	HasPIN    bool   `json:"hasPin"`
	PINLocked bool   `json:"pinLocked"`
}

type adminSession struct {
	ID           string `json:"id"`
	Device       string `json:"device,omitempty"`
	Profile      string `json:"profile,omitempty"`
	CreatedAt    string `json:"createdAt"`
	LastActiveAt string `json:"lastActiveAt"`
}

func (p *Panel) accountJSON(r *http.Request, a *store.Account) (accountJSON, error) {
	ctx := r.Context()
	out := accountJSON{ID: a.ID, Subject: a.Subject, Label: a.Label, CreatedAt: a.Created.Format(time.RFC3339),
		Status: "active", Template: templateRef{ID: a.Template.ID, Name: a.Template.Name},
		Profiles: []adminProfile{}, Sessions: []adminSession{}}
	switch {
	case a.Disabled:
		out.Status = "disabled"
	case a.Expired(p.clock()):
		out.Status = "expired"
	}
	if !a.Expires.IsZero() {
		out.ExpiresAt = a.Expires.Format(time.RFC3339)
	}
	if at, done, err := p.Store.AccountCopy(ctx, a.ID); err != nil {
		return out, err
	} else if done {
		out.HistoryCopiedAt = at.Format(time.RFC3339)
	}
	profiles, err := p.Store.Profiles(ctx, a.ID)
	if err != nil {
		return out, err
	}
	locks, err := p.Store.PINLocks(ctx, a.ID)
	if err != nil {
		return out, err
	}
	names := map[string]string{}
	ownerName := ""
	for _, pr := range profiles {
		names[pr.ID] = pr.Name
		if pr.Owner {
			ownerName = pr.Name
		}
		out.Profiles = append(out.Profiles, adminProfile{ID: pr.ID, Name: pr.Name, Kind: pr.Kind, Owner: pr.Owner,
			MaxAge: pr.MaxAge, HasPIN: pr.HasPIN, PINLocked: locks[pr.ID]})
	}
	sessions, err := p.Store.Sessions(ctx, a.ID)
	if err != nil {
		return out, err
	}
	for _, s := range sessions {
		name := names[s.ActiveProfileID]
		if s.ActiveProfileID == "" {
			name = ownerName + " (no profile chosen)"
		}
		out.Sessions = append(out.Sessions, adminSession{ID: s.ID, Device: s.Device, Profile: name,
			CreatedAt: s.Created.Format(time.RFC3339), LastActiveAt: s.LastActive.Format(time.RFC3339)})
	}
	return out, nil
}

func (p *Panel) accounts(w http.ResponseWriter, r *http.Request, _ *session) {
	all, err := p.Store.Accounts(r.Context())
	if err != nil {
		p.fail(w, "listing accounts", err)
		return
	}
	// Who's who, from the connector. Without it, or if it fails, the list
	// still works, and says why names are missing.
	directory := "none"
	var people map[string]connector.Person
	if p.Directory != nil {
		people, err = p.Directory.People(r.Context())
	}
	switch {
	case p.Directory == nil:
	case err != nil:
		directory = "unreachable"
		p.Logger.Warn("control panel: the connector failed", "err", err)
	default:
		directory = "ok"
	}
	out := []accountJSON{}
	for _, a := range all {
		aj, err := p.accountJSON(r, a)
		if err != nil {
			p.fail(w, "listing accounts", err)
			return
		}
		if person, ok := people[a.Subject]; ok {
			aj.Person = &person
		}
		out = append(out, aj)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "directory": directory})
}

type accountChange struct {
	Label    *string `json:"label"`
	Disabled *bool   `json:"disabled"`
	// ExpiresAt is an RFC 3339 time, or "" for never.
	ExpiresAt *string `json:"expiresAt"`
	// TemplateID puts the account on another account template.
	TemplateID *string `json:"templateId"`
}

func (p *Panel) changeAccount(w http.ResponseWriter, r *http.Request, s *session) {
	ctx := r.Context()
	var c accountChange
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		invalid(w, "not a valid change")
		return
	}
	var expires time.Time
	if c.ExpiresAt != nil && *c.ExpiresAt != "" {
		t, err := time.Parse(time.RFC3339, *c.ExpiresAt)
		if err != nil {
			invalid(w, "expiresAt must be a date and time (RFC 3339), or empty")
			return
		}
		expires = t
	}
	if c.Label != nil {
		label, ok := textclean.Name(*c.Label, 64)
		if !ok {
			invalid(w, "a label is plain text, 64 characters at most")
			return
		}
		c.Label = &label
	}
	id := r.PathValue("id")
	a, err := p.Store.AccountByID(ctx, id)
	if err != nil {
		notFound(w, "No such account")
		return
	}
	if c.Disabled != nil && *c.Disabled && p.own(ctx, a, s) {
		invalid(w, "You can't disable your own account: you'd lose the control panel. Another admin can.")
		return
	}
	if c.ExpiresAt != nil && *c.ExpiresAt != "" && p.own(ctx, a, s) {
		invalid(w, "You can't put an end to your own account's access: you'd lose the control panel. Another admin can.")
		return
	}
	// The template checked before anything is saved: a refusal changes
	// nothing.
	if c.TemplateID != nil {
		ts, err := p.Store.Templates(ctx)
		if err != nil {
			p.fail(w, "changing an account", err)
			return
		}
		if !slices.ContainsFunc(ts, func(t *store.Template) bool { return t.ID == *c.TemplateID }) {
			invalid(w, "no such template")
			return
		}
	}
	if c.Label != nil {
		err = errors.Join(err, p.Store.SetAccountLabel(ctx, a.ID, *c.Label))
	}
	if c.Disabled != nil {
		err = errors.Join(err, p.Store.SetAccountDisabled(ctx, a.ID, *c.Disabled))
	}
	if c.ExpiresAt != nil {
		err = errors.Join(err, p.Store.SetAccountExpiry(ctx, a.ID, expires))
	}
	if c.TemplateID != nil {
		if terr := p.Store.SetAccountTemplate(ctx, a.ID, *c.TemplateID); errors.Is(terr, store.ErrNotFound) {
			invalid(w, "no such template")
			return
		} else {
			err = errors.Join(err, terr)
		}
		p.accessChanged()
	}
	// Its playbacks end when it may no longer play them: on another
	// template, disabled, or expired. The form sends the template it has,
	// changed or not.
	otherTemplate := c.TemplateID != nil && *c.TemplateID != a.Template.ID
	if otherTemplate || (c.Disabled != nil && *c.Disabled) || (c.ExpiresAt != nil && !expires.IsZero() && !expires.After(time.Now())) {
		p.endPlaybacksOf(a.ID, "")
	}
	if err != nil {
		p.fail(w, "changing an account", err)
		return
	}
	if a, err = p.Store.AccountByID(ctx, id); err != nil {
		p.fail(w, "changing an account", err)
		return
	}
	aj, err := p.accountJSON(r, a)
	if err != nil {
		p.fail(w, "changing an account", err)
		return
	}
	p.Logger.Info("account changed in the control panel", "user", p.logID(a.Subject), "by", s.logID)
	writeJSON(w, http.StatusOK, aj)
}

// deleteAccount deletes an account like its owner would.
func (p *Panel) deleteAccount(w http.ResponseWriter, r *http.Request, s *session) {
	if a, err := p.Store.AccountByID(r.Context(), r.PathValue("id")); err == nil && p.own(r.Context(), a, s) {
		invalid(w, "You can't delete your own account here: you'd lose the control panel. Another admin can, or you can from the site.")
		return
	}
	_, err := p.Provisioner().DeleteAccount(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		notFound(w, "No such account")
		return
	} else if err != nil {
		p.fail(w, "deleting an account", err)
		return
	}
	p.endPlaybacksOf(r.PathValue("id"), "")
	w.WriteHeader(http.StatusNoContent)
}

func (p *Panel) unlockPIN(w http.ResponseWriter, r *http.Request, _ *session) {
	if err := p.Store.UnlockPIN(r.Context(), r.PathValue("id")); errors.Is(err, store.ErrNotFound) {
		notFound(w, "No such profile")
		return
	} else if err != nil {
		p.fail(w, "unlocking a PIN", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// endPlaybacksOf stops an account's playbacks (or one session's), when
// the panel knows what plays.
func (p *Panel) endPlaybacksOf(accountID, sessionID string) {
	if p.Playing != nil {
		p.Playing.EndPlaybacksOf(accountID, sessionID)
	}
}

func (p *Panel) endSession(w http.ResponseWriter, r *http.Request, _ *session) {
	err := p.Store.DeleteSession(r.Context(), r.PathValue("id"), r.PathValue("session"))
	if errors.Is(err, store.ErrNotFound) {
		notFound(w, "No such session")
		return
	} else if err != nil {
		p.fail(w, "ending a session", err)
		return
	}
	p.endPlaybacksOf(r.PathValue("id"), r.PathValue("session"))
	w.WriteHeader(http.StatusNoContent)
}

// allowHistoryCopy lets an account bring a history from another server
// again, and frees the accounts it came from to be copied again. What was
// copied stays.
func (p *Panel) allowHistoryCopy(w http.ResponseWriter, r *http.Request, s *session) {
	n, err := p.Store.ForgetCopies(r.Context(), r.PathValue("id"))
	if err != nil {
		p.fail(w, "allowing a history copy again", err)
		return
	}
	if n > 0 {
		p.Logger.Info("an account may bring a history again", "account", p.logID(r.PathValue("id")), "by", s.logID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *Panel) fail(w http.ResponseWriter, what string, err error) {
	if errors.Is(err, context.Canceled) {
		return // the client left: nobody to answer, nothing wrong
	}
	p.Logger.Error("control panel: "+what+" failed", "err", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"type": "internal-error", "detail": "Overfin's log says why"})
}

func invalid(w http.ResponseWriter, detail string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": detail})
}

// notFound answers that what a request names isn't there, in JSON as
// every answer the panel reads: it shows the detail.
func notFound(w http.ResponseWriter, detail string) {
	writeJSON(w, http.StatusNotFound, map[string]string{"type": "not-found", "detail": detail})
}

type templateRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// own says whether a is the account of the admin signed in to the panel,
// with Overfin's own sign-in (an identity provider's admins come in by its
// groups, whatever their account).
func (p *Panel) own(ctx context.Context, a *store.Account, s *session) bool {
	if p.SiteAdmin == nil {
		return false
	}
	u, err := p.Store.UserBySubject(ctx, a.Subject)
	return err == nil && strings.EqualFold(u.Email, s.name)
}
