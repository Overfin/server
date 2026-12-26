package playback

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/delivery"
	"github.com/overfin/server/internal/ids"
)

// Stream is one active playback, as Overfin keeps it. Playback state is
// short-lived and only kept in memory (rule 58).
type Stream struct {
	// Recording is held while where the profile is in the title is
	// written: a progress report's write and the stop's come in order.
	Recording sync.Mutex

	ID            string // play_…, the playback's public ID
	Ticket        string // secret, in stream URLs only
	AccountID     string
	ProfileID     string
	SessionID     string // the browser session that started it (rule 45)
	Device        string // a readable name, shown when another device takes over
	ItemID        string // the index's IDs
	SourceID      string
	PlaySessionID string
	// Delivery is what the executor makes of the copy (package
	// delivery); nil for a paired server's title (Remote).
	Delivery *delivery.Started
	// MediaPlaylist is a delivery's media playlist as served (its
	// segments' names neutral, their URLs in files).
	MediaPlaylist []byte
	AudioIndex    *int
	SubtitleIndex *int
	View          any // the session as last sent to the client, for restoring
	// Trickplay is the layout of the seek-bar previews offered with it,
	// if any; Previews, the fingerprint Overfin keeps them by ("" for a
	// paired server's, fetched from there).
	Trickplay *wire.PreviewLayout
	Previews  string
	// Remote, for a title a paired server holds: the playback is there,
	// its stream fetched from there; this one keeps the profile's side
	// (where it is, its limits).
	Remote *Remote
	// Reason, for a playback of this server's own players on the new
	// API, is why its player chose that delivery: a closed code the
	// control panel translates (Reasons), never the player's text.
	Reason string
	// CreditsMs is where the copy's final credits start (its last outro);
	// 0 when not known: then it's watched past watchedFrom of its length.
	CreditsMs int64
	// Purpose is the play's (MSFP Media playing 2.1): "" or play, download
	// or scan (a paired server's). A download of this server's own
	// accounts lives its 24 hours without the idle or pause limits, its
	// ticket in its session for any of the account's profiles (rule 45),
	// counted against the account's downloads, never its streams (rule
	// 49); Pace, when set, paces its reads (its template's speed cap).
	Purpose string
	Pace    *Pacer

	// served: a segment of its media was served (MarkServed).
	served atomic.Bool

	// over: see Over; made when the playback starts.
	over chan struct{}

	// Guarded by the registry's lock.
	started       time.Time
	lastSeen      time.Time
	positionTicks int64
	// earliestTicks is the earliest position it was at: its start, or a
	// report before it.
	earliestTicks int64
	// counted: a playback it replaced counted the title watched already
	// (Inherit), so it doesn't again.
	counted bool
	// reported: a progress report came; before one, it is at its start.
	reported bool
	paused   bool
	// event is the playback event it counts in (the History page's
	// line): its own ID, or the one of the playback it replaced
	// (Inherit). watched is how long it played, its reports' time
	// apart while they said playing (account), from markAt, where that
	// count is; markPaused is what the report there said.
	event      string
	watched    time.Duration
	markAt     time.Time
	markPaused bool
	// pausedSince is when its reports started saying paused; zero while
	// they say playing (the pause limit, PauseLimit).
	pausedSince time.Time
	// title is what plays, in words, for the control panel (Describe).
	title string
	// starting: admitted, its delivery not yet made (Begin).
	starting bool
	// takenBy is the playback starting in its place, which counts it as
	// its own until it begins (then this one ends) or fails (then this
	// one counts as itself again). takeover: taken over (rule 49), ended
	// by Begin; otherwise replaced (Limits.Replaces), ended by the
	// caller.
	takenBy  *Stream
	takeover bool

	mu sync.Mutex
	// files maps the neutral names in rewritten playlists to the Maker's
	// segments.
	files map[string]string
}

// Over is closed when the playback ends, however it ends (stopped,
// replaced, idle), so a response still flowing ends with it (rule 45).
func (s *Stream) Over() <-chan struct{} { return s.over }

// AddFiles records the Maker's segments behind a rewritten playlist's
// names.
func (s *Stream) AddFiles(files map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.files == nil {
		s.files = map[string]string{}
	}
	for k, v := range files {
		s.files[k] = v
	}
}

// File returns the Maker's segment behind a neutral name.
func (s *Stream) File(name string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.files[name]
	return u, ok
}

// Subtitle is how subtitle track index (s<n>) of the stream's copy is
// served apart (delivery.SubtitleServing): text as WebVTT, pictures (PGS)
// as the track itself, checked (CheckPGS); none for a playback that
// isn't a delivery's.
func (s *Stream) Subtitle(index int) wire.SubtitleServing {
	if d := s.Delivery; d != nil {
		return d.SubtitleServing("s" + strconv.Itoa(index))
	}
	return wire.SubtitleServing{}
}

// DurationMs is how long the version playing is; 0 when not known.
func (s *Stream) DurationMs() int64 {
	if d := s.Delivery; d != nil {
		return d.Plan.Copy.Facts.DurationMs
	}
	if rm := s.Remote; rm != nil {
		return rm.Copy.DurationMs
	}
	return 0
}

// converting says whether the stream takes a transcode slot: its
// delivery converts the video (a remux, or only the audio converted, is
// a stream only). A paired server's title converts there, not here. The
// registry's lock is held.
func (s *Stream) converting() bool {
	if d := s.Delivery; d != nil {
		return d.Transcodes()
	}
	return false
}

// DownloadMadeIdle ends a conversion download of this server's own
// accounts read by nothing for this long (decided 2026-12-22): its run
// holds a transcode others wait for, and a phone gone silent would keep
// it its 24 hours. The app's resume makes a new play. A file's download
// never idles (MSFP Media playing 6).
const DownloadMadeIdle = 10 * time.Minute

// idleConversion says whether a download is a conversion (made as HLS)
// unread for DownloadMadeIdle. The registry's lock is held.
func (s *Stream) idleConversion(now time.Time) bool {
	return s.Delivery != nil && s.Delivery.Protocol == wire.ProtocolHLS && now.Sub(s.lastSeen) > DownloadMadeIdle
}

// Download says whether the playback is a download (MSFP Media playing
// 6), this server's own accounts' or a paired server's.
func (s *Stream) Download() bool { return s.Purpose == wire.PurposeDownload }

// MarkServed notes that a segment of its media was served.
func (s *Stream) MarkServed() { s.served.Store(true) }

// Served says whether a segment of its media was served (MarkServed).
func (s *Stream) Served() bool { return s.served.Load() }

// ownDownload says whether it is a download of this server's own
// accounts (of its own copy, or of a paired server's: counted here too):
// a paired server's viewers' are the MSFP engine's to count and end.
func (s *Stream) ownDownload() bool {
	return s.Download() && !strings.HasPrefix(s.SessionID, PeerPrefix)
}

// Ended remembers why a playback stopped, so its device can be told.
type Ended struct {
	Reason string // "taken-over", "expired", "stopped", "replaced" or "ended-by-admin"
	By     string // for "taken-over": the device that took over
	at     time.Time
	// stream is the playback, as it ended.
	stream *Stream
}

// Snapshot is a stream's activity at one moment.
type Snapshot struct {
	PositionTicks int64
	Paused        bool
	// EarliestTicks is the earliest position the playback was at, its
	// start included.
	EarliestTicks int64
	// Counted: a playback it replaced counted its title watched already.
	Counted bool
	// Event is the playback event it counts in; Watched, how long it
	// played until its last report (account).
	Event   string
	Watched time.Duration
}

// Tickets is the registry of playbacks.
type Tickets struct {
	mu sync.Mutex
	// byTicket finds a playback by a hash of its ticket, never the ticket
	// itself: how long a lookup takes tells nothing of how much of a
	// ticket matched (MSFP media, section 1).
	byTicket map[[32]byte]*Stream
	byID     map[string]*Stream
	ended    map[string]Ended
	// endedTickets are the tickets of this server's own accounts'
	// downloads an operator ended (here, or the paired server whose copy
	// it was), by their hash, for endedFor: the app reading on with one
	// is told so (EndedByOperator), and doesn't make a new play.
	endedTickets map[[32]byte]endedTicket
	// MaxAge is a hard limit on any playback, however active.
	MaxAge time.Duration
	// IdleLimit ends this server's own playbacks with no activity for
	// longer (rule 45); 0 for none. The janitor removes them (Idle), and
	// until it does they are refused as ended.
	IdleLimit time.Duration
	// PauseLimit ends this server's own playbacks whose reports have said
	// paused for longer: a paused player goes on reporting, so the idle
	// limit never ends it; this frees its transcode in the end. 0 for
	// none. Like the idle limit, the janitor removes them (Idle), and
	// until it does they are refused as ended.
	PauseLimit time.Duration
	// previews are the previews tickets (previews.go).
	previews previewTickets
}

// endedFor is how long the reason a playback ended is remembered.
const endedFor = time.Hour

// endedTicket is a download's ticket an operator ended: in which session,
// when.
type endedTicket struct {
	session string
	at      time.Time
}

// EndedByAdmin is the reason of a playback an operator ended: this
// server's, from the control panel's live view, or, for a download of a
// paired server's copy, that server's (it ended its playback there).
const EndedByAdmin = "ended-by-admin"

// NewTickets returns an empty registry.
func NewTickets(maxAge time.Duration) *Tickets {
	return &Tickets{byTicket: map[[32]byte]*Stream{}, byID: map[string]*Stream{}, ended: map[string]Ended{}, endedTickets: map[[32]byte]endedTicket{},
		MaxAge: maxAge, IdleLimit: DefaultIdleLimit, PauseLimit: DefaultPauseLimit}
}

// DefaultPauseLimit is how long this server's own players may stay paused
// and keep their playback (and its transcode, its buffer with it): a
// resume within it plays on from what the player has; after it, the
// player starts a new playback.
const DefaultPauseLimit = 15 * time.Minute

// DefaultIdleLimit is MSFP Media's idle limit (playing 3) for players
// reporting at the language's default interval: twice that interval.
var DefaultIdleLimit = wire.IdleLimit(wire.DefaultProgressSeconds)

// Add registers a stream and gives it its public ID and secret ticket.
func (t *Tickets) Add(s *Stream, startTicks int64, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.add(s, startTicks, now)
}

func (t *Tickets) add(s *Stream, startTicks int64, now time.Time) {
	s.ID = ids.New("play")
	s.Ticket = random(24) // 192 bits, never reused (MSFP media, section 1)
	s.started, s.lastSeen, s.positionTicks, s.earliestTicks = now, now, startTicks, startTicks
	s.event, s.markAt = s.ID, now
	s.over = make(chan struct{})
	t.byTicket[ticketHash(s.Ticket)] = s
	t.byID[s.ID] = s
}

// Limits are what a new playback starts under (rules 47 and 49).
type Limits struct {
	MaxStreams int  // the account's stream limit, 0 for none
	Reserve    bool // a stream reserved for each profile
	Profiles   int  // how many profiles the account has, with Reserve
	// RefuseOverLimit refuses the new playback instead of replacing the
	// account's oldest.
	RefuseOverLimit bool
	MaxTranscodes   int // in total, 0 for none
	// MaxDownloads is how many downloads the account may make at once
	// (its template's), apart from its streams: 0, none. A download takes
	// a transcode slot when it converts the video, as any playback.
	MaxDownloads int
	// AccountTranscodes caps the account's own transcodes (a paired
	// server's); nil: no cap of its own.
	AccountTranscodes *int
	// Replaces is a live playback of the same account the new one
	// replaces (MSFP Media playing 2.3: replaces): the limits are checked
	// as if it had ended, its stream and its transcode the new one's. It
	// goes on until the caller ends it, once the new one has started, and
	// counts as itself again when the new one ends without starting
	// (Remove). Not live, of another account, or already being replaced
	// or taken over: counted as any other.
	Replaces *Stream
}

var (
	// ErrStreamLimit: the account's stream limit is reached and nothing
	// may be replaced.
	ErrStreamLimit = errors.New("playback: stream limit reached")
	// ErrServerBusy: the playback needs a transcode and every one is
	// taken.
	ErrServerBusy = errors.New("playback: every transcode taken")
	// ErrDownloadLimit: the account may make no download, or every one it
	// may make at once is under way (or, as the caller counts them, the
	// day's).
	ErrDownloadLimit = errors.New("playback: download limit reached")
)

// Admit checks a new playback against the limits and, when it may start,
// registers it, as Add does, starting until Begin. The playbacks it takes
// over (the account's oldest, or with Reserve the profile's own oldest)
// go on until it begins, counted as its own, and count as themselves
// again if it never does (rule 49); one still starting itself plays
// nothing yet, and ends at once, what it was taking over passed on to the
// new one. All of it happens under one lock, so two playbacks starting at
// once can't both take the last stream or transcode. It returns the
// playbacks it ended, for the caller to stop; by is the device taking
// over.
func (t *Tickets) Admit(s *Stream, startTicks int64, now time.Time, lim Limits, by string) ([]*Stream, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	// The playback it replaces, counted as ended.
	old := lim.Replaces
	if old != nil && (t.byID[old.ID] != old || old.AccountID != s.AccountID || !t.counted(old, now)) {
		old = nil
	}
	// The account's playbacks counting as themselves: not the one it
	// replaces, nor those another starting playback counts as its own,
	// nor those over by time (the janitor's to end). Its downloads count
	// apart from its streams: a download takes no stream, and a stream
	// never stops one (rule 49).
	var active, streams, downloads []*Stream
	for _, o := range t.forAccount(s.AccountID) {
		if o != old && t.counted(o, now) {
			active = append(active, o)
			if o.Download() {
				downloads = append(downloads, o)
			} else {
				streams = append(streams, o)
			}
		}
	}
	var replaced []*Stream
	switch {
	case s.Download():
		// A paired server's downloads are counted by its pairing's limits
		// (the engine's).
		if s.ownDownload() && len(downloads) >= lim.MaxDownloads {
			return nil, ErrDownloadLimit
		}
	case lim.MaxStreams > 0 && lim.Reserve:
		var ok bool
		replaced, ok = Reserved(streams, s.ProfileID, lim.Profiles, lim.MaxStreams)
		if !ok || (len(replaced) > 0 && lim.RefuseOverLimit) {
			return nil, ErrStreamLimit
		}
	case lim.MaxStreams > 0 && len(streams) >= lim.MaxStreams:
		if lim.RefuseOverLimit {
			return nil, ErrStreamLimit
		}
		replaced = streams[:len(streams)-lim.MaxStreams+1]
	}
	// Every transcode taken: refused before anything stops, counting those
	// the playbacks it replaces would free.
	if s.converting() && lim.MaxTranscodes > 0 {
		busy := t.transcodes()
		// Not append(replaced, old): replaced is a part of streams, and
		// append would write old over the playback after it.
		for _, o := range replaced {
			if o.converting() {
				busy--
			}
		}
		if old != nil && old.converting() {
			busy--
		}
		if busy >= lim.MaxTranscodes {
			return nil, ErrServerBusy
		}
	}
	if s.converting() && lim.AccountTranscodes != nil {
		mine := 0
		for _, o := range active {
			if o.converting() {
				mine++
			}
		}
		if mine >= *lim.AccountTranscodes {
			return nil, ErrServerBusy
		}
	}
	var ended []*Stream
	for _, o := range replaced {
		if !o.starting {
			o.takenBy, o.takeover = s, true
			continue
		}
		for _, p := range t.byID {
			if p.takenBy == o {
				p.takenBy, p.takeover = s, true
			}
		}
		t.remove(o, "taken-over", by, now)
		ended = append(ended, o)
	}
	if old != nil {
		old.takenBy, old.takeover = s, false
	}
	t.add(s, startTicks, now)
	s.starting = true
	return ended, nil
}

// counted says whether a playback counts as itself for the limits: no
// playback starting in its place, and not over by time. The registry's
// lock is held.
func (t *Tickets) counted(s *Stream, now time.Time) bool {
	return s.takenBy == nil && !t.expired(s, now)
}

// Begin notes a playback Admit registered has started: what its delivery
// made recorded (d, and its media playlist as served; nil for a paired
// server's title, started there), the playbacks it takes over ended,
// returned for the caller to stop. When it ended while starting (taken
// over, stopped, ended by an administrator), it returns why instead: the
// caller stops what was made and answers that.
func (t *Tickets) Begin(s *Stream, d *delivery.Started, media []byte, now time.Time) ([]*Stream, *Ended) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byID[s.ID] != s {
		e, ok := t.ended[s.ID+"/"+s.ProfileID]
		if !ok {
			e = Ended{Reason: "stopped", at: now}
		}
		return nil, &e
	}
	// Its start counts as activity: one slower than IdleLimit isn't born
	// expired.
	s.starting, s.lastSeen = false, now
	if d != nil {
		s.Delivery, s.MediaPlaylist = d, media
	}
	var taken []*Stream
	for _, o := range t.byID {
		if o.takenBy == s && o.takeover {
			taken = append(taken, o)
		}
	}
	for _, o := range taken {
		t.remove(o, "taken-over", s.Device, now)
	}
	return taken, nil
}

// live says whether a playback is within its maximum age: a download's
// is its 24 hours (MSFP Media playing 6), any other's MaxAge. A paired
// server's copy's ends PeerCallTime sooner: its playback there began
// first, as that server answered the play, and is to outlive this one
// (one found gone there is taken for that server's stop).
func (t *Tickets) live(s *Stream, now time.Time) bool {
	if s.Download() {
		life := wire.DownloadLife
		if s.Remote != nil {
			life -= PeerCallTime
		}
		return now.Sub(s.started) < life
	}
	return now.Sub(s.started) < t.MaxAge
}

// expired says whether a playback is over by time though not yet removed:
// past its maximum age, or, for this server's own, idle past the idle
// limit or paused past the pause limit (rule 45); a download only as a
// conversion unread for DownloadMadeIdle (a file's, MSFP Media playing 6:
// read, stop reading and read again within its 24 hours). The janitor removes it (Idle); until then it is refused as
// ended. The registry's lock is held.
func (t *Tickets) expired(s *Stream, now time.Time) bool {
	if !t.live(s, now) {
		return true
	}
	if strings.HasPrefix(s.SessionID, PeerPrefix) {
		return false
	}
	if s.Download() {
		return s.idleConversion(now)
	}
	return (t.IdleLimit > 0 && now.Sub(s.lastSeen) > t.IdleLimit) || t.pausedTooLong(s, now)
}

// pausedTooLong says whether a playback's reports have said paused for
// longer than the pause limit. The registry's lock is held.
func (t *Tickets) pausedTooLong(s *Stream, now time.Time) bool {
	return t.PauseLimit > 0 && !s.pausedSince.IsZero() && now.Sub(s.pausedSince) > t.PauseLimit
}

// ByTicket finds a live stream by its ticket, for the session and profile
// that started it only (rule 45); a download's, for its session whatever
// profile it is on, or none (profileID ""): a download is tied to its
// profile, not to the session's current one. Only such a request counts
// as activity: a ticket used anywhere else keeps nothing alive (rule 50).
func (t *Tickets) ByTicket(ticket, sessionID, profileID string, now time.Time) (*Stream, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.byTicket[ticketHash(ticket)]
	if !ok || t.expired(s, now) || s.SessionID != sessionID || (s.ProfileID != profileID && !s.ownDownload()) {
		return nil, false
	}
	s.lastSeen = now
	return s, true
}

// TicketForm says whether ticket has the form this server gives its
// tickets: 24 bytes, base64url, unpadded (random).
func TicketForm(ticket string) bool {
	if len(ticket) != 32 {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(ticket)
	return err == nil && len(b) == 24
}

// Continue gives s, a playback of this server's own just started (Begin),
// the ticket of the stream its player continues, in place of its own: a
// renewal that keeps the stream's address, so the player loads on from
// what it has (the same URLs, now served by s). replaced is the playback
// s replaces (Limits.Replaces), nil for none. It's taken only when
// ticket has this server's form and, if a playback still holds it, that
// one is the one replaced, or over by time (no longer live), and is this
// server's own copy, the same one, in the same session and for the same
// profile, served alike (the same protocol; for HLS the same master
// playlist, and a media playlist of the same segments: SamePlaylist). No
// playback holding it (the server restarted, or it ended and was
// removed): taken, bound to s's session as any ticket (rule 45). It
// returns whether s has it; false leaves s its own ticket.
func (t *Tickets) Continue(s *Stream, ticket string, replaced *Stream, now time.Time) bool {
	if !TicketForm(ticket) || t.IsPreviews(ticket, now) {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	d := s.Delivery
	if t.byID[s.ID] != s || s.starting || d == nil || s.Remote != nil {
		return false
	}
	h := ticketHash(ticket)
	if o, held := t.byTicket[h]; held {
		if o == s {
			return true
		}
		od := o.Delivery
		if (o != replaced && !t.expired(o, now)) || o.Remote != nil || od == nil ||
			o.SessionID != s.SessionID || o.ProfileID != s.ProfileID || o.ItemID != s.ItemID || o.SourceID != s.SourceID ||
			od.Protocol != d.Protocol {
			return false
		}
		if d.Protocol == wire.ProtocolHLS && (!bytes.Equal(od.Master, d.Master) || !SamePlaylist(o.MediaPlaylist, s.MediaPlaylist)) {
			return false
		}
	}
	delete(t.byTicket, ticketHash(s.Ticket))
	s.Ticket = ticket
	t.byTicket[h] = s
	return true
}

// Remote is a playback on a paired server: the MSFP engine's (its
// RemotePlayback), which asks that server for everything.
type Remote struct {
	PeerID string // our pairing's
	// id is the engine's for it (never the paired server's): ID gives it,
	// Restarted changes it (a file's playback started again after a cut).
	mu  sync.Mutex
	id  string
	Key string // the title's key here
	// Copy is the copy playing, as the paired server's catalog gave it
	// (its ID the paired server's version ID); Playback, the engine's
	// playback there (a file's is restarted from it after a cut).
	Copy     wire.Copy
	Playback msfp.RemotePlayback
	// Replaced: a play replacing it ended it there (the paired server
	// did, or the engine first), or it is over there already; ending it
	// here sends no stop.
	Replaced atomic.Bool
}

// NewRemote is a playback on a paired server, the engine's id and
// playback.
func NewRemote(peer, key string, c wire.Copy, pb msfp.RemotePlayback) *Remote {
	return &Remote{PeerID: peer, id: pb.ID, Key: key, Copy: c, Playback: pb}
}

// ID is the engine's ID of the playback there now.
func (r *Remote) ID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.id
}

// Current is the engine's playback there now.
func (r *Remote) Current() msfp.RemotePlayback {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.Playback
}

// Restarted notes the playback started again there in place of old (a
// file's, after a cut: msfp.Engine.Restart); false when another restart
// came first.
func (r *Remote) Restarted(old string, pb msfp.RemotePlayback) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.id != old {
		return false
	}
	r.id, r.Playback = pb.ID, pb
	return true
}

// PeerPrefix starts the account, profile and session IDs of a paired
// server's playbacks: "peer:" and the pairing's ID.
const PeerPrefix = "peer:"

// ByID finds a playback by its public ID, only for the profile that owns it
// (rule 36). For a playback that ended, it returns why instead: one over
// by time the janitor hasn't removed yet has expired.
func (t *Tickets) ByID(id, profileID string, now time.Time) (*Stream, *Ended, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s, ok := t.byID[id]; ok && s.ProfileID == profileID {
		if t.expired(s, now) {
			return nil, &Ended{Reason: "expired", at: now}, true
		}
		return s, nil, true
	}
	if e, ok := t.ended[id+"/"+profileID]; ok && now.Sub(e.at) < endedFor {
		return nil, &e, true
	}
	return nil, nil, false
}

// Touch notes a playback's stream is in use now: a long download (a
// paired server's viewer playing a file straight, which sends no progress
// here) keeps it alive while it flows. One already over by time stays
// over.
func (t *Tickets) Touch(s *Stream, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.expired(s, now) {
		s.lastSeen = now
	}
}

// Progress records a progress report: false, and nothing kept, for a
// playback that has ended.
func (t *Tickets) Progress(s *Stream, positionTicks int64, paused bool, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	// One ended meanwhile (a stop answered first) keeps where it ended.
	if t.byID[s.ID] != s {
		return false
	}
	t.progress(s, positionTicks, paused, now)
	return true
}

// StopAt ends a playback where its stop says it is, in one step: a
// progress report arriving meanwhile can't put it back. False when it had
// ended already (as Remove).
func (t *Tickets) StopAt(s *Stream, positionTicks int64, reason, by string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byID[s.ID] != s {
		return false
	}
	t.progress(s, positionTicks, false, now)
	return t.remove(s, reason, by, now)
}

func (t *Tickets) progress(s *Stream, positionTicks int64, paused bool, now time.Time) {
	account(s, now)
	s.markPaused = paused
	s.positionTicks, s.paused, s.lastSeen, s.reported = positionTicks, paused, now, true
	switch {
	case !paused:
		s.pausedSince = time.Time{}
	case s.pausedSince.IsZero():
		s.pausedSince = now
	}
	s.earliestTicks = min(s.earliestTicks, positionTicks)
}

// maxGap is the most time two reports apart count as played: a player
// reports at most every 120 seconds (MSFP Media playing 3), so a longer
// silence is a player that stopped reporting (asleep, cut off), not one
// playing all along.
const maxGap = 150 * time.Second

// account adds to how long s played the time since its last report, when
// that report said playing: a player's start and its buffering count too.
func account(s *Stream, now time.Time) {
	if d := now.Sub(s.markAt); !s.markPaused && d > 0 {
		s.watched += min(d, maxGap)
	}
	s.markAt = now
}

// Inherit makes s, which replaced the ended from (of the same title,
// another version maybe: positions are times in both), start where from
// did, unless from ended at or past belowTicks (its own watched mark): the
// two count as one playback, watched once. From counted itself watched (or
// one it replaced did), s doesn't again: another version's mark may fall
// later. A renewal (renewed) starts where the buffer ends, ahead of the
// viewer: until its first report, it is where from was, and ended or
// replaced before one, it ends there.
func (t *Tickets) Inherit(s, from *Stream, belowTicks int64, renewed bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s.counted = s.counted || from.counted
	// One playback, one event: the time played adds up.
	s.event = from.event
	s.watched += from.watched
	if from.positionTicks < belowTicks {
		s.earliestTicks = min(s.earliestTicks, from.earliestTicks)
		if renewed && !s.reported {
			s.positionTicks = from.positionTicks
		}
	} else if from.earliestTicks < belowTicks {
		s.counted = true
	}
}

// Lapsed is the playback id of profileID's that the server ended by time
// (idle, or paused too long), lately, or that is over by time and not
// ended yet; nil for any other. A renewal of it starts from where it was.
func (t *Tickets) Lapsed(id, profileID string, now time.Time) *Stream {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s, ok := t.byID[id]; ok {
		if s.ProfileID == profileID && t.expired(s, now) {
			return s
		}
		return nil
	}
	if e, ok := t.ended[id+"/"+profileID]; ok && e.Reason == "expired" && now.Sub(e.at) < endedFor {
		return e.stream
	}
	return nil
}

// Current reports whether s is still live, not ended.
func (t *Tickets) Current(s *Stream) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.byID[s.ID] == s
}

// Snapshot returns a stream's latest activity.
func (t *Tickets) Snapshot(s *Stream) Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	return Snapshot{PositionTicks: s.positionTicks, Paused: s.paused, EarliestTicks: s.earliestTicks, Counted: s.counted,
		Event: s.event, Watched: s.watched}
}

// Remove ends a playback and remembers why. It returns false if the
// playback had already ended, so cleanup runs only once.
func (t *Tickets) Remove(s *Stream, reason, by string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.remove(s, reason, by, now)
}

func (t *Tickets) remove(s *Stream, reason, by string, now time.Time) bool {
	if t.byID[s.ID] != s {
		return false
	}
	delete(t.byID, s.ID)
	// Its ticket, unless a playback continuing its stream holds it now
	// (Continue).
	if h := ticketHash(s.Ticket); t.byTicket[h] == s {
		delete(t.byTicket, h)
		if reason == EndedByAdmin && s.ownDownload() {
			t.endedTickets[h] = endedTicket{session: s.SessionID, at: now}
		}
	}
	close(s.over)
	// What it was taking the place of, if it never began, counts as
	// itself again.
	for _, o := range t.byID {
		if o.takenBy == s {
			o.takenBy, o.takeover = nil, false
		}
	}
	e := Ended{Reason: reason, By: by, at: now}
	if reason == "expired" {
		e.stream = s // only a lapsed playback is ever renewed (Lapsed): no other held in memory
	}
	t.ended[s.ID+"/"+s.ProfileID] = e
	for k, e := range t.ended {
		if now.Sub(e.at) >= endedFor {
			delete(t.ended, k)
		}
	}
	for k, e := range t.endedTickets {
		if now.Sub(e.at) >= endedFor {
			delete(t.endedTickets, k)
		}
	}
	return true
}

// EndedByOperator says whether ticket is a download's of the session's
// that an operator ended (EndedByAdmin), within endedFor: its app is
// told, so it doesn't make a new play of the copy (which would count
// another download and undo the operator's stop).
func (t *Tickets) EndedByOperator(ticket, sessionID string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.endedTickets[ticketHash(ticket)]
	return ok && e.session == sessionID && now.Sub(e.at) < endedFor
}

// Where lists the playbacks match keeps.
func (t *Tickets) Where(match func(*Stream) bool) []*Stream {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []*Stream
	for _, s := range t.byID {
		if match(s) {
			out = append(out, s)
		}
	}
	return out
}

// ForAccount lists an account's playbacks, oldest first.
func (t *Tickets) ForAccount(accountID string) []*Stream {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.forAccount(accountID)
}

func (t *Tickets) forAccount(accountID string) []*Stream {
	var out []*Stream
	for _, s := range t.byID {
		if s.AccountID == accountID {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].started.Before(out[j].started) })
	return out
}

// Live is a playback as it stands now, for the control panel's live view:
// read from memory when the page asks, never kept (rule 60).
type Live struct {
	Stream *Stream
	Title  string // as Describe set it; "" while starting
	Method string // as Method says
	// Transcodes: it takes a transcode slot (its video converted).
	Transcodes bool
	Started    time.Time
	PositionMs int64
	Paused     bool
	// Download: a download under way (MSFP Media playing 6), this
	// server's own accounts' or a paired server's.
	Download bool
}

// Live lists the live playbacks, oldest first.
func (t *Tickets) Live(now time.Time) []Live {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []Live
	for _, s := range t.byID {
		if t.live(s, now) {
			out = append(out, Live{Stream: s, Title: s.title, Method: t.method(s), Transcodes: s.converting(), Started: s.started,
				PositionMs: s.positionTicks / 10_000, Paused: s.paused, Download: s.Download()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started.Before(out[j].Started) })
	return out
}

// SetView keeps what was answered of s, for restoring it (ViewOf).
func (t *Tickets) SetView(s *Stream, view any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s.View = view
}

// ViewOf is what SetView kept of s: nil until its start was answered.
func (t *Tickets) ViewOf(s *Stream) any {
	t.mu.Lock()
	defer t.mu.Unlock()
	return s.View
}

// Describe sets what a playback plays, in words, for the live view.
func (t *Tickets) Describe(s *Stream, title string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s.title = title
}

// Find returns a live playback by its public ID, whoever's it is: for the
// control panel only.
func (t *Tickets) Find(id string, now time.Time) (*Stream, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.byID[id]
	return s, ok && t.live(s, now)
}

// Method is how the playback is served: its delivery's method ("direct",
// "remux" or "transcode"), or "remote" for a paired server's title.
func (t *Tickets) Method(s *Stream) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.method(s)
}

func (t *Tickets) method(s *Stream) string {
	switch {
	case s.Delivery != nil:
		return s.Delivery.Method()
	case s.Remote != nil:
		return "remote"
	}
	return ""
}

// Transcodes counts playbacks that convert the video; repackaging
// (remux) and converting the audio alone cost little and aren't counted.
func (t *Tickets) Transcodes() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.transcodes()
}

func (t *Tickets) transcodes() int {
	n := 0
	for _, s := range t.byID {
		if s.converting() {
			n++
		}
	}
	return n
}

// Latest returns the most recently started playback of a session by one
// of its profiles.
func (t *Tickets) Latest(sessionID, profileID string, now time.Time) (*Stream, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var best *Stream
	for _, s := range t.byID {
		// One still starting, or not yet answered, has nothing to restore;
		// a download, nothing to play.
		if s.SessionID == sessionID && !s.Download() && s.ProfileID == profileID && !t.expired(s, now) && !s.starting && s.View != nil &&
			(best == nil || s.started.After(best.started)) {
			best = s
		}
	}
	return best, best != nil
}

// Idle lists this server's own playbacks with no activity for longer than
// idle, those paused past the pause limit, and those past their maximum
// age; a download only past its 24 hours, or as a conversion unread for
// DownloadMadeIdle. A paired server's viewer's are
// never listed: the MSFP engine ends them as MSFP says (MSFP playback
// section 6.3: a download never idles, a scan has a life of its own), and
// stops them here (PeerHost.Stop).
func (t *Tickets) Idle(now time.Time, idle time.Duration) []*Stream {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []*Stream
	for _, s := range t.byID {
		if strings.HasPrefix(s.SessionID, PeerPrefix) {
			continue
		}
		if !t.live(s, now) || s.Download() && s.idleConversion(now) ||
			!s.Download() && (now.Sub(s.lastSeen) > idle || t.pausedTooLong(s, now)) {
			out = append(out, s)
		}
	}
	return out
}

// random returns n random bytes as URL-safe text. Tickets get 24 bytes, well
// above the 128-bit minimum (rule 35).
// ticketHash is what a ticket is looked up by.
func ticketHash(ticket string) [32]byte { return sha256.Sum256([]byte(ticket)) }

func random(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// PeerCallTime bounds a call to a paired server (its play among them).
const PeerCallTime = 30 * time.Second
