package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/delivery"
	"github.com/overfin/server/internal/lang"
	"github.com/overfin/server/internal/library"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/routes"
	"github.com/overfin/server/internal/store"
)

// Playback starts, follows, ends and restores playbacks.
type Playback struct {
	Library        Library // for the active profile and the library's data
	Tickets        *playback.Tickets
	MaxBitrateKbps int // the operator's cap; 0 means none
	// MaxTranscodes in total; 0 means no limit. Streams per account come
	// from the account's template.
	MaxTranscodes int
	// RefuseOverLimit refuses a stream over the account's limit instead of
	// replacing its oldest.
	RefuseOverLimit bool
	// PeerTranscodeReserve is how many transcodes paired servers can never
	// take; Engine, federation now, the MSFP engine (nil without it).
	PeerTranscodeReserve int
	Engine               func() *msfp.Engine
	// Delivery carries out plays of the copy index's copies (package
	// delivery): the file from disk, or a remux or a transcode by the
	// Maker (ffmpeg). nil without it.
	Delivery *delivery.Executor
	Logger   *slog.Logger
}

func (Playback) Name() string { return "playback" }

func (pb Playback) Register(r *routes.Registrar) error {
	for pattern, h := range map[string]http.HandlerFunc{
		"POST /api/v1/playback":               pb.start,
		"POST /api/v1/previews":               pb.startPreviews,
		"GET /api/v1/playback/current":        pb.current,
		"GET /api/v1/playback/{id}":           pb.get,
		"POST /api/v1/playback/{id}/progress": pb.progress,
		"POST /api/v1/playback/{id}/stop":     pb.stop,
		"PUT /api/v1/me/subtitles":            pb.setSubtitles,
		"PUT /api/v1/playback/{id}/tracks":    pb.chooseTracks,
	} {
		if err := r.HandleFunc(pattern, h); err != nil {
			return err
		}
	}
	return nil
}

// ProgressSeconds is how often this server's own players report a
// playback's progress, its play answer's progressSeconds (MSFP Media
// playing 2.3 and 3): the language's default.
const ProgressSeconds = wire.DefaultProgressSeconds

// IdleTimeout ends a playback with neither progress reports nor stream
// requests for this long: the idle limit of MSFP Media playing 3, twice
// ProgressSeconds, for this server's own players as the engine ends its
// peers': a player gone silent (a tab closed, the connection lost). The
// site's player reports while paused too, so a pause keeps the playback
// (and the buffer it has) until the registry's pause limit
// (playback.DefaultPauseLimit); a resume after it starts a new one.
var IdleTimeout = wire.IdleLimit(ProgressSeconds)

// RunJanitor ends idle playbacks, and their transcodes, until ctx is done:
// an abandoned transcode is stopped here (rule 50). current
// is the Playback in use now (settings reloads make a new one), whole: an
// abandoned playback's position is kept like any other's.
func RunJanitor(ctx context.Context, current func() Playback) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			pb := current()
			pb.EndIdle(now)
			pb.PingDeliveries(now)
		}
	}
}

// EndIdle ends the playbacks idle at now.
func (pb Playback) EndIdle(now time.Time) {
	for _, s := range pb.Tickets.Idle(now, IdleTimeout) {
		pb.end(s, "expired", "")
	}
}

// PingDeliveries keeps the Maker's deliveries of live playbacks alive
// (its watchdog stops one after two minutes without a segment read or a
// ping: a paused player reads nothing); a delivery gone there ends its
// playback here.
func (pb Playback) PingDeliveries(now time.Time) {
	if pb.Delivery == nil {
		return
	}
	for _, s := range pb.Tickets.Where(func(s *playback.Stream) bool { return s.Delivery != nil && s.Delivery.ID != "" }) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			err := pb.Delivery.Ping(ctx, s.Delivery)
			switch {
			case errors.Is(err, delivery.ErrGone):
				pb.Logger.Info("a playback's delivery ended at the Maker: the playback ends", "playback", s.ID)
				pb.end(s, "expired", "")
			case err != nil:
				pb.Logger.Warn("could not ping a playback's delivery", "playback", s.ID, "err", err)
			}
		}()
	}
}

// end stops a playback once: it is forgotten at once, and stopped in the
// background, its transcode included.
func (pb Playback) end(s *playback.Stream, reason, by string) {
	if pb.Tickets.Remove(s, reason, by, time.Now()) {
		pb.stopped(s, reason)
	}
}

// replacedBy ends old, which s replaces. Of the same title, the two count
// as one playback: s, starting past the watched mark (a switch of track,
// quality, version or delivery just past it, before old's next report),
// would count as a restart, and old, ended at its last report below the
// mark, isn't watched either. So s starts where old did, unless old, ended
// past the mark, counts itself. Ended first, old's place can't move
// meanwhile. renewed: s continues old's stream, from where the buffer
// ends, ahead of the viewer (Tickets.Inherit).
func (pb Playback) replacedBy(ctx context.Context, old, s *playback.Stream, renewed bool) {
	pb.end(old, "replaced", "")
	pb.inherit(ctx, old, s, renewed)
}

// inherit makes s one playback with from, ended, when both are of the same
// title: its versions here (one item's, or two items' of that title) and
// on paired servers alike, by its key. Each has its own length and mark;
// positions are times in all (Tickets.Inherit).
func (pb Playback) inherit(ctx context.Context, from, s *playback.Stream, renewed bool) {
	// The playback has begun: a client leaving now doesn't make the two
	// unlike titles.
	ctx = context.WithoutCancel(ctx)
	a, b := pb.titleKey(ctx, from), pb.titleKey(ctx, s)
	if a == "" || a != b {
		return
	}
	if watched, ok := watchedMs(from); ok {
		pb.Tickets.Inherit(s, from, watched*10_000, renewed)
	}
}

// titleKey is the title a playback plays, by its key; "" when unknown.
func (pb Playback) titleKey(ctx context.Context, s *playback.Stream) string {
	if s.Remote != nil {
		return s.Remote.Key
	}
	if s.ItemID == "" || pb.Library.Provisioner == nil {
		return ""
	}
	keys, err := pb.Library.Provisioner.Store.TitleKeys(ctx, []string{s.ItemID})
	if err != nil {
		pb.Logger.Warn("reading a playback's title failed", "err", err)
		return ""
	}
	return keys[s.ItemID]
}

// stopped ends a playback just removed for reason (as Tickets.Remove has
// it): where the profile stopped is kept, and its transcode stopped.
func (pb Playback) stopped(s *playback.Stream, reason string) {
	snap := pb.Tickets.Snapshot(s)
	if rm := s.Remote; rm != nil {
		// Where the profile is, kept here; the playback ends there (the
		// engine sends stop, again when it doesn't answer), unless it is
		// over there already, or a play there replaced it (Replaced: the
		// paired server ended it, or the engine stopped it first). A
		// download records nothing as it ends (downloads.go).
		eng := pb.engine()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if !s.Download() {
				s.Recording.Lock()
				pb.record(ctx, s, snap.PositionTicks/10_000, true)
				pb.streamEvent(ctx, s)
				s.Recording.Unlock()
			}
			if eng != nil && !rm.Replaced.Load() {
				eng.Stop(ctx, rm.ID(), snap.PositionTicks/10_000)
			}
		}()
		return
	}
	if peerTicket(s) {
		// A paired server's playback here, ended on this side (idle, the
		// operator, a playback taking its place): the engine ends its
		// side, its ticket refused from then on, and tells why.
		if eng := pb.engine(); eng != nil {
			for _, v := range eng.Playbacks() {
				if v.Handle == s.ID {
					eng.StopPlayback(v.ID, hostEnding(reason))
				}
			}
		}
	}
	if s.Delivery != nil {
		// The executor's: its delivery is stopped at its Maker (a file
		// has nothing to stop). A download records nothing as it ends:
		// what the profile watched comes in its reports (downloads.go).
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if !s.Download() {
				s.Recording.Lock()
				pb.record(ctx, s, snap.PositionTicks/10_000, true)
				pb.streamEvent(ctx, s)
				s.Recording.Unlock()
			}
			if pb.Delivery != nil {
				if err := pb.Delivery.Stop(ctx, s.Delivery); err != nil {
					pb.Logger.Warn("could not stop a playback's delivery", "playback", s.ID, "err", err)
				}
			}
		}()
		return
	}
}

// hostEnding is how a paired server's playback ended here, by this
// server's rules, in MSFP's words (playback section 6.3): idle is
// expiry; anything else, the operator's doing.
func hostEnding(reason string) msfp.EndReason {
	if reason == "expired" {
		return msfp.EndExpired
	}
	return msfp.EndOperator
}

// EndByAdmin ends a playback from the control panel's live view; its
// player is told an administrator stopped it. False when it had already
// ended.
// EndWhere stops the playbacks match keeps: those of a session that
// ended, or of a profile whose access changed (it starts again under the
// new limits, or not at all).
func (pb Playback) EndWhere(match func(*playback.Stream) bool) {
	for _, s := range pb.Tickets.Where(match) {
		pb.end(s, "stopped", "")
	}
}

// EndOf stops an account's playbacks, or only one session's of it; never a
// paired server's viewers'.
func (pb Playback) EndOf(accountID, sessionID string) {
	pb.EndWhere(func(s *playback.Stream) bool {
		return s.AccountID == accountID && (sessionID == "" || s.SessionID == sessionID)
	})
}

func (pb Playback) EndByAdmin(id string) bool {
	s, ok := pb.Tickets.Find(id, time.Now())
	if !ok || !pb.Tickets.Remove(s, playback.EndedByAdmin, "", time.Now()) {
		return false
	}
	pb.stopped(s, playback.EndedByAdmin)
	return true
}

// describe puts what plays in words for the live view: a film's name and
// year, or an episode's series, number and name.
func describe(t *library.TitleSummary) string {
	if t == nil {
		return ""
	}
	name := t.Name
	if t.Kind == "episode" && t.Series != nil {
		num := ""
		if t.SeasonNumber != nil && t.EpisodeNumber != nil {
			num = fmt.Sprintf("S%d E%d · ", *t.SeasonNumber, *t.EpisodeNumber)
		}
		return t.Series.Name + " · " + num + name
	}
	if t.Year > 0 {
		name += fmt.Sprintf(" (%d)", t.Year)
	}
	return name
}

// ---- Progress, stop, restore ---------------------------------------------------

var playIDRe = regexp.MustCompile(`^play_[a-z2-7]{26}$`)

// find returns the caller's playback, or writes the right answer: 404, or
// 410 with the reason it ended.
func (pb Playback) find(w http.ResponseWriter, r *http.Request) *playback.Stream {
	id := r.PathValue("id")
	if !playIDRe.MatchString(id) {
		problem.Send(w, problem.NotFound, "")
		return nil
	}
	p := pb.Library.active(w, r)
	if p == nil {
		return nil
	}
	return pb.findOf(w, p, id)
}

// findOf is find for profile p's playback id, of a playback ID's form.
func (pb Playback) findOf(w http.ResponseWriter, p *store.Profile, id string) *playback.Stream {
	s, ended, ok := pb.Tickets.ByID(id, p.ID, time.Now())
	switch {
	case !ok:
		problem.Send(w, problem.NotFound, "")
	case ended != nil:
		sendEnded(w, ended)
	default:
		return s
	}
	return nil
}

func sendEnded(w http.ResponseWriter, e *playback.Ended) {
	switch e.Reason {
	case "taken-over":
		prob := problem.New(problem.PlaybackTakenOver, "")
		prob.TakenOverBy = e.By
		problem.Write(w, prob)
	case "expired":
		problem.Send(w, problem.PlaybackExpired, "")
	case playback.EndedByAdmin:
		problem.Send(w, problem.PlaybackEndedByAdmin, "")
	default:
		problem.Send(w, problem.PlaybackStopped, "")
	}
}

// reporter is who sends a report on playback id: the account's session,
// on a profile or none (a download's reports need none); nil once
// answered (404 for an ID not of a playback's form).
func (pb Playback) reporter(w http.ResponseWriter, r *http.Request) *Caller {
	if !playIDRe.MatchString(r.PathValue("id")) {
		problem.Send(w, problem.NotFound, "")
		return nil
	}
	return pb.Library.Sessions.CurrentAccount(w, r)
}

// progress keeps where a playback is, and whether it's paused. A
// download's reports (downloads.go) come first; at, on any other
// playback, is read and bounded, the report counting as now: it is live.
func (pb Playback) progress(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	req, ok := readReport(r, now)
	if !ok {
		problem.Send(w, problem.InvalidRequest, "")
		return
	}
	c := pb.reporter(w, r)
	if c == nil || pb.downloadReport(w, r, c, wire.CallProgress, req, now) {
		return
	}
	if c.Profile == nil {
		// No playback but a download's is reported on with no profile (an
		// app on its profile picker): one past its 30 days, forgotten, is
		// unknown as any other.
		problem.Send(w, problem.NotFound, "")
		return
	}
	id := r.PathValue("id")
	s := pb.findOf(w, c.Profile, id)
	if s == nil {
		return
	}
	positionMs := req.position()
	if !pb.Tickets.Progress(s, positionMs*10_000, req.Paused, time.Now()) {
		// Stopped since it was found: answered as ended, its place kept
		// as the stop left it.
		if pb.findOf(w, c.Profile, id) != nil {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	pb.progressed(r.Context(), s, positionMs)
	if rm := s.Remote; rm != nil {
		// Played on a paired server: its stream's use keeps it alive
		// there; the engine tells it where the viewer is, now and then,
		// and pauses at once.
		if eng := pb.engine(); eng != nil {
			eng.Progress(rm.ID(), positionMs, req.Paused)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// What the executor's delivery makes was checked when it started.
	w.WriteHeader(http.StatusNoContent)
}

// progressed keeps where a progress report says the profile is, unless
// the playback stopped meanwhile: the stop's write, past this report,
// wins (a finished title stays out of Continue Watching).
func (pb Playback) progressed(ctx context.Context, s *playback.Stream, positionMs int64) {
	s.Recording.Lock()
	defer s.Recording.Unlock()
	if pb.Tickets.Current(s) {
		pb.record(ctx, s, positionMs, false)
		pb.streamEvent(ctx, s)
	}
}

// stop is safe to call more than once: a playback already ended, or unknown,
// is simply already stopped. A download's (downloads.go) comes first.
func (pb Playback) stop(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	req, ok := readReport(r, now)
	if !ok || !playIDRe.MatchString(r.PathValue("id")) {
		problem.Send(w, problem.InvalidRequest, "")
		return
	}
	c := pb.reporter(w, r)
	if c == nil || pb.downloadReport(w, r, c, wire.CallStop, req, now) {
		return
	}
	if c.Profile == nil {
		// Unknown with no profile (a download's past its 30 days, from an
		// app on its profile picker): already stopped.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s, ended, ok := pb.Tickets.ByID(r.PathValue("id"), c.Profile.ID, time.Now()); ok && ended == nil {
		// Watched by where it stopped alone: past the copy's credits, or
		// most of it (D9).
		if pb.Tickets.StopAt(s, req.position()*10_000, "stopped", "", time.Now()) {
			pb.stopped(s, "stopped")
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (pb Playback) get(w http.ResponseWriter, r *http.Request) {
	if s := pb.find(w, r); s != nil {
		pb.writeView(w, s)
	}
}

// current restores this session's latest playback by the active profile, at
// its last reported position, after a reload. Another profile's playback on
// the same device stays private (rule 73).
func (pb Playback) current(w http.ResponseWriter, r *http.Request) {
	c := pb.Library.Sessions.Current(w, r)
	if c == nil {
		return
	}
	s, ok := pb.Tickets.Latest(c.Session.ID, c.Profile.ID, time.Now())
	if !ok {
		problem.Send(w, problem.NotFound, "")
		return
	}
	pb.writeView(w, s)
}

func (pb Playback) writeView(w http.ResponseWriter, s *playback.Stream) {
	position := pb.Tickets.Snapshot(s).PositionTicks / 10_000
	switch view := pb.Tickets.ViewOf(s).(type) {
	case playJSON:
		view.PositionMs = position
		writeOK(w, view)
	default:
		problem.Send(w, problem.Internal, "")
	}
}

var (
	deviceRe = regexp.MustCompile(`^[\x20-\x7e]{1,64}$`)
)

// Bounds on what a browser says of a playback: positions within a hundred
// days (ticks are milliseconds × 10,000 in an int64), bitrates within
// 10 Gb/s, so no multiplication overflows.
const (
	maxPositionMs = 100 * 24 * 3600 * 1000
	maxKbps       = 10_000_000
)

// sheetNumber reads a sheet's number as MSFP's route has it (media
// section 1), within tp's sheets.
func sheetNumber(tp *wire.PreviewLayout, sheet string) (int, bool) {
	p, ok := msfp.ParseMediaPath("trickplay/" + sheet)
	if !ok || tp == nil || p.Sheet >= tp.SheetCount() {
		return 0, false
	}
	return p.Sheet, true
}

// serveSheet serves sheet of a playback of this server's copy, its
// access checked by the caller.
func (pb Playback) serveSheet(w http.ResponseWriter, r *http.Request, s *playback.Stream, sheet string) {
	pb.serveKeptSheet(w, r, s.Previews, s.Trickplay, sheet)
}

// serveKeptSheet serves sheet of the previews Overfin made, kept by the
// fingerprint fp, of the layout tp: a previews ticket's.
func (pb Playback) serveKeptSheet(w http.ResponseWriter, r *http.Request, fp string, tp *wire.PreviewLayout, sheet string) {
	n, ok := sheetNumber(tp, sheet)
	if !ok || fp == "" || pb.Library.Previews == nil {
		problem.Send(w, problem.NotFound, "")
		return
	}
	l := pb.Library
	data, err := l.Images.Fetched(r.Context(), fmt.Sprintf("previews/%s/%d", fp, n),
		func(context.Context) ([]byte, error) { return l.Previews.Store.Sheet(fp, n) })
	if err != nil {
		if r.Context().Err() == nil {
			pb.Logger.Warn("a seek-bar preview sheet failed", "err", err)
		}
		problem.Send(w, problem.NotFound, "")
		return
	}
	writeSheet(w, data)
}

func writeSheet(w http.ResponseWriter, data []byte) {
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Write(data)
}

// setSubtitles sets the subtitles the active profile prefers: a language
// ("" for none), its next playbacks start with, when the video has it and
// nothing else was chosen for the title.
func (pb Playback) setSubtitles(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Language string `json:"language"`
	}
	if !decode(r, &req) || (req.Language != "" && lang.Tag(req.Language) == "") {
		problem.Send(w, problem.InvalidRequest, "")
		return
	}
	l := pb.Library
	p := l.active(w, r)
	if p == nil {
		return
	}
	if err := l.Provisioner.Store.SetSubtitleLanguage(r.Context(), p.AccountID, p.ID, lang.Tag(req.Language)); err != nil {
		l.storeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// wishesFor is trackWishes by the title's key (a film's or a series'; ""
// when unknown).
func (l Library) wishesFor(ctx context.Context, p *store.Profile, key, siteLanguage string) (audio, subtitles string) {
	audio, subtitles = p.AudioLanguage, p.SubtitleLanguage
	st := l.Provisioner.Store
	if key != "" {
		chosen, err := st.TitleTracks(ctx, p.ID, key)
		if err != nil {
			l.Logger.Warn("reading a title's tracks chosen failed", "err", err)
		}
		if chosen.Audio != "" {
			audio = chosen.Audio
		}
		if chosen.Subtitles != nil {
			subtitles = *chosen.Subtitles
		}
	}
	switch audio {
	case "":
		audio = siteLanguage
	case "original":
		audio = ""
		if key != "" {
			if infos, err := st.TitleInfos(ctx, []string{key}, today(), ""); err == nil && infos[key] != nil {
				audio = infos[key].Details.Language
			}
		}
	}
	return audio, subtitles
}

// trackKey is the title whose tracks a playback of an item chooses: a
// film's, an item's, an episode's series'; "" when the item has none yet.
func (l Library) trackKey(ctx context.Context, item string) (string, error) {
	keys, err := l.Provisioner.Store.TitleKeys(ctx, []string{item})
	if err != nil {
		return "", err
	}
	ref, ok := store.ParseTitleKey(keys[item])
	if !ok {
		return "", nil
	}
	return tracksKey(ref), nil
}

// tracksKey is the title key the tracks chosen for a title are kept
// under: an episode's (or a season's) are its series', so the next
// episode starts with them; any other title's, its own.
func tracksKey(ref store.TitleRef) string {
	if ref.Kind == "episode" || ref.Kind == "season" {
		ref = ref.Series()
	}
	return ref.Key()
}

// chooseTracks keeps the audio or the subtitles chosen while watching, by
// their language, for the playback's title: its next playbacks start with
// them, on any device, over the profile's preferences. subtitleTrack ""
// is none. A track without a known language changes nothing kept.
func (pb Playback) chooseTracks(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AudioTrack    *string `json:"audioTrack"`
		SubtitleTrack *string `json:"subtitleTrack"`
	}
	if !decode(r, &req) || (req.AudioTrack == nil && req.SubtitleTrack == nil) {
		problem.Send(w, problem.InvalidRequest, "")
		return
	}
	if req.AudioTrack != nil {
		if _, ok := wire.TrackID(*req.AudioTrack, 'a'); !ok {
			problem.Send(w, problem.InvalidRequest, "")
			return
		}
	}
	if req.SubtitleTrack != nil && *req.SubtitleTrack != "" {
		if _, ok := wire.TrackID(*req.SubtitleTrack, 's'); !ok {
			problem.Send(w, problem.InvalidRequest, "")
			return
		}
	}
	// A download's (downloads.go) comes first.
	c := pb.reporter(w, r)
	if c == nil || pb.downloadTracks(w, r, c, req.AudioTrack, req.SubtitleTrack) {
		return
	}
	s := pb.find(w, r)
	if s == nil {
		return
	}
	ctx := r.Context()
	l := pb.Library
	if s.Remote != nil {
		pb.chooseRemoteTracks(w, r, s, req.AudioTrack, req.SubtitleTrack)
		return
	}
	key, err := l.trackKey(ctx, s.ItemID)
	if err != nil {
		l.storeError(w, err)
		return
	}
	if key == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if d := s.Delivery; d != nil {
		// The copy's tracks, by their IDs.
		if err := pb.keepCopyTracks(ctx, s.ProfileID, key, d.Plan.Copy.Facts, req.AudioTrack, req.SubtitleTrack); err != nil {
			l.storeError(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// keepCopyTracks keeps, for profile's title key, the language of the
// audio (the film's own sound only) or of the subtitles chosen (none for
// ""; a forced track changes nothing), by the copy's track IDs.
func (pb Playback) keepCopyTracks(ctx context.Context, profile, key string, copy wire.Copy, audio, subtitle *string) error {
	st := pb.Library.Provisioner.Store
	if audio != nil {
		for _, t := range copy.AudioTracks {
			if t.ID == *audio && t.Language != "" && t.Role == "" {
				if err := st.SetTitleAudio(ctx, profile, key, t.Language); err != nil {
					return err
				}
			}
		}
	}
	switch {
	case subtitle == nil:
	case *subtitle == "":
		return st.SetTitleSubtitles(ctx, profile, key, "")
	default:
		for _, t := range copy.SubtitleTracks {
			if t.ID == *subtitle && t.Language != "" && !t.Forced {
				return st.SetTitleSubtitles(ctx, profile, key, t.Language)
			}
		}
	}
	return nil
}
