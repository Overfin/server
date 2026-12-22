package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/delivery"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/store"
)

// Playbacks the executor serves (package delivery): a copy of the index
// played as MSFP's play asks, the file from disk or a remux or transcode
// by Overfin's ffmpeg, kept alive by the player's reads and pings and
// stopped with the playback.

// deliveryArgs are whose a delivery's playback is and under which limits.
type deliveryArgs struct {
	lim    playback.Limits
	device string
	// accountID, profileID and sessionID are those it counts for.
	accountID, profileID, sessionID string
	// reason is why the player chose the delivery (playback.Reasons);
	// trickplay and previews, the copy's seek-bar previews Overfin made
	// (nil and "" without); creditsMs, where its final credits start.
	reason    string
	trickplay *wire.PreviewLayout
	previews  string
	creditsMs int64
	// admit, for a paired server's playback, counts it by the pairing's
	// limits (msfp.StartRequest.Admit) before this server's own.
	admit func(method string) (msfp.Slot, error)
	// replaces is the live playback this one replaces (MSFP Media
	// playing 2.3), nil for none: counted as this one's (Limits.Replaces),
	// kept as it was when this one fails; ending it once this one has
	// started is the caller's.
	replaces *playback.Stream
	// download, for a download of this server's own accounts (MSFP Media
	// playing 6), is what it is kept and paced by; nil for any other.
	download *downloadArgs
}

// downloadArgs are a download's: the account's downloads a day (0: no
// daily cap), its speed cap (kbit/s), the title key of the copy's item.
type downloadArgs struct {
	perDay int
	kbps   int
	title  string
}

// openDelivery plays a copy through the executor: plans it (refusals
// first), counts it (a stream; a transcode slot only when its video is
// converted), makes it, and registers what its stream serves. It
// answers w itself when it fails.
func (pb Playback) openDelivery(w http.ResponseWriter, r *http.Request, c store.IndexedCopy, req delivery.Request, a deliveryArgs) (*playback.Stream, bool) {
	s, err := pb.startDelivery(r.Context(), c, req, a)
	var ended endedError
	switch {
	case err == nil:
		return s, true
	case errors.Is(err, playback.ErrStreamLimit), errors.Is(err, playback.ErrDownloadLimit):
		problem.Send(w, problem.StreamLimitReached, "")
	case errors.Is(err, playback.ErrServerBusy):
		problem.Send(w, problem.ServerBusy, "")
	case errors.Is(err, errNotPlayable):
		problem.Send(w, problem.NotPlayable, "")
	case errors.As(err, &ended):
		sendEnded(w, ended.ended)
	default:
		pb.sendRefusal(w, err)
	}
	return nil, false
}

// errNotPlayable is a copy the executor can't play at all.
var errNotPlayable = errors.New("api: not playable")

// endedError is a playback that ended while it started, and why.
type endedError struct{ ended *playback.Ended }

func (e endedError) Error() string {
	return "api: the playback ended while it started: " + e.ended.Reason
}

// startDelivery is openDelivery's work, its failures as errors: a
// delivery refused (*delivery.Refusal), a limit reached
// (playback.ErrStreamLimit, ErrServerBusy, or a paired server's, from
// its admit), errNotPlayable.
func (pb Playback) startDelivery(ctx context.Context, c store.IndexedCopy, req delivery.Request, a deliveryArgs) (*playback.Stream, error) {
	if pb.Delivery == nil {
		return nil, errNotPlayable
	}
	plan, err := pb.Delivery.Plan(ctx, c, req)
	if err != nil {
		return nil, err
	}
	s := &playback.Stream{AccountID: a.accountID, ProfileID: a.profileID, SessionID: a.sessionID, Device: a.device,
		ItemID: c.ItemID, SourceID: c.SourceID, Purpose: req.Play.Purpose,
		Reason: a.reason, Trickplay: a.trickplay, Previews: a.previews, CreditsMs: a.creditsMs,
		// Counted by what it will make, before anything starts.
		Delivery: &delivery.Started{Plan: plan}}
	// A paired server's: counted by its pairing's limits first (the
	// engine's), then by this server's (Tickets.Admit), released when
	// anything after refuses.
	release := func() {}
	if a.admit != nil {
		slot, err := a.admit(plan.Method())
		if err != nil {
			return nil, err
		}
		release = slot.Release
	}
	lim := a.lim
	lim.Replaces = a.replaces
	// The playbacks it takes over go on until it has started (rule 49):
	// when it fails, they count as themselves again (Remove).
	ended, err := pb.Tickets.Admit(s, plan.StartMs*10_000, time.Now(), lim, a.device)
	if err != nil {
		release()
		return nil, err
	}
	for _, old := range ended {
		pb.stopped(old, "taken-over")
	}
	// A download is kept from now on, within the account's downloads of
	// the day (in the same write), before anything is made; one that
	// doesn't start after all is forgotten: it counts in no day.
	forget := func() {}
	if d := a.download; d != nil {
		s.Pace = playback.NewPacer(d.kbps)
		ok, err := pb.Library.Provisioner.Store.AddDownloadPlay(ctx, store.DownloadPlay{ID: s.ID, AccountID: a.accountID,
			ProfileID: a.profileID, Title: d.title, ItemID: c.ItemID, CopyID: c.CopyID, ETag: c.ETag, Method: plan.Method(),
			DurationMs: c.Facts.DurationMs, CreditsMs: a.creditsMs, PlayedAt: time.Now()}, d.perDay)
		if err != nil || !ok {
			release()
			pb.Tickets.Remove(s, "stopped", "", time.Now())
			if err != nil {
				return nil, err
			}
			return nil, playback.ErrDownloadLimit
		}
		forget = func() {
			if err := pb.Library.Provisioner.Store.DeleteDownloadPlay(context.WithoutCancel(ctx), s.ID); err != nil {
				pb.Logger.Warn("could not forget a download that didn't start", "playback", s.ID, "err", err)
			}
		}
	}
	started, err := pb.Delivery.Start(ctx, plan)
	if err != nil {
		release()
		forget()
		pb.Tickets.Remove(s, "stopped", "", time.Now())
		return nil, err
	}
	// stopMade stops what was made, for a playback that won't play it.
	stopMade := func() {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := pb.Delivery.Stop(stopCtx, started); err != nil {
			pb.Logger.Warn("could not stop a delivery not played", "playback", s.ID, "err", err)
		}
		release()
	}
	var media []byte
	if started.Protocol == "hls" {
		// The Maker's segments stay here, behind neutral names (rules 10
		// and 14).
		rw, err := playback.RewriteVariant(started.Made.Playlist)
		if err != nil {
			pb.Logger.Warn("refused a delivery's media playlist", "playback", s.ID, "err", err)
			stopMade()
			forget()
			pb.Tickets.Remove(s, "stopped", "", time.Now())
			return nil, errNotPlayable
		}
		s.AddFiles(rw.Files)
		media = rw.Body
	}
	taken, gone := pb.Tickets.Begin(s, started, media, time.Now())
	if gone != nil {
		// Ended while it started (taken over, signed out, stopped by an
		// administrator): what was made is stopped here, as nothing else
		// knows of it now (rule 50).
		pb.Logger.Info("a playback ended while it started", "playback", s.ID, "reason", gone.Reason)
		stopMade()
		forget()
		return nil, endedError{gone}
	}
	for _, old := range taken {
		pb.stopped(old, "taken-over")
	}
	pb.Logger.Info("playback started", "playback", s.ID, "purpose", s.Purpose, "delivery", plan.Kind, "method", plan.Method(),
		"videoConverted", plan.VideoConverted, "audioConverted", plan.AudioConverted)
	return s, nil
}

// sendRefusal answers a refused delivery as MSFP Media does: 409
// delivery-refused (the delivery as such) or target-refused (a target
// not made), 503 server-busy or unreachable; anything else, as any
// error.
func (pb Playback) sendRefusal(w http.ResponseWriter, err error) {
	rf := delivery.AsRefusal(err)
	switch {
	case rf == nil:
		pb.Logger.Error("a delivery failed", "err", err)
		problem.Send(w, problem.Internal, "")
	case rf.Status == http.StatusServiceUnavailable && rf.Problem == wire.ProblemUnreachable:
		pb.Logger.Info("a delivery refused: the media can't be reached", "why", rf.Why)
		problem.Send(w, problem.Unreachable, "")
	case rf.Status == http.StatusServiceUnavailable:
		pb.Logger.Info("a delivery refused: the server is busy", "why", rf.Why)
		problem.Send(w, problem.ServerBusy, "")
	case rf.Status == http.StatusBadRequest:
		problem.Send(w, problem.InvalidRequest, "")
	default:
		// The closed code says why, for the player's information panel
		// and the log (no title, no account); never free text from
		// upstream.
		pb.Logger.Info("a delivery refused", "why", rf.Why, "type", rf.Problem)
		t := problem.DeliveryRefused
		if rf.Problem == wire.ProblemTargetRefused {
			t = problem.TargetRefused
		}
		problem.Send(w, t, rf.Why)
	}
}

// serveDelivery serves what a delivery's stream holds: the file from
// disk, Overfin's master playlist, the media playlist, its segments.
func (s Stream) serveDelivery(w http.ResponseWriter, r *http.Request, st *playback.Stream, name string) {
	d, pb := st.Delivery, s.Playback
	switch {
	case name == "file" && d.Protocol == "file":
		if pb.Delivery == nil {
			problem.Send(w, problem.NotFound, "")
			return
		}
		f, err := pb.Delivery.OpenFile(r.Context(), d)
		if err != nil {
			problem.Send(w, problem.NotFound, "")
			return
		}
		defer f.Close()
		// While it flows, the playback is in use: a film played straight
		// is often one long download.
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		delivery.ServeFile(paced(ctx, st, pb.keepInUse(ctx, cancel, st, w)), r, d, f, st.Over())
	case d.Protocol != "hls":
		problem.Send(w, problem.NotFound, "")
	case name == "master.m3u8":
		writePlaylist(w, d.Master)
	case name == delivery.MediaPlaylist:
		writePlaylist(w, st.MediaPlaylist)
	default:
		segment, ok := st.File(name)
		if !ok {
			problem.Send(w, problem.NotFound, "")
			return
		}
		contentType := "video/mp4"
		if strings.HasSuffix(name, ".ts") {
			contentType = "video/mp2t"
		}
		// The Maker serves its segments from its folder.
		if pb.Delivery == nil {
			problem.Send(w, problem.NotFound, "")
			return
		}
		f, served, err := pb.Delivery.Segment(r.Context(), d, segment)
		switch {
		case !served:
			problem.Send(w, problem.NotFound, "")
			return
		case err == nil:
		case delivery.AsRefusal(err) != nil:
			why := delivery.AsRefusal(err).Why
			if why == "maker-failed" && st.Download() && !peerTicket(st) {
				// A download's conversion that failed is made again by
				// nothing under its ticket (its app reads on from where it
				// stopped, never far ahead): it ends now, its transcode
				// freed rather than held its 24 hours, and the app, told
				// as of any ended ticket, makes a new play (a new run).
				pb.Logger.Info("a download's conversion failed: the download ends", "playback", st.ID)
				pb.end(st, "stopped", "")
				if !st.Served() {
					// Nothing of it served: it counts in no day, as one
					// that didn't start (its start and record go).
					if err := pb.Library.Provisioner.Store.DeleteDownloadPlay(context.WithoutCancel(r.Context()), st.ID); err != nil {
						pb.Logger.Warn("could not forget a download that brought nothing", "playback", st.ID, "err", err)
					}
				}
				problem.Send(w, problem.TicketRefused, "")
				return
			}
			pb.Logger.Info("a segment refused: the server is busy", "why", why)
			problem.Send(w, problem.ServerBusy, "")
			return
		default:
			problem.Send(w, problem.NotFound, "")
			return
		}
		defer f.Close()
		if segment != "-1.mp4" {
			st.MarkServed() // the init segment alone is nothing of the media
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		w = paced(ctx, st, pb.keepInUse(ctx, cancel, st, w))
		w.Header().Set("Content-Type", contentType)
		// A range of a segment only for a paired server (MSFP); this
		// server's own players get them whole.
		if !peerTicket(st) {
			r.Header.Del("Range")
		}
		// Read until the playback ends (keepInUse cancels ctx then): the
		// rest of the segment doesn't go (rules 45, 49).
		http.ServeContent(w, r, "", time.Time{}, delivery.Stoppable(f, ctx.Done()))
	}
}

func writePlaylist(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", wire.HLSType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

// paced is w paced at a download's speed cap (st.Pace, MSFP Media
// fetching 4.3), all its reads together; w itself for any other
// playback. The body slows, never fails for its speed; it ends with ctx
// (the request, or the playback, ending).
func paced(ctx context.Context, st *playback.Stream, w http.ResponseWriter) http.ResponseWriter {
	if st.Pace == nil {
		return w
	}
	return &pacedWriter{ResponseWriter: w, ctx: ctx, pace: st.Pace}
}

// paceChunk is how many bytes of a download go at a time.
const paceChunk = 16 << 10

type pacedWriter struct {
	http.ResponseWriter
	ctx  context.Context
	pace *playback.Pacer
}

func (w *pacedWriter) Write(b []byte) (int, error) {
	sent := 0
	for len(b) > 0 {
		n := min(len(b), paceChunk)
		if err := w.pace.Take(w.ctx, n); err != nil {
			return sent, err
		}
		m, err := w.ResponseWriter.Write(b[:n])
		sent += m
		if err != nil {
			return sent, err
		}
		b = b[n:]
	}
	return sent, nil
}

func (w *pacedWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap gives http.ResponseController the writer underneath.
func (w *pacedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
