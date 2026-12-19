package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/delivery"
	"github.com/overfin/server/internal/library"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/store"
)

// This server's players on MSFP's media model (Overfin's plan, section
// 4.1): a player chooses a copy of the title's page, its audio and its
// delivery itself, and asks for exactly that with MSFP's play request,
// beside Overfin's own members (the title, the device, why it chose that
// delivery). Overfin plays it through the executor (deliveries.go) or
// refuses it as MSFP Media does; the answer is MSFP Media's playback
// object, with no URL: the player builds them from the ticket, under
// /api/v1/stream/{ticket}/. A play naming the playback it replaces
// (replaces: another track, copy, delivery or quality) counts as it in
// the account's streams and the server's transcodes, and ends it once
// it has started; refused, the old one goes on. A play naming the stream
// its player continues (continues: its ticket, a renewal) is served under
// that ticket when Tickets.Continue allows it, so the player loads on
// from what it has buffered, at the same address.
//
// A play with purpose download (MSFP Media playing 6) is a download for
// the app to keep, the file or a conversion to a size, of this server's
// own copy or of a paired server's (asked of it, peerdownload.go): within
// the account's template's downloads (at once, a day),
// never its streams; a conversion still takes a transcode. Its ticket
// lives 24 hours without the idle limit, in its session for whatever
// profile (rule 45); its reads are paced at the template's speed cap. Its
// playback is kept 30 days (store.DownloadPlay), for the late reports of
// what the profile watches offline (downloads.go).
// A download may name the profile of the session's account it is for
// (profileId, downloadCaller): an app's queue, a second profile's copy
// and the 30-day renewal go on whoever holds the copy.

// maxPlayBody bounds a play request's body.
const maxPlayBody = 16 << 10

// olderPlay are the members only the older body had (capabilities; the
// server chose): a body with one of them comes from a page older than
// this API, made to load again (start).
var olderPlay = []string{"capabilities", "itemId", "audioLanguage", "subtitleTrack", "queue"}

// playMembers are the members of the play request this server's players
// send: MSFP's (Overfin's titleId standing for its title) and Overfin's
// own. Any other is refused.
var playMembers = map[string]bool{"titleId": true, "purpose": true, "versionId": true, "audioTrack": true, "delivery": true,
	"mediaType": true, "transcode": true, "audioRenditions": true, "startPositionMs": true, "maxBitrateKbps": true,
	"replaces": true, "continues": true, "device": true, "reason": true, "profileId": true}

// playJSON is the answer to a play: MSFP's playback object as it is, and
// Overfin's wrapper: what plays, and the episode after it.
type playJSON struct {
	wire.PlayAnswer
	Title *library.TitleSummary `json:"title,omitempty"`
	Next  *library.TitleSummary `json:"next,omitempty"`
}

// start starts a playback from MSFP's play request.
func (pb Playback) start(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxPlayBody+1))
	if err != nil || len(body) > maxPlayBody {
		problem.Send(w, problem.InvalidRequest, "")
		return
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(body, &members); err != nil {
		problem.Send(w, problem.InvalidRequest, "")
		return
	}
	for _, m := range olderPlay {
		if _, ok := members[m]; ok {
			// A page still on an older player (a tab left open over an
			// update): "not signed in" sends it through sign-in, straight
			// back when the session is there, which loads the site again,
			// on the player of this API. Nothing of the older body is read.
			problem.Send(w, problem.NotAuthenticated, "")
			return
		}
	}
	pb.play(w, r, members)
}

// playAsk is a play request as read: MSFP's (its title Overfin's titleId),
// and Overfin's members.
type playAsk struct {
	req     wire.PlayRequest
	titleID string
	device  string
	reason  string
	// continues is the ticket of the stream the player continues (a
	// renewal: the server back, the playback expired), "" for none.
	continues string
	// profileID is the profile of the session's account a download is
	// for (downloadCaller), "" for the session's own.
	profileID string
}

// readPlay reads a play request's members: Overfin's, then MSFP's as
// MSFP reads them (wire.ReadPlay: nulls, tokens, values, bounds), the
// track IDs' forms included. false: malformed (400).
func readPlay(members map[string]json.RawMessage) (playAsk, bool) {
	var a playAsk
	msfpMembers := map[string]json.RawMessage{}
	for name, raw := range members {
		if !playMembers[name] {
			return a, false
		}
		var dst *string
		switch name {
		case "titleId":
			dst = &a.titleID
		case "device":
			dst = &a.device
		case "reason":
			dst = &a.reason
		case "continues":
			dst = &a.continues
		case "profileId":
			dst = &a.profileID
		default:
			msfpMembers[name] = raw
			continue
		}
		var v *string
		if err := json.Unmarshal(raw, &v); err != nil || v == nil {
			return a, false
		}
		*dst = *v
	}
	if a.titleID == "" || (a.device != "" && !deviceRe.MatchString(a.device)) || (a.reason != "" && !playback.KnownReason(a.reason)) ||
		members["profileId"] != nil && !wire.ID(a.profileID) {
		return a, false
	}
	// MSFP's title stands for Overfin's titleId, checked apart.
	msfpMembers["title"] = json.RawMessage(`"movie/tmdb/1"`)
	body, err := json.Marshal(msfpMembers)
	if err != nil {
		return a, false
	}
	// A play or a download; a scan is paired servers' only.
	reader := wire.PlayReader{Playable: func(string) bool { return true }, Purposes: []string{wire.PurposePlay, wire.PurposeDownload}}
	req, err := reader.Read(body)
	download := req.Purpose == wire.PurposeDownload
	if err != nil || !req.TrackIDsOK() || download && a.continues != "" || !download && a.profileID != "" {
		return a, false
	}
	req.Title = ""
	a.req = req
	return a, true
}

// play starts a playback from MSFP's play request.
func (pb Playback) play(w http.ResponseWriter, r *http.Request, members map[string]json.RawMessage) {
	ask, ok := readPlay(members)
	if !ok {
		problem.Send(w, problem.InvalidRequest, "")
		return
	}
	ref, ok := titleRef(ask.titleID)
	if !ok {
		problem.Send(w, problem.InvalidRequest, "")
		return
	}
	l := pb.Library
	var caller *Caller
	if ask.profileID != "" {
		caller = pb.downloadCaller(w, r, ask.profileID)
	} else {
		caller = l.Sessions.Current(w, r)
	}
	if caller == nil {
		return
	}
	p := caller.Profile
	ctx := r.Context()
	download := ask.req.Purpose == wire.PurposeDownload
	if download {
		// No downloads on its template (the default): refused before
		// anything else (MSFP Media playing 2.2, step 2). A download is
		// served from its beginning (section 6).
		if caller.Account.Template.MaxDownloads == 0 {
			problem.Send(w, problem.StreamLimitReached, "")
			return
		}
		ask.req.StartPositionMs = 0
	}
	if !playable(ref) {
		problem.Send(w, problem.NotFound, "")
		return
	}
	t, ok := l.visibleTitleRef(w, ctx, p, ref)
	if !ok {
		return
	}
	copies, err := l.titleCopies(ctx, p, t)
	if err != nil {
		l.storeError(w, err)
		return
	}
	// The copy asked for, else the first, the server's preferred (MSFP
	// playback section 2.6); one the title doesn't have (any more): not
	// found, for the player to read the title again.
	i := slices.IndexFunc(copies, func(c store.IndexedCopy) bool { return c.CopyID == ask.req.VersionID })
	if len(copies) == 0 || ask.req.VersionID != "" && i < 0 {
		// A paired server's copy, or none.
		if download {
			pb.downloadPeerCopy(w, r, caller, t, ask)
			return
		}
		pb.playPeerCopy(w, r, caller, t, ask)
		return
	}
	if i < 0 {
		i = 0
	}
	// A download replaces nothing: it never ends a playback to watch, nor
	// (named for another profile, downloadCaller) that profile's.
	var old *playback.Stream
	if !download {
		old = pb.replaced(caller, ask.req.Replaces)
	}
	c := copies[i]
	titles, err := l.titlesOfItems(ctx, p, []string{c.ItemID})
	if err != nil {
		l.storeError(w, err)
		return
	}
	lim, err := pb.limitsOf(ctx, caller.Account.Template, p.AccountID)
	if err != nil {
		pb.Logger.Error("listing the account's profiles failed", "err", err)
		problem.Send(w, problem.Internal, "")
		return
	}
	device := ask.device
	if device == "" {
		device = deviceName(r.UserAgent())
	}
	kbps := ask.req.BitrateCap(pb.MaxBitrateKbps, 0)
	a := deliveryArgs{lim: lim, device: device, accountID: p.AccountID, profileID: p.ID, sessionID: caller.Session.ID,
		reason: ask.reason, replaces: old}
	// Seek-bar previews (a bonus), under the playback's ticket, not for a
	// download (none are kept with it); the final credits, for when it's
	// watched.
	if !download {
		a.trickplay, a.previews = pb.previewsOf(ctx, c)
	}
	a.creditsMs = pb.credits(ctx, c)
	if download {
		tmpl := caller.Account.Template
		a.lim.MaxDownloads = tmpl.MaxDownloads
		a.download = &downloadArgs{perDay: tmpl.DownloadsPerDay, kbps: cmp.Or(tmpl.DownloadKbps, playback.DefaultDownloadKbps)}
		keys, err := l.Provisioner.Store.TitleKeys(ctx, []string{c.ItemID})
		if err != nil {
			l.storeError(w, err)
			return
		}
		a.download.title = keys[c.ItemID]
	}
	s, ok := pb.openDelivery(w, r, c, delivery.Request{Play: ask.req, CapKbps: kbps, Own: true}, a)
	if !ok {
		return
	}
	if ask.continues != "" && !pb.Tickets.Continue(s, ask.continues, old, time.Now()) {
		// Not that stream's: a new address, the player starts over.
		pb.Logger.Info("a renewal's stream not continued: a new ticket", "playback", s.ID)
	}
	if old != nil {
		// Started: the playback it replaces ends now (MSFP Media playing
		// 2.3), its ticket kept by the new one when it continues it.
		pb.replacedBy(ctx, old, s, ask.continues != "")
	} else if ask.continues != "" {
		// A renewal of a playback the server ended by time (paused too
		// long, idle): one with it, from where the viewer was, not from
		// where the buffer ends.
		if lapsed := pb.Tickets.Lapsed(ask.req.Replaces, p.ID, time.Now()); lapsed != nil && lapsed.AccountID == p.AccountID {
			pb.inherit(ctx, lapsed, s, true)
		}
	}
	d := s.Delivery
	out := playJSON{PlayAnswer: wire.PlayAnswer{ID: s.ID, Ticket: s.Ticket, Protocol: d.Protocol, Method: d.Method(),
		Etag: c.ETag, PositionMs: d.Plan.StartMs, VersionID: c.CopyID, AudioTrack: d.Plan.Audio,
		Subtitles: servedSubtitles(s, c), ProgressSeconds: ProgressSeconds}}
	if kbps > 0 {
		out.MaxBitrateKbps = &kbps
	}
	if len(titles) == 1 {
		out.Title = &titles[0]
		if ref, ok := titleRef(titles[0].ID); ok && ref.Kind == "episode" {
			next, err := l.nextEpisode(ctx, p, ref)
			if err != nil {
				pb.Logger.Warn("finding the next episode failed", "err", err) // a bonus: playback goes on
			}
			out.Next = next
		}
	}
	pb.Tickets.SetView(s, out)
	pb.Tickets.Describe(s, describe(out.Title))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeOK(w, out)
}

// downloadCaller is the caller of a download for profile id of the
// session's account (profileId), not the session's own: an app's queue,
// a second profile's copy and the 30-day renewal go on whoever holds the
// copy, whatever profile the app's session is on, or none. The download
// is then that profile's in everything: what it may see (rules 41, 42),
// its records, its title's language; the template's downloads are the
// account's. What switching to it would ask is not skipped: a kids
// profile, or a session in kids mode, names only its own profile (rule
// 31; another of the account answers kids-mode); a profile with a PIN
// other than the session's own answers pin-required (rule 32): both for
// the app to try again once that profile is on. A profile not of the
// account is not found. nil once answered.
func (pb Playback) downloadCaller(w http.ResponseWriter, r *http.Request, id string) *Caller {
	l := pb.Library
	c := l.Sessions.CurrentAccount(w, r)
	if c == nil {
		return nil
	}
	ctx := r.Context()
	if c.Profile == nil || c.Profile.ID != id {
		var pr *store.Profile
		if id == c.Owner.ID {
			pr = c.Owner
		} else {
			var err error
			pr, err = l.Provisioner.Store.Profile(ctx, c.Account.ID, id)
			switch {
			case errors.Is(err, store.ErrNotFound):
				problem.Send(w, problem.NotFound, "")
				return nil
			case err != nil:
				l.storeError(w, err)
				return nil
			}
		}
		if c.Session.LoginKids || c.Profile != nil && c.Profile.Kind == "kids" {
			problem.Send(w, problem.KidsMode, "")
			return nil
		}
		if pr.HasPIN {
			problem.Send(w, problem.PINRequired, "")
			return nil
		}
		c.Profile = pr
	}
	c.Profile.TextLanguage, _ = l.Sessions.Store.LanguageOf(ctx, c.Account)
	return c
}

// playPeerCopy plays a paired server's copy of t: the one the request
// names, else the first (when this server has none). Not found when the
// title has no such copy (any more): the player reads it again.
func (pb Playback) playPeerCopy(w http.ResponseWriter, r *http.Request, caller *Caller, t *store.TitleInfo, ask playAsk) {
	l, ctx, p := pb.Library, r.Context(), caller.Profile
	theirs, err := l.peerCopies(ctx, p, t)
	if err != nil {
		l.storeError(w, err)
		return
	}
	i := slices.IndexFunc(theirs, func(pc peerCopy) bool { return pc.ID == ask.req.VersionID })
	if ask.req.VersionID == "" && len(theirs) > 0 {
		i = 0
	}
	if i < 0 {
		problem.Send(w, problem.NotFound, "")
		return
	}
	pc := theirs[i]
	s, got, ok := pb.playRemote(w, r, caller, remotePlay{copy: pc, req: ask.req, key: t.Ref.Key(), device: ask.device, reason: ask.reason,
		replaces: pb.replaced(caller, ask.req.Replaces)})
	if !ok {
		return
	}
	out := playJSON{PlayAnswer: wire.PlayAnswer{ID: s.ID, Ticket: s.Ticket, Protocol: got.Protocol, Method: got.Method,
		Etag: got.Etag, PositionMs: got.PositionMs, VersionID: pc.ID, AudioTrack: got.AudioTrack,
		AudioRenditions: got.AudioRenditions, Subtitles: got.Subtitles, ReadTitleAgain: got.CopyChanged,
		ProgressSeconds: ProgressSeconds}}
	if got.MaxBitrateKbps > 0 {
		kbps := got.MaxBitrateKbps
		out.MaxBitrateKbps = &kbps
	}
	if titles, err := l.titleSummaries(ctx, p, []string{t.Ref.Key()}); err == nil && len(titles) == 1 {
		out.Title = &titles[0]
		if t.Ref.Kind == "episode" {
			if next, err := l.nextEpisode(ctx, p, t.Ref); err == nil {
				out.Next = next
			}
		}
	}
	pb.Tickets.SetView(s, out)
	pb.Tickets.Describe(s, describe(out.Title))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeOK(w, out)
}

// replaced is the caller's live playback a play's replaces names (MSFP
// Media playing 2.3): its profile's, this server's own players', never a
// download; nil for none, and for an ID that names no such playback
// (ignored, as if absent: nothing is told of others' playbacks).
func (pb Playback) replaced(caller *Caller, id string) *playback.Stream {
	if id == "" || !playIDRe.MatchString(id) {
		return nil
	}
	s, ended, ok := pb.Tickets.ByID(id, caller.Profile.ID, time.Now())
	if !ok || ended != nil || s.AccountID != caller.Profile.AccountID || s.Download() {
		// A download is never replaced (rule 49): named, it's ignored.
		return nil
	}
	return s
}

// limitsOf are the limits a playback of an account starts under: its
// template's streams (one reserved for each profile, when it says so),
// the operator's transcodes.
func (pb Playback) limitsOf(ctx context.Context, tmpl store.Template, accountID string) (playback.Limits, error) {
	lim := playback.Limits{MaxStreams: tmpl.MaxStreams, RefuseOverLimit: pb.RefuseOverLimit, MaxTranscodes: pb.MaxTranscodes}
	if lim.MaxStreams > 0 && tmpl.ReserveStreams {
		profiles, err := pb.Library.Provisioner.Store.Profiles(ctx, accountID)
		if err != nil {
			return lim, err
		}
		lim.Reserve, lim.Profiles = true, len(profiles)
	}
	return lim, nil
}

// servedSubtitles are the copy's subtitle tracks served apart (MSFP video
// section 5.3): text as WebVTT, PGS as pictures; ASS as its text only,
// for now (no styled rendering, no fonts); DVD and DVB pictures not
// apart (rule 17). A track Overfin can't read (delivery.Readable) isn't
// served.
func servedSubtitles(s *playback.Stream, c store.IndexedCopy) []wire.ServedSubtitle {
	var out []wire.ServedSubtitle
	for _, t := range c.Facts.SubtitleTracks {
		n, ok := wire.TrackID(t.ID, 's')
		if !ok {
			continue
		}
		if how := s.Subtitle(n); how.Apart() {
			how.ASS = false // its text only, to this server's players
			out = append(out, how.Entry(t.ID))
		}
		if len(out) == wire.MaxServedSubtitles {
			break
		}
	}
	return out
}

// previewsOf are a copy's seek-bar previews when Overfin made some for
// its file: their layout and the fingerprint they're kept by; nil and ""
// otherwise.
func (pb Playback) previewsOf(ctx context.Context, c store.IndexedCopy) (*wire.PreviewLayout, string) {
	if c.PreviewLayout == nil {
		return nil, ""
	}
	fp, set, ok := pb.Library.Previews.ForVersion(ctx, c.ItemID, c.SourceID)
	if !ok {
		return nil, ""
	}
	tp := &wire.PreviewLayout{TileWidth: set.Width, TileHeight: set.Height, Columns: set.Columns, Rows: set.Rows,
		TileCount: set.Count, IntervalMs: set.IntervalMs}
	if tp.SheetCount() == 0 {
		return nil, ""
	}
	return tp, fp
}

// credits is where a copy's final credits start: its last outro, when it
// starts in the second half; 0 otherwise (a bonus: 0 when reading fails).
func (pb Playback) credits(ctx context.Context, c store.IndexedCopy) int64 {
	segs, err := pb.Library.Provisioner.Store.CopySegments(ctx, c.ItemID, c.SourceID)
	if err != nil {
		pb.Logger.Warn("reading a copy's skip markers failed", "err", err)
		return 0
	}
	var at int64
	for _, sg := range segs {
		if sg.Kind == "outro" && sg.StartMs > at {
			at = sg.StartMs
		}
	}
	if d := c.Facts.DurationMs; at*2 < d || at >= d {
		return 0
	}
	return at
}

// startPreviews gives a copy's seek-bar previews before it plays (MSFP
// video section 5.6): a ticket its sheets are fetched under
// (/api/v1/stream/{ticket}/trickplay/{sheet}), for ten minutes, in this
// session and for this profile only, and the copy's etag. Not found when
// the profile may not see the copy, or it has no previews Overfin made.
func (pb Playback) startPreviews(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TitleID   string `json:"titleId"`
		VersionID string `json:"versionId"`
	}
	if !decode(r, &req) || !wire.ID(req.VersionID) {
		problem.Send(w, problem.InvalidRequest, "")
		return
	}
	ref, ok := titleRef(req.TitleID)
	if !ok {
		problem.Send(w, problem.InvalidRequest, "")
		return
	}
	l := pb.Library
	caller := l.Sessions.Current(w, r)
	if caller == nil {
		return
	}
	p := caller.Profile
	ctx := r.Context()
	if !playable(ref) {
		problem.Send(w, problem.NotFound, "")
		return
	}
	t, ok := l.visibleTitleRef(w, ctx, p, ref)
	if !ok {
		return
	}
	copies, err := l.titleCopies(ctx, p, t)
	if err != nil {
		l.storeError(w, err)
		return
	}
	i := slices.IndexFunc(copies, func(c store.IndexedCopy) bool { return c.CopyID == req.VersionID })
	if i < 0 {
		pb.startPeerPreviews(w, r, caller, t, req.VersionID)
		return
	}
	c := copies[i]
	tp, fp := pb.previewsOf(ctx, c)
	if tp == nil {
		problem.Send(w, problem.NotFound, "")
		return
	}
	ticket, err := pb.Tickets.IssuePreviews(playback.PreviewTicket{SessionID: caller.Session.ID, ProfileID: p.ID,
		Previews: fp, Trickplay: *tp}, time.Now())
	if errors.Is(err, playback.ErrTooManyPreviews) {
		problem.Send(w, problem.RateLimited, "")
		return
	}
	writeOK(w, wire.PreviewsAnswer{Ticket: ticket, ETag: c.ETag})
}

// startPeerPreviews gives a paired server's copy's seek-bar previews
// before it plays, as startPreviews does this server's: a ticket of this
// server's, its sheets fetched from the paired server when asked
// (Engine.PreviewSheet: never ahead, never for a whole library), kept by
// the copy's etag and layout. Not found for a copy without previews.
func (pb Playback) startPeerPreviews(w http.ResponseWriter, r *http.Request, caller *Caller, t *store.TitleInfo, versionID string) {
	theirs, err := pb.Library.peerCopies(r.Context(), caller.Profile, t)
	if err != nil {
		pb.Library.storeError(w, err)
		return
	}
	i := slices.IndexFunc(theirs, func(pc peerCopy) bool { return pc.ID == versionID })
	if i < 0 || theirs[i].Copy.PreviewLayout == nil || pb.engine() == nil {
		problem.Send(w, problem.NotFound, "")
		return
	}
	pc := theirs[i]
	tp := *pc.Copy.PreviewLayout
	if tp.SheetCount() == 0 {
		problem.Send(w, problem.NotFound, "")
		return
	}
	ticket, err := pb.Tickets.IssuePreviews(playback.PreviewTicket{SessionID: caller.Session.ID, ProfileID: caller.Profile.ID,
		Trickplay: tp, Peer: pc.Source.Peer, Key: pc.Source.Key, Version: pc.Copy.ID, Etag: pc.Copy.ETag}, time.Now())
	if errors.Is(err, playback.ErrTooManyPreviews) {
		problem.Send(w, problem.RateLimited, "")
		return
	}
	writeOK(w, wire.PreviewsAnswer{Ticket: ticket, ETag: pc.Copy.ETag})
}

// servePeerSheet serves a sheet of a paired server's copy's previews
// under a previews ticket: fetched from it by the engine (checked and
// re-encoded there, in an image worker: images.Sheets), kept as it is by
// the copy's etag and layout.
func (pb Playback) servePeerSheet(w http.ResponseWriter, r *http.Request, pt playback.PreviewTicket, sheet string) {
	n, ok := sheetNumber(&pt.Trickplay, sheet)
	eng := pb.engine()
	if !ok || eng == nil {
		problem.Send(w, problem.NotFound, "")
		return
	}
	tp := pt.Trickplay
	key := fmt.Sprintf("peer-previews/%s/%s/%dx%d-%dx%d-%d-%d/%d", pt.Peer, pt.Etag, tp.TileWidth, tp.TileHeight, tp.Columns, tp.Rows,
		tp.IntervalMs, tp.TileCount, n)
	data, err := pb.Library.Images.Remembered(r.Context(), key, func(ctx context.Context) ([]byte, error) {
		return eng.PreviewSheet(ctx, pt.Peer, pt.Key, pt.Version, n)
	})
	if err != nil {
		if r.Context().Err() == nil {
			pb.Logger.Info("a paired server's preview sheet failed", "peer", pt.Peer, "err", err)
		}
		problem.Send(w, problem.NotFound, "")
		return
	}
	writeSheet(w, data)
}
