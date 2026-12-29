package overfin

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/connector"
	ofmail "github.com/overfin/server/internal/mail"
	"github.com/overfin/server/internal/oidc"
	"github.com/overfin/server/internal/password"
	"github.com/overfin/server/internal/store"
)

// importPeople runs -import-people: before moving from an identity provider
// to managed sign-in, everyone the provider has, with an email, gets to
// sign in with it, under the user ID they already have, so their account
// stays theirs. Those whose last login put them in the control panel's
// group are admins. With identity.required_group set, only the people the
// provider puts in that group are imported. Run it with the provider's
// configuration still in place ([connector]); people already there are
// left as they are.
func importPeople(ctx context.Context, cfg *config.Config, db *store.Store, w io.Writer) error {
	cn := cfg.Connector
	if !cn.Enabled() {
		return errors.New("-import-people reads people from the identity provider: it needs [connector] in the configuration")
	}
	dir := connector.New(cn.Kind, cn.URL, cfg.Secrets.ConnectorToken, oidc.NewClient(cn.Dial))
	return importFrom(ctx, dir, cfg.Admin.Group, cfg.Identity.RequiredGroup, db, w)
}

// importFrom imports the people of dir; adminGroup names the admins' group,
// and requiredGroup, when set, the group someone must be in to be imported.
// Someone whose membership the provider can't tell is left out, and so is
// an email the provider says is unverified, or one two of its people share.
func importFrom(ctx context.Context, dir connector.Directory, adminGroup, requiredGroup string, db *store.Store, w io.Writer) error {
	people, err := dir.People(ctx)
	if err != nil {
		return fmt.Errorf("reading people from the identity provider: %w", err)
	}
	var members map[string]bool
	if requiredGroup != "" {
		members = map[string]bool{}
		g, ok := dir.(connector.Groups)
		if !ok {
			fmt.Fprintf(w, "This identity provider can't tell who is in %q: nobody is imported.\n", requiredGroup)
		} else if members, err = g.Members(ctx, requiredGroup); err != nil {
			return fmt.Errorf("reading who is in %q from the identity provider: %w", requiredGroup, err)
		}
	}
	admins := map[string]bool{}
	if g := adminGroup; g != "" {
		if admins, err = db.SubjectsInGroup(ctx, g); err != nil {
			return err
		}
	}
	// An email two of the provider's people share is nobody's for sure:
	// neither gets it.
	sharing := map[string]int{}
	for _, p := range people {
		if p.Email != "" {
			sharing[strings.ToLower(p.Email)]++
		}
	}
	var added, adminCount, skipped, shared int
	for subject, p := range people {
		if sharing[strings.ToLower(p.Email)] > 1 {
			skipped++
			shared++
			continue
		}
		// Checked as the site checks it, so each person brought can sign in.
		if clean, ok := ofmail.CleanAddress(p.Email); !p.Active || p.EmailUnverified || !ok || clean != strings.ToLower(p.Email) {
			skipped++
			continue
		}
		if members != nil && !members[subject] {
			skipped++
			continue
		}
		if _, err := db.UserBySubject(ctx, subject); err == nil {
			skipped++ // already there
			continue
		}
		switch err := db.ImportUser(ctx, subject, p.Email, admins[subject]); {
		case errors.Is(err, store.ErrEmailTaken):
			skipped++
			continue
		case err != nil:
			return err
		}
		added++
		if admins[subject] {
			adminCount++
		}
	}
	why := "no usable email, disabled, or already there"
	if requiredGroup != "" {
		why = fmt.Sprintf("no usable email, disabled, not in %q, or already there", requiredGroup)
	}
	fmt.Fprintf(w, "%d people imported (%d admins); %d left out (%s).\n", added, adminCount, skipped, why)
	if shared > 0 {
		fmt.Fprintf(w, "%d of them share their email with someone else there: none of those emails was imported.\n", shared)
	}
	if adminCount == 0 {
		fmt.Fprintln(w, "No admin was found among them: with managed sign-in, the setup page will ask for one.")
	}
	return nil
}

// setPassword runs -set-password: a new password for someone who can't
// sign in otherwise (an admin locked out, no email server), read from the
// terminal, following the password rules. Their other logins end. Whoever
// runs it has the server in hand already.
func setPassword(ctx context.Context, cfg *config.Config, db *store.Store, email string, in io.Reader, w io.Writer) error {
	if cfg.Identity.Mode != "managed" {
		return errors.New("-set-password is for managed sign-in (identity.mode = \"managed\")")
	}
	u, err := db.UserByEmail(ctx, email)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("nobody signs in with %s here", email)
	}
	if err != nil {
		return err
	}
	rules, err := db.PasswordRules(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "New password for %s (%d characters at least): ", u.Email, rules.MinLength)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && line == "" {
		return errors.New("no password given")
	}
	pw := strings.TrimRight(line, "\r\n")
	if lacks := rules.Lacks(pw); lacks != "" {
		return fmt.Errorf("that password lacks: %s", lacks)
	}
	hash, err := password.Hash(pw)
	if err != nil {
		return err
	}
	if err := db.SetPassword(ctx, u.Subject, hash); err != nil {
		return err
	}
	if err := db.ConfirmUser(ctx, u.Subject); err != nil {
		return err
	}
	if err := db.SetMustChange(ctx, u.Subject, false); err != nil {
		return err
	}
	if err := db.DeleteLogins(ctx, u.Subject); err != nil {
		return err
	}
	fmt.Fprintln(w, "\nDone: sign in with it.")
	return nil
}

// setPanelPassword makes or changes the control panel's own login on the
// backend, from the terminal: a username (the current one kept when none is
// typed) and a password.
func setPanelPassword(ctx context.Context, db *store.Store, in io.Reader, w io.Writer) error {
	current, _, _, err := db.PanelAccount(ctx)
	if err != nil {
		return err
	}
	r := bufio.NewReader(in)
	if current != "" {
		fmt.Fprintf(w, "Control panel username [%s]: ", current)
	} else {
		fmt.Fprint(w, "Control panel username: ")
	}
	line, _ := r.ReadString('\n')
	username := cmp.Or(strings.TrimSpace(line), current)
	if username == "" || len(username) > 64 {
		return errors.New("a username of 1 to 64 characters is needed")
	}
	fmt.Fprintf(w, "New password (%d characters at least, with a digit and a special character): ", password.MinLength)
	line, err = r.ReadString('\n')
	if err != nil && line == "" {
		return errors.New("no password given")
	}
	pw := strings.TrimRight(line, "\r\n")
	if lacks := password.DefaultRules.Lacks(pw); lacks != "" {
		return fmt.Errorf("that password lacks: %s", lacks)
	}
	hash, err := password.Hash(pw)
	if err != nil {
		return err
	}
	if err := db.SetPanelAccount(ctx, username, hash); err != nil {
		return err
	}
	fmt.Fprintln(w, "The control panel's login is saved. Restart the backend to end the panel sessions already open.")
	return nil
}
