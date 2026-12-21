package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/delivery"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/routes"
	"github.com/overfin/server/internal/subtitles"
)

// Stream serves what a playback session plays: the media file, rewritten
// HLS playlists, segments and subtitles. Every response is looked up through
// the stream ticket; the files' paths and a paired server's tickets never
// leave the server (SECURITY.md rules 9, 14, 17 and 18).
type Stream struct {
	Playback Playback
}

func (Stream) Name() string { return "stream" }

// Register declares the stream's routes as media routes: they check their
// ticket themselves. A ticket of this server's own playbacks works only in
// the session that started it (whose cookie never goes along from another
// site); one a paired server's viewer plays, for that server only, never
// for a browser (rule 46).
func (s Stream) Register(r *routes.Registrar) error {
	for pattern, h := range map[string]http.HandlerFunc{
		"GET /api/v1/stream/{ticket}/{name}":                   s.serve,
		"GET /api/v1/stream/{ticket}/subtitles/{track}/{part}": s.subtitles,
		"GET /api/v1/stream/{ticket}/trickplay/{sheet}":        s.trickplay,
		"GET /api/v1/stream/{ticket}/pictures/{track}/{part}":  s.pictures,
	} {
		if err := r.HandleMedia(pattern, s.peersFirst(h)); err != nil {
			return err
		}
	}
	return nil
}

// peersFirst serves a paired server's ticket through the MSFP engine
// (msfp.Engine.StreamHandler), which checks it and the request before
// PeerHost.Serve serves a byte; any other ticket, this server's own
// people's, goes to h.
func (s Stream) peersFirst(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if eng := s.Playback.engine(); eng != nil {
			eng.StreamHandler(h).ServeHTTP(w, r)
			return
		}
		h(w, r)
	})
}

// trickplay serves a sheet of a playback's seek-bar previews by its
// ticket: what a paired server's viewer's server fetches (MSFP video,
// section 5.5), checked as the stream is. A paired server's playback here has its
// sheets at this server's playback route only.
func (s Stream) trickplay(w http.ResponseWriter, r *http.Request) {
	if hasQuery(r) {
		problem.Send(w, problem.NotFound, "")
		return
	}
	if s.previewsSheet(w, r) {
		return
	}
	st, done := s.stream(w, r)
	defer done()
	if st == nil {
		return
	}
	if st.Remote != nil {
		// A paired server's playback's sheet, from it (re-encoded by the
		// engine), within its copy's layout.
		n, ok := sheetNumber(st.Trickplay, r.PathValue("sheet"))
		if !ok {
			problem.Send(w, problem.NotFound, "")
			return
		}
		s.fetchRemote(w, r, st, msfp.MediaPath{Kind: msfp.MediaSheet, Sheet: n})
		return
	}
	s.Playback.serveSheet(w, r, st, r.PathValue("sheet"))
}

// previewsSheet serves a sheet under a previews ticket (POST /previews),
// in the session and for the profile it was made for only, asked from
// this server's own site; false when the ticket isn't a previews ticket.
func (s Stream) previewsSheet(w http.ResponseWriter, r *http.Request) bool {
	ticket := r.PathValue("ticket")
	pb := s.Playback
	if _, peer := r.Context().Value(peerStreamKey{}).(*playback.Stream); peer || !wire.ID(ticket) ||
		!pb.Tickets.IsPreviews(ticket, time.Now()) {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" || site == "same-site" {
		problem.Send(w, problem.NotFound, "")
		return true
	}
	c := pb.Library.Sessions.Current(w, r)
	if c == nil {
		return true
	}
	pt, ok := pb.Tickets.PreviewsByTicket(ticket, c.Session.ID, c.Profile.ID, time.Now())
	if !ok {
		problem.Send(w, problem.TicketRefused, "")
		return true
	}
	if pt.Peer != "" {
		pb.servePeerSheet(w, r, pt, r.PathValue("sheet"))
		return true
	}
	pb.serveKeptSheet(w, r, pt.Previews, &pt.Trickplay, r.PathValue("sheet"))
	return true
}

// peerTicket says whether a playback here is a paired server's viewer's.
func peerTicket(st *playback.Stream) bool {
	return strings.HasPrefix(st.SessionID, playback.PeerPrefix)
}

func nothing() {}

// stream finds the playback behind a ticket, for its own session only,
// and gives what to call once the request is answered (it frees a paired
// server's slots).
func (s Stream) stream(w http.ResponseWriter, r *http.Request) (*playback.Stream, func()) {
	st, done := s.find(w, r)
	if done == nil {
		done = nothing
	}
	return st, done
}

func (s Stream) find(w http.ResponseWriter, r *http.Request) (*playback.Stream, func()) {
	// A paired server's viewer, through that server, as the MSFP engine
	// found it by its ticket and checked the request (PeerHost.Serve):
	// no session here.
	if st, ok := r.Context().Value(peerStreamKey{}).(*playback.Stream); ok {
		return st, nil
	}
	ticket := r.PathValue("ticket")
	if !wire.ID(ticket) {
		problem.Send(w, problem.NotFound, "")
		return nil, nil
	}
	// This server's own viewers ask from its own site: a request another
	// site starts (a link, an embedded video) goes no further, so it never
	// starts a session or replaces the cookie (media routes are let through
	// for paired servers' viewers).
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" || site == "same-site" {
		problem.Send(w, problem.NotFound, "")
		return nil, nil
	}
	l := s.Playback.Library
	c := l.Sessions.CurrentAccount(w, r)
	if c == nil {
		return nil, nil
	}
	profileID := ""
	if c.Profile != nil {
		profileID = c.Profile.ID
	}
	// The ticket works only in the session that started the playback
	// (rule 45): a copied stream URL is useless anywhere else, and doesn't
	// keep the playback alive either (rule 50). A download's works in its
	// session whatever profile it is on, or none (an app on its profile
	// picker), but in kids mode for that profile only.
	now := time.Now()
	st, ok := s.Playback.Tickets.ByTicket(ticket, c.Session.ID, profileID, now)
	if ok && c.Session.LoginKids && st.ProfileID != profileID {
		ok = false
	}
	switch {
	case !ok && s.Playback.Tickets.EndedByOperator(ticket, c.Session.ID, now):
		// A download an operator stopped: refused as any ended ticket,
		// saying so, for the app not to make a new play of it.
		problem.Send(w, problem.TicketRefused, playback.EndedByAdmin)
		return nil, nil
	case !ok && c.Profile == nil:
		problem.Send(w, problem.ProfileRequired, "")
		return nil, nil
	case !ok:
		// A 404 as any other; its type names it (MSFP Media base 4).
		problem.Send(w, problem.TicketRefused, "")
		return nil, nil
	}
	return st, nil
}

func (s Stream) serve(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if hasQuery(r) || !wire.FileName(name) {
		problem.Send(w, problem.NotFound, "")
		return
	}
	st, done := s.stream(w, r)
	defer done()
	if st == nil {
		return
	}
	if st.Remote != nil {
		path, ok := msfp.ParseMediaPath(name)
		if !ok {
			problem.Send(w, problem.NotFound, "")
			return
		}
		s.fetchRemote(w, r, st, path)
		return
	}
	if st.Delivery != nil {
		s.serveDelivery(w, r, st, name)
		return
	}
	// Every playback of this server's copies is a delivery's.
	problem.Send(w, problem.NotFound, "")
}

// keepInUse keeps a playback in use while its response flows, and ends
// the response (cancel) when the playback ends (rules 45 and 49), until
// ctx is done. The response is written through the writer it returns:
// the playback is touched every 30 seconds only when bytes went out
// since, so a response held open with nothing flowing (a paused player,
// its buffer full) keeps nothing alive, and a pause frees the playback
// as it would without a response open.
func (pb Playback) keepInUse(ctx context.Context, cancel context.CancelFunc, st *playback.Stream, w http.ResponseWriter) http.ResponseWriter {
	fw := &flowWriter{ResponseWriter: w}
	go func() {
		tick := time.NewTicker(inUseEvery)
		defer tick.Stop()
		var sent int64
		for {
			select {
			case <-st.Over():
				cancel()
				return
			case now := <-tick.C:
				if n := fw.sent.Load(); n > sent {
					sent = n
					pb.Tickets.Touch(st, now)
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return fw
}

// inUseEvery is how often a flowing response keeps its playback in use.
var inUseEvery = 30 * time.Second

// flowWriter counts the bytes written through it.
type flowWriter struct {
	http.ResponseWriter
	sent atomic.Int64
}

func (w *flowWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.sent.Add(int64(n))
	return n, err
}

func (w *flowWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap gives http.ResponseController the writer underneath.
func (w *flowWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// subtitleReads bounds how many subtitle tracks are held in memory at
// once: each is read whole before it is checked (a PGS track may be up to
// wire.MaxPGS), so many asked together could otherwise take hundreds
// of megabytes. A read waits for a slot as long as its request lasts; the
// slot is freed once the track is checked, before it's sent.
var subtitleReads = make(chan struct{}, 4)

// subtitleSlot takes a slot, and gives the function that frees it; false
// when the request ended while waiting.
func subtitleSlot(r *http.Request) (func(), bool) { return subtitleSlotWithin(r.Context()) }

// subtitleSlotWithin is subtitleSlot, waiting as long as ctx lasts.
func subtitleSlotWithin(ctx context.Context) (func(), bool) {
	select {
	case subtitleReads <- struct{}{}:
		return func() { <-subtitleReads }, true
	case <-ctx.Done():
		return nil, false
	}
}

// stretch reads one stretch of subtitle track index (s<n>) of this
// server's own playback, or answers the error itself (nil). The caller
// holds a subtitle slot. Part n is MSFP's (media section 3.4): n ×
// wire.StretchSeconds to (n + 1) × wire.StretchSeconds of the video,
// from wire.StretchEarlyMs earlier, so a subtitle already on screen when
// its stretch begins comes with it (the player drops the doubles); each
// is read from there, never the whole file.
func (s Stream) stretch(w http.ResponseWriter, r *http.Request, st *playback.Stream, index, part, limit int) []byte {
	from := max(float64(part*wire.StretchSeconds)-wire.StretchEarlyMs/1000.0, 0)
	to := float64((part + 1) * wire.StretchSeconds)
	body, err := s.readStretch(r.Context(), st, index, from, to, limit)
	if err != nil {
		s.subtitleError(w, st, err)
		return nil
	}
	return body
}

// readStretch reads a stretch of subtitle track index (s<n>) of this
// server's own playback (delivery.Executor.SubtitleStretch).
func (s Stream) readStretch(ctx context.Context, st *playback.Stream, index int, from, to float64, limit int) ([]byte, error) {
	e := s.Playback.Delivery
	if e == nil || st.Delivery == nil {
		return nil, errNoDelivery
	}
	return e.SubtitleStretch(ctx, st.Delivery.Plan.Copy, "s"+strconv.Itoa(index), from, to, limit)
}

var errNoDelivery = errors.New("api: a playback without its delivery")

// subtitleError answers a stretch that couldn't be read: nothing when the
// request ended, 404 for a track or a file refused, busy for a read that
// failed or took too long.
func (s Stream) subtitleError(w http.ResponseWriter, st *playback.Stream, err error) {
	refusal := delivery.AsRefusal(err)
	switch {
	case errors.Is(err, context.Canceled):
	case refusal != nil && refusal.Status != http.StatusServiceUnavailable, errors.Is(err, errNoDelivery),
		errors.Is(err, subtitles.ErrInvalid):
		problem.Send(w, problem.NotFound, "")
	default:
		s.Playback.Library.Logger.Warn("subtitles couldn't be read", "playback", st.ID, "err", err)
		problem.Send(w, problem.ServerBusy, "")
	}
}

// wholeWindow is how much of a track one read covers for a whole track:
// the longest stretch (10 minutes).
const wholeWindow = subtitles.MaxLength

// wholeTrack reads a whole text subtitle track (s<n>) of this server's
// own playback, as MSFP's subtitles/<track>/whole asks (media section
// 3.4): stretches, each rebuilt, over the copy's length, a cue that shows
// across two of them kept once, then the whole rebuilt as a whole track
// (video section 6.3, MaxWholeText bytes, 200,000 cues). nil and true:
// the error was answered; false: refused. The caller holds a subtitle
// slot.
func (s Stream) wholeTrack(w http.ResponseWriter, r *http.Request, st *playback.Stream, index int) ([]byte, bool) {
	length := float64(st.DurationMs()) / 1000
	if length <= 0 {
		return nil, false
	}
	var all bytes.Buffer
	all.WriteString("WEBVTT\n")
	seen := map[string]bool{}
	for from := 0.0; from < length; from += wholeWindow {
		body, err := s.readStretch(r.Context(), st, index, from, from+wholeWindow, wire.MaxWebVTT)
		if err != nil {
			s.subtitleError(w, st, err)
			return nil, true
		}
		part, ok := wire.RebuildWebVTT(body)
		if !ok {
			return nil, false
		}
		// What a stretch holds once rebuilt: "WEBVTT", then each cue after
		// an empty line.
		next := map[string]bool{}
		for _, cue := range strings.Split(string(part), "\n\n")[1:] {
			cue = strings.TrimSuffix(cue, "\n")
			next[cue] = true
			if seen[cue] {
				continue
			}
			all.WriteString("\n" + cue + "\n")
			if all.Len() > wire.MaxWholeText {
				return nil, false
			}
		}
		seen = next
	}
	return wire.RebuildWholeWebVTT(all.Bytes())
}

// subtitles serves one stretch of a text subtitle track as sanitized
// WebVTT, or the whole track (part "whole").
func (s Stream) subtitles(w http.ResponseWriter, r *http.Request) {
	track := r.PathValue("track")
	if hasQuery(r) {
		problem.Send(w, problem.NotFound, "")
		return
	}
	path, okPath := msfp.ParseMediaPath("subtitles/" + track + "/" + r.PathValue("part"))
	index, ok := wire.TrackID(track, 's')
	if !ok || !okPath {
		problem.Send(w, problem.NotFound, "")
		return
	}
	part, whole := path.Part, path.Whole
	st, done := s.stream(w, r)
	defer done()
	if st == nil {
		return
	}
	if st.Remote != nil {
		s.fetchRemote(w, r, st, path)
		return
	}
	if !st.Subtitle(index).Text {
		problem.Send(w, problem.NotFound, "")
		return
	}
	free, ok := subtitleSlot(r)
	if !ok {
		return
	}
	free = sync.OnceFunc(free)
	defer free()
	var vtt []byte
	if whole {
		vtt, ok = s.wholeTrack(w, r, st, index)
		if vtt == nil && ok {
			return // answered
		}
	} else {
		body := s.stretch(w, r, st, index, part, wire.MaxWebVTT)
		if body == nil {
			return
		}
		vtt, ok = wire.RebuildWebVTT(body)
	}
	if !ok {
		s.Playback.Library.Logger.Warn("refused upstream subtitles", "playback", st.ID)
		problem.Send(w, problem.NotFound, "")
		return
	}
	free() // checked: the slot is for reading, not for the client's pace
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(vtt)))
	_, _ = w.Write(vtt)
}

// pictures serves one stretch of a subtitle track of pictures (PGS) as
// Overfin reads it, once it read it whole and found every
// part of it well-formed and within its limits (SECURITY.md rule 17). The
// player decodes and draws it: sent as opaque bytes, never as anything a
// browser would render.
func (s Stream) pictures(w http.ResponseWriter, r *http.Request) {
	track := r.PathValue("track")
	if hasQuery(r) {
		problem.Send(w, problem.NotFound, "")
		return
	}
	path, okPath := msfp.ParseMediaPath("pictures/" + track + "/" + r.PathValue("part"))
	index, ok := wire.TrackID(track, 's')
	if !ok || !okPath {
		problem.Send(w, problem.NotFound, "")
		return
	}
	part := path.Part
	st, done := s.stream(w, r)
	defer done()
	if st == nil {
		return
	}
	if st.Remote != nil {
		s.fetchRemote(w, r, st, path)
		return
	}
	if !st.Subtitle(index).Pictures {
		problem.Send(w, problem.NotFound, "")
		return
	}
	free, ok := subtitleSlot(r)
	if !ok {
		return
	}
	free = sync.OnceFunc(free)
	defer free()
	body := s.stretch(w, r, st, index, part, wire.MaxPGS)
	if body == nil {
		return
	}
	if err := wire.CheckPGS(body); err != nil {
		s.Playback.Library.Logger.Warn("refused upstream picture subtitles", "playback", st.ID)
		problem.Send(w, problem.NotFound, "")
		return
	}
	free() // checked: the slot is for reading, not for the client's pace
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

// hasQuery says whether a request's URL has a query at all: "?", "?&"
// and "?;" too, which parse to no values (MSFP media, section 2: any
// query is a 404).
func hasQuery(r *http.Request) bool {
	return r.URL.RawQuery != "" || r.URL.ForceQuery
}

// A paired server's title plays through this server (rule 97): the
// viewer's browser asks this server only, with this server's ticket, and
// the MSFP engine asks the paired one with the ticket it gave, which
// never leaves the engine. The paired server sees this server, never the
// viewer.

// fetchRemote answers a browser's request for a paired server's playback
// with what the engine fetches of it (msfp.Engine.Fetch), checked as
// anything from upstream is: playlists within MSFP's subset, subtitles
// sanitized, sheets re-encoded, media passed on with the headers
// streaming needs, a 206 only for the range asked (MSFP media, section
// 2). A failed fetch is a 404 to the browser, never the paired server's
// body; its 416 and 503 are passed on as such; one failing once its
// answer began just ends. HEAD fetches nothing.
func (s Stream) fetchRemote(w http.ResponseWriter, r *http.Request, st *playback.Stream, path msfp.MediaPath) {
	eng := s.Playback.engine()
	if eng == nil || r.Method != http.MethodGet {
		problem.Send(w, problem.NotFound, "")
		return
	}
	// A playback that ends takes its response along (rules 45 and 49).
	// While a response is open, the playback is in use: a film played
	// straight is often one long download, with no progress between.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// A download's reads are paced at its template's speed cap here too
	// (the paired server paces them at its pairing's).
	sw := &startedWriter{ResponseWriter: paced(ctx, st, s.Playback.keepInUse(ctx, cancel, st, w))}
	id := st.Remote.ID()
	err := eng.Fetch(ctx, id, path, r.Header.Get("Range"), msfp.NewHTTPSink(ctx, sw))
	failed := err != nil && !sw.started && ctx.Err() == nil && !errors.Is(err, msfp.ErrRangeNotSatisfiable) &&
		!errors.Is(err, msfp.ErrServerBusy)
	cut := failed && path.Kind == msfp.MediaFile && path.Entry == 0
	// A download's other reads (a conversion's playlists and segments, its
	// subtitles) say nothing of why they failed: its playback there is
	// asked for what it always has (goneThere), and ended there is a cut.
	if failed && st.Download() && (cut || s.goneThere(ctx, st)) {
		// A download's playback there never ends by itself before this
		// one does (no idle limit; its 24 hours began with this one's):
		// one that ended there was ended by that server (its operator
		// stopped it, its limits or the pairing changed), and isn't
		// restarted, which would count another download there and undo
		// the stop (MSFP Media playing 2.7 and 6). Unless the server
		// can't be reached now: then it's busy, and read again later.
		s.downloadCut(ctx, w, st)
		return
	}
	if cut {
		// A file's read cut there (its playback ended: a long pause, the
		// paired server restarted): read on under a new playback of the
		// same copy, same etag only (msfp.Engine.Restart). Another read
		// that failed with it may have restarted it already: read on under
		// that one, rather than restart it again (which would end it).
		if st.Remote.ID() != id {
			err = eng.Fetch(ctx, st.Remote.ID(), path, r.Header.Get("Range"), msfp.NewHTTPSink(ctx, sw))
		} else if again, rerr := eng.Restart(ctx, st.Remote.Current()); rerr == nil {
			kept := st.Remote.Restarted(id, again)
			if kept {
				s.Playback.Logger.Info("a paired server's file read on under a new playback", "playback", st.ID)
				if st.Download() {
					// Its late reports go to the new one there.
					if err := s.Playback.Library.Provisioner.Store.SetDownloadRemote(context.WithoutCancel(ctx), st.ID, again.ID); err != nil {
						s.Playback.Logger.Warn("could not note a download's new playback on its paired server", "playback", st.ID, "err", err)
					}
				}
			}
			select {
			case <-st.Over():
				kept = false // ended meanwhile: its stop may have named the old one
			default:
			}
			if !kept {
				// Another read restarted it first, or it ended: this new
				// playback there is nobody's, and stopped (a second stop
				// of one is simply not found).
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					eng.Stop(ctx, again.ID, -1)
				}()
			}
			err = eng.Fetch(ctx, st.Remote.ID(), path, r.Header.Get("Range"), msfp.NewHTTPSink(ctx, sw))
		} else if errors.Is(rerr, msfp.ErrCopyChanged) {
			s.Playback.Logger.Info("a paired server's file changed: its playback ends", "playback", st.ID)
			s.Playback.end(st, "stopped", "")
		}
	}
	switch {
	case err == nil, r.Context().Err() != nil:
	case ctx.Err() != nil && !sw.started:
		// The playback ended while the paired server was asked: refused
		// as its ticket now is (nothing written would be an empty 200).
		problem.Send(w, problem.TicketRefused, "")
	case ctx.Err() != nil, sw.started:
		// Cut short once the answer began (the paired server gone mid-way):
		// it ends there, with nothing written after it.
	case errors.Is(err, msfp.ErrRangeNotSatisfiable):
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	case errors.Is(err, msfp.ErrServerBusy):
		problem.Send(w, problem.ServerBusy, "")
	default:
		problem.Send(w, problem.NotFound, "")
	}
}

// goneThere says whether a paired server's playback no longer serves what
// it always has: a conversion's master playlist, a file's first byte
// (a read that failed may have asked for something it never had, which
// ends nothing). Busy, out of range or cut short, it isn't gone.
func (s Stream) goneThere(ctx context.Context, st *playback.Stream) bool {
	anchor, rng := msfp.MediaPath{Kind: msfp.MediaMaster}, ""
	if st.Remote.Current().Protocol == "file" {
		anchor, rng = msfp.MediaPath{Kind: msfp.MediaFile}, "bytes=0-0"
	}
	err := s.Playback.engine().Fetch(ctx, st.Remote.ID(), anchor, rng, discardSink{})
	return err != nil && ctx.Err() == nil && !errors.Is(err, msfp.ErrServerBusy) && !errors.Is(err, msfp.ErrRangeNotSatisfiable)
}

// discardSink takes a fetched answer and keeps nothing of it.
type discardSink struct{}

func (discardSink) Start(int, string, int64, string) {}
func (discardSink) Write(b []byte) (int, error)      { return len(b), nil }

// downloadCut answers a download's read that failed on its paired
// server before anything came: that server, reached now, ended the
// playback there, and this one ends as an operator's stop does here (the
// app is told, and makes no new play); out of reach, a busy server's
// answer, the playback kept.
func (s Stream) downloadCut(ctx context.Context, w http.ResponseWriter, st *playback.Stream) {
	eng := s.Playback.engine()
	check, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if _, err := eng.Check(check, st.Remote.PeerID); err != nil {
		if ctx.Err() == nil {
			s.Playback.Logger.Info("a download's paired server couldn't be reached: its read is answered busy", "playback", st.ID)
		}
		p := problem.New(problem.ServerBusy, "peer")
		p.RetryAfter = 10
		problem.Write(w, p)
		return
	}
	s.Playback.Logger.Info("a download's paired server ended its playback there: it ends here too, not restarted", "playback", st.ID)
	// Its stop goes there too, as for any: a second stop of one ended
	// changes nothing, and one that still holds the copy there (its file
	// unread) is ended.
	s.Playback.end(st, playback.EndedByAdmin, "")
	problem.Send(w, problem.TicketRefused, playback.EndedByAdmin)
}

// startedWriter notes whether an answer began.
type startedWriter struct {
	http.ResponseWriter
	started bool
}

func (w *startedWriter) WriteHeader(status int) {
	w.started = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *startedWriter) Write(b []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(b)
}

func (w *startedWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
