package api

import (
	"errors"
	"github.com/overfin/server/internal/playback"
	"net/http"
	"time"

	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/store"
)

// ---- Deleting an account ----------------------------------------------------

// deleteAccount deletes the account and everything Overfin holds about it
// (rule 66). Owner only, after a fresh login.
func (a Account) deleteAccount(w http.ResponseWriter, r *http.Request) {
	if a.Sessions.InDemo(w) {
		return
	}
	c := a.Sessions.Current(w, r)
	if c == nil {
		return
	}
	if !c.IsOwner() {
		problem.Send(w, problem.OwnerOnly, "")
		return
	}
	if !a.Sessions.RequireFresh(w, c) {
		return
	}
	_, err := a.Provisioner.DeleteAccount(r.Context(), c.Account.ID)
	if err != nil {
		a.Logger.Error("deleting an account failed", "err", err)
		problem.Send(w, problem.Internal, "")
		return
	}
	if a.EndPlaybacks != nil {
		a.EndPlaybacks(func(s *playback.Stream) bool { return s.AccountID == c.Account.ID })
	}
	clearCookie(w, r)
	if in := a.Sessions.SignIn; in != nil {
		in.Logout(w, r)
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- Downloading your data --------------------------------------------------

type exportJSON struct {
	ExportedAt string              `json:"exportedAt"`
	Account    *exportAccountJSON  `json:"account,omitempty"`
	Profiles   []exportProfileJSON `json:"profiles"`
	Sessions   []exportSessionJSON `json:"sessions"`
}

type exportAccountJSON struct {
	ID        string `json:"id"`
	CreatedAt string `json:"createdAt"`
	// With Overfin's own sign-in: the email it signs in with, and whether
	// it's an admin's.
	Email    string `json:"email,omitempty"`
	Admin    bool   `json:"admin,omitempty"`
	Language string `json:"language,omitempty"`
	// What the operator set: a label, when access ends, what it may do.
	Label     string           `json:"label,omitempty"`
	ExpiresAt string           `json:"expiresAt,omitempty"`
	Limits    exportLimitsJSON `json:"limits"`
	// Tastes are what the account said it likes, when it was asked.
	Tastes *tastesJSON `json:"tastes,omitempty"`
	// DownloadStarts are when its downloads started, 30 days, kept for
	// its downloads of the day (those of profiles deleted since too).
	DownloadStarts []string `json:"downloadStarts,omitempty"`
}

type exportLimitsJSON struct {
	Template    string `json:"template"`
	MaxStreams  int    `json:"maxStreams"`
	MaxProfiles int    `json:"maxProfiles"`
	// Categories, when present, are the only ones its profiles see.
	Categories []string `json:"categories,omitempty"`
	// Downloads at once (0: none), a day (0: no daily cap), and each
	// one's speed cap in kbit/s (0: the default, 10,000).
	MaxDownloads    int `json:"maxDownloads"`
	DownloadsPerDay int `json:"downloadsPerDay"`
	DownloadKbps    int `json:"downloadKbps"`
}

type exportProfileJSON struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Owner    bool   `json:"owner"`
	Language string `json:"language,omitempty"`
	// AudioLanguage and SubtitleLanguage are the audio and subtitles it
	// prefers (see the profile's own).
	AudioLanguage    string `json:"audioLanguage,omitempty"`
	SubtitleLanguage string `json:"subtitleLanguage,omitempty"`
	MaxAge           *int   `json:"maxAge,omitempty"`
	// Categories and Libraries, when present, are the only ones it sees
	// (by ID); BlockedTags are hidden from it.
	Categories  []string `json:"categories,omitempty"`
	Libraries   []string `json:"libraries,omitempty"`
	BlockedTags []string `json:"blockedTags,omitempty"`
	// KidsTitles is its "children's content" choice; absent, not chosen.
	KidsTitles *bool  `json:"kidsTitles,omitempty"`
	HasPIN     bool   `json:"hasPin"`
	CreatedAt  string `json:"createdAt"`
	// OutOfContinue are the series it took out of Continue Watching (by
	// title key), and when.
	OutOfContinue map[string]string `json:"outOfContinueWatching,omitempty"`
	// NotInterested are the films and series it said it isn't interested
	// in (by title key), and when.
	NotInterested map[string]string `json:"notInterested,omitempty"`
	// Wishlist is its wished titles (by title key), first the one wanted
	// most; WishesOff, that its owner switched its wishing off.
	Wishlist  []string `json:"wishlist,omitempty"`
	WishesOff bool     `json:"wishesOff,omitempty"`
	// WishesArrived are the wished titles that came (by title key), and
	// when.
	WishesArrived map[string]string `json:"wishesArrived,omitempty"`
	// Tracks are the audio and subtitles it chose while watching a title
	// (by title key): languages, subtitles "" when turned off.
	Tracks map[string]exportTracksJSON `json:"tracks,omitempty"`
	// Titles is what Overfin keeps about what the profile did with each
	// title: where it stopped, whether it watched it, how many times and
	// when last, its favorites.
	Titles []exportTitleJSON `json:"titles"`
	// Modules holds what each switched-on module keeps about the profile,
	// by module name (the watchlist, say).
	Modules map[string]any `json:"modules,omitempty"`
	// Downloads are its downloads' playbacks, kept 30 days after each
	// play for what it watches offline (latest first).
	Downloads []exportDownloadJSON `json:"downloads,omitempty"`
	// Playbacks are its playback events, its History page's lines, the
	// last watched first, those too short to be listed yet too; those it
	// removed aren't kept.
	Playbacks []exportPlaybackJSON `json:"playbacks,omitempty"`
}

// exportPlaybackJSON is one of its playback events: the title, the item
// it played as here (none: a paired server's copy), when it was last
// watched.
type exportPlaybackJSON struct {
	Title string `json:"title"`
	Item  string `json:"item,omitempty"`
	At    string `json:"at"`
}

// exportDownloadJSON is a download's playback as kept: the title, the
// copy (its item here, or the paired server it came from; its version ID
// and etag), how it was served (direct: the file; transcode: a
// conversion), when it was played, and the latest report kept for it.
type exportDownloadJSON struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Item         string `json:"item,omitempty"`
	PairedServer string `json:"pairedServer,omitempty"`
	VersionID    string `json:"versionId"`
	ETag         string `json:"etag"`
	Method       string `json:"method"`
	PlayedAt     string `json:"playedAt"`
	LastReportAt string `json:"lastReportAt,omitempty"`
	FinishedAt   string `json:"finishedAt,omitempty"`
}

type exportTracksJSON struct {
	Audio     string  `json:"audio,omitempty"`
	Subtitles *string `json:"subtitles,omitempty"`
}

type exportTitleJSON struct {
	Title        string `json:"title"`
	Item         string `json:"item,omitempty"`
	PositionMs   int64  `json:"positionMs,omitempty"`
	Played       bool   `json:"played"`
	PlayCount    int    `json:"playCount,omitempty"`
	LastPlayedAt string `json:"lastPlayedAt,omitempty"`
	Favorite     bool   `json:"favorite"`
}

type exportSessionJSON struct {
	ID           string `json:"id"`
	Device       string `json:"device,omitempty"`
	ProfileName  string `json:"profileName,omitempty"`
	CreatedAt    string `json:"createdAt"`
	LastActiveAt string `json:"lastActiveAt,omitempty"`
}

// export answers with what Overfin holds about the account (from the owner
// profile) or about the active profile only (from any other), never
// secrets (rule 75). The account's covers the owner profile and its kids
// profiles whole; of the other standard profiles, only what the owner
// sees anyway, their limits and preferences: what they do is their own
// (rules 59, 73). The whole account needs the
// account holder's fresh login; a profile's own data needs only that
// profile's PIN, if it has one: the people using other profiles don't know
// the account's login, and without a PIN the profile is open to anyone at
// the device anyway. Kids profiles can't export themselves: their data is
// in the owner's export.
func (a Account) export(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PIN string `json:"pin"`
	}
	if r.ContentLength != 0 && !decode(r, &req) {
		problem.Send(w, problem.InvalidRequest, "")
		return
	}
	c := a.Sessions.Current(w, r)
	if c == nil {
		return
	}
	if c.Profile.Kind == "kids" {
		// A child's data is the account holder's to handle: it's in the
		// owner's whole-account export.
		problem.Send(w, problem.OwnerOnly, "")
		return
	}
	if c.IsOwner() {
		if !a.Sessions.RequireFresh(w, c) {
			return
		}
	} else if !checkPIN(w, r.Context(), a.PINs, a.Logger, c.Account.ID, c.Profile.ID, req.PIN) {
		return
	}
	ctx := r.Context()
	profiles := []*store.Profile{c.Profile}
	out := exportJSON{ExportedAt: time.Now().UTC().Format(time.RFC3339), Profiles: []exportProfileJSON{}, Sessions: []exportSessionJSON{}}
	if c.IsOwner() {
		var err error
		if profiles, err = a.Sessions.Store.Profiles(ctx, c.Account.ID); err != nil {
			problem.Send(w, problem.Internal, "")
			return
		}
		acct := c.Account
		out.Account = &exportAccountJSON{ID: acct.ID, CreatedAt: acct.Created.Format(time.RFC3339),
			Language: acct.Language, Label: acct.Label,
			Limits: exportLimitsJSON{Template: acct.Template.Name, MaxStreams: acct.Template.MaxStreams, MaxProfiles: acct.Template.MaxProfiles,
				Categories: acct.Template.Categories, MaxDownloads: acct.Template.MaxDownloads,
				DownloadsPerDay: acct.Template.DownloadsPerDay, DownloadKbps: acct.Template.DownloadKbps}}
		if !acct.Expires.IsZero() {
			out.Account.ExpiresAt = acct.Expires.UTC().Format(time.RFC3339)
		}
		switch t, err := a.Sessions.Store.AccountTastes(ctx, acct.ID); {
		case err != nil:
			a.Logger.Error("reading the account's tastes for an export failed", "err", err)
			problem.Send(w, problem.Internal, "")
			return
		case t != nil:
			tj := tastesOf(t)
			out.Account.Tastes = &tj
		}
		starts, err := a.Sessions.Store.DownloadStarts(ctx, acct.ID)
		if err != nil {
			a.Logger.Error("reading the account's downloads started for an export failed", "err", err)
			problem.Send(w, problem.Internal, "")
			return
		}
		for _, at := range starts {
			out.Account.DownloadStarts = append(out.Account.DownloadStarts, at.UTC().Format(time.RFC3339))
		}
		switch u, err := a.Sessions.Store.UserBySubject(ctx, acct.Subject); {
		case err == nil:
			out.Account.Email, out.Account.Admin = u.Email, u.Admin
		case !errors.Is(err, store.ErrNotFound):
			a.Logger.Error("reading the account's sign-in for an export failed", "err", err)
			problem.Send(w, problem.Internal, "")
			return
		}
	}
	names := map[string]string{}
	for _, p := range profiles {
		names[p.ID] = p.Name
		settings := exportProfileJSON{
			ID: p.ID, Name: p.Name, Kind: p.Kind, Owner: p.Owner, Language: p.Language,
			AudioLanguage: p.AudioLanguage, SubtitleLanguage: p.SubtitleLanguage,
			MaxAge: p.MaxAge, Categories: p.Categories, Libraries: p.Libraries, BlockedTags: p.BlockedTags,
			KidsTitles: p.KidsTitles, HasPIN: p.HasPIN, CreatedAt: p.Created.Format(time.RFC3339),
			Titles: []exportTitleJSON{},
		}
		wishesOff, err := a.Sessions.Store.WishesOff(ctx, p.ID)
		if err != nil {
			a.Logger.Error("reading a profile's wishing for an export failed", "err", err)
			problem.Send(w, problem.Internal, "")
			return
		}
		settings.WishesOff = wishesOff // the owner's choice for it
		if p.ID != c.Profile.ID && p.Kind != "kids" {
			out.Profiles = append(out.Profiles, settings) // another standard profile's (rule 59)
			continue
		}
		kept, err := a.Sessions.Store.AllPersonal(ctx, p.ID)
		if err != nil {
			a.Logger.Error("reading a profile's titles for an export failed", "err", err)
			problem.Send(w, problem.Internal, "")
			return
		}
		titles := make([]exportTitleJSON, 0, len(kept))
		for _, k := range kept {
			t := exportTitleJSON{Title: k.Title, PositionMs: k.PositionMs, Played: k.Played, PlayCount: k.PlayCount, Favorite: k.Favorite}
			if k.ItemID != "" {
				t.Item = "item_" + k.ItemID
			}
			if !k.LastPlayedAt.IsZero() {
				t.LastPlayedAt = k.LastPlayedAt.UTC().Format(time.RFC3339)
			}
			titles = append(titles, t)
		}
		mods := map[string]any{}
		as := &Caller{Account: c.Account, Session: c.Session, Profile: p, Owner: c.Owner}
		for _, m := range a.Mounts {
			data, ok, err := m.Export(ctx, as)
			if err != nil {
				a.Logger.Error("a module's part of an export failed", "module", m.Name(), "err", err)
				problem.Send(w, problem.Internal, "")
				return
			}
			if ok {
				mods[m.Name()] = data
			}
		}
		dismissed, err := a.Sessions.Store.DismissedSeries(ctx, p.ID)
		if err != nil {
			a.Logger.Error("reading a profile's dismissed series for an export failed", "err", err)
			problem.Send(w, problem.Internal, "")
			return
		}
		chosen, err := a.Sessions.Store.AllTitleTracks(ctx, p.ID)
		if err != nil {
			a.Logger.Error("reading a profile's tracks chosen for an export failed", "err", err)
			problem.Send(w, problem.Internal, "")
			return
		}
		wished, err := a.Sessions.Store.Wishes(ctx, p.ID)
		if err != nil {
			a.Logger.Error("reading a profile's wishlist for an export failed", "err", err)
			problem.Send(w, problem.Internal, "")
			return
		}
		var wishlist []string
		for _, wi := range wished {
			wishlist = append(wishlist, wi.Title)
		}
		came, err := a.Sessions.Store.ProfileArrivals(ctx, p.ID)
		if err != nil {
			a.Logger.Error("reading what came of a profile's wishes for an export failed", "err", err)
			problem.Send(w, problem.Internal, "")
			return
		}
		arrived := map[string]string{}
		for k, at := range came {
			arrived[k] = at.Format(time.RFC3339)
		}
		uninterested, err := a.Sessions.Store.NotInterestedSince(ctx, p.ID)
		if err != nil {
			a.Logger.Error("reading what a profile isn't interested in for an export failed", "err", err)
			problem.Send(w, problem.Internal, "")
			return
		}
		notInterested := map[string]string{}
		for k, at := range uninterested {
			notInterested[k] = at.Format(time.RFC3339)
		}
		events, err := a.Sessions.Store.AllEvents(ctx, p.ID)
		if err != nil {
			a.Logger.Error("reading a profile's playback events for an export failed", "err", err)
			problem.Send(w, problem.Internal, "")
			return
		}
		var playbacks []exportPlaybackJSON
		for _, e := range events {
			pj := exportPlaybackJSON{Title: e.Title, At: e.At.Format(time.RFC3339)}
			if e.ItemID != "" {
				pj.Item = "item_" + e.ItemID
			}
			playbacks = append(playbacks, pj)
		}
		downloaded, err := a.Sessions.Store.DownloadPlays(ctx, p.ID)
		if err != nil {
			a.Logger.Error("reading a profile's downloads for an export failed", "err", err)
			problem.Send(w, problem.Internal, "")
			return
		}
		var downloads []exportDownloadJSON
		for _, d := range downloaded {
			dj := exportDownloadJSON{ID: d.ID, Title: d.Title, VersionID: d.CopyID, ETag: d.ETag,
				Method: d.Method, PlayedAt: d.PlayedAt.Format(time.RFC3339)}
			if d.ItemID != "" {
				dj.Item = "item_" + d.ItemID
			}
			if d.Peer != "" {
				// Its name, as paired now; a pairing since ended, as such.
				dj.PairedServer = "Paired server"
				if name, err := a.Sessions.Store.PeerName(ctx, d.Peer); err == nil && name != "" {
					dj.PairedServer = name
				}
			}
			if !d.LastAt.IsZero() {
				dj.LastReportAt = d.LastAt.Format(time.RFC3339)
			}
			if !d.FinishedAt.IsZero() {
				dj.FinishedAt = d.FinishedAt.Format(time.RFC3339)
			}
			downloads = append(downloads, dj)
		}
		trackChoices := map[string]exportTracksJSON{}
		for k, t := range chosen {
			trackChoices[k] = exportTracksJSON{Audio: t.Audio, Subtitles: t.Subtitles}
		}
		hidden := map[string]string{}
		for k, at := range dismissed {
			hidden[k] = at.Format(time.RFC3339)
		}
		settings.Tracks, settings.Titles, settings.Modules = trackChoices, titles, mods
		settings.OutOfContinue, settings.NotInterested = hidden, notInterested
		settings.Wishlist, settings.WishesArrived, settings.Downloads, settings.Playbacks = wishlist, arrived, downloads, playbacks
		out.Profiles = append(out.Profiles, settings)
	}
	sessions, err := a.Sessions.Store.Sessions(ctx, c.Account.ID)
	if err != nil {
		problem.Send(w, problem.Internal, "")
		return
	}
	for _, s := range sessions {
		active := s.ActiveProfileID
		if active == "" {
			active = c.Owner.ID
		}
		if _, ours := names[active]; !ours {
			continue // another profile's session (rule 74)
		}
		out.Sessions = append(out.Sessions, exportSessionJSON{
			ID: s.ID, Device: s.Device, ProfileName: names[active],
			CreatedAt: s.Created.Format(time.RFC3339), LastActiveAt: s.LastActive.Format(time.RFC3339),
		})
	}
	w.Header().Set("Content-Disposition", `attachment; filename="my-data.json"`)
	writeOK(w, out)
}
