package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/store"
)

// A download of a paired server's copy (MSFP Media playing 6): asked of
// that server as an MSFP play with purpose download (msfp.Engine.Play,
// the way watching asks), its bytes relayed by this server (rule 97), as
// for watching. Both sides' limits apply: this account's template's
// downloads (at once, a day, the speed cap, as for this server's own
// copies), checked first, then the pairing's on the paired server (rule
// 46: none unless its operator allows some). A refusal the paired server
// makes, or its silence, carries the detail "peer": the app tells which
// side refused by it (this server's own refusals carry none). The
// playback here is kept as an own copy's download is (store.DownloadPlay,
// its pairing and the engine's playback ID with it), tied to the profile
// that started it; its reports are passed on to the paired server, the
// late ones with their at (msfp.Engine.ReportOffline): there, its 30 days
// count from its own play. The copy's etag is the paired server's.

// peerCallTime bounds a call to a paired server made while the app
// waits: a download's play, a report passed on.
const peerCallTime = playback.PeerCallTime

// downloadPeerCopy starts a download of a paired server's copy of t: the
// one the request names, else the first (when this server has none). Not
// found when the title has no such copy (any more).
func (pb Playback) downloadPeerCopy(w http.ResponseWriter, r *http.Request, caller *Caller, t *store.TitleInfo, ask playAsk) {
	l, ctx, p := pb.Library, r.Context(), caller.Profile
	st := l.Provisioner.Store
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
	// This server's limits first: the paired server isn't asked (nor its
	// day's downloads spent) for a download refused here anyway. Checked
	// again, in the same writes, once it answered.
	tmpl := caller.Account.Template
	under := pb.Tickets.Where(func(s *playback.Stream) bool { return s.AccountID == p.AccountID && s.Download() })
	if len(under) >= tmpl.MaxDownloads {
		problem.Send(w, problem.StreamLimitReached, "")
		return
	}
	if tmpl.DownloadsPerDay > 0 {
		n, err := st.DownloadsSince(ctx, p.AccountID, time.Now().Add(-24*time.Hour))
		if err != nil {
			l.storeError(w, err)
			return
		}
		if n >= tmpl.DownloadsPerDay {
			problem.Send(w, problem.StreamLimitReached, "")
			return
		}
	}
	eng := pb.engine()
	if eng == nil {
		problem.Send(w, problem.NotFound, "")
		return
	}
	peer := pc.Source.Peer
	callCtx, cancel := context.WithTimeout(ctx, peerCallTime)
	got, err := eng.Play(callCtx, peer, msfp.PlayRequest{Title: pc.Source.Key, Purpose: wire.PurposeDownload,
		Delivery: ask.req.Delivery, Transcode: ask.req.Transcode, MaxBitrateKbps: ask.req.BitrateCap(pb.MaxBitrateKbps, 0),
		VersionID: pc.Copy.ID, AudioTrack: ask.req.AudioTrack})
	cancel()
	if err != nil {
		pb.Logger.Info("a paired server didn't start a download", "peer", peer, "err", err)
		sendPeerDownloadError(w, err)
		return
	}
	stop := func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), peerCallTime)
			defer cancel()
			eng.Stop(ctx, got.ID, -1)
		}()
	}
	if got.CopyChanged {
		pb.Logger.Info("a paired server's copy changed since its catalog was read", "peer", peer)
	}
	device := ask.device
	if device == "" {
		device = deviceName(r.UserAgent())
	}
	s := &playback.Stream{AccountID: p.AccountID, ProfileID: p.ID, SessionID: caller.Session.ID, Device: device,
		Reason: ask.reason, Purpose: wire.PurposeDownload,
		Pace:   playback.NewPacer(cmp.Or(tmpl.DownloadKbps, playback.DefaultDownloadKbps)),
		Remote: playback.NewRemote(peer, t.Ref.Key(), pc.Copy, got)}
	ended, err := pb.Tickets.Admit(s, 0, time.Now(), playback.Limits{MaxDownloads: tmpl.MaxDownloads}, device)
	if err != nil {
		stop()
		problem.Send(w, problem.StreamLimitReached, "")
		return
	}
	// Kept from now on, within the account's downloads of the day (in the
	// same write); one that doesn't start after all is forgotten.
	keep := context.WithoutCancel(ctx)
	ok, err := st.AddDownloadPlay(keep, store.DownloadPlay{ID: s.ID, AccountID: p.AccountID, ProfileID: p.ID,
		Title: t.Ref.Key(), CopyID: pc.ID, ETag: got.Etag, Method: got.Method, DurationMs: got.DurationMs,
		PlayedAt: time.Now(), Peer: peer, Remote: got.ID}, tmpl.DownloadsPerDay)
	if err != nil || !ok {
		pb.Tickets.Remove(s, "stopped", "", time.Now())
		stop()
		if err != nil {
			l.storeError(w, err)
			return
		}
		problem.Send(w, problem.StreamLimitReached, "")
		return
	}
	taken, gone := pb.Tickets.Begin(s, nil, nil, time.Now())
	for _, o := range append(ended, taken...) {
		pb.stopped(o, "taken-over")
	}
	if gone != nil {
		stop()
		if err := st.DeleteDownloadPlay(keep, s.ID); err != nil {
			pb.Logger.Warn("could not forget a download that didn't start", "playback", s.ID, "err", err)
		}
		sendEnded(w, gone)
		return
	}
	pb.Logger.Info("download started on a paired server", "playback", s.ID, "peer", peer, "method", got.Method)
	out := playJSON{PlayAnswer: wire.PlayAnswer{ID: s.ID, Ticket: s.Ticket, Protocol: got.Protocol, Method: got.Method,
		Etag: got.Etag, VersionID: pc.ID, AudioTrack: got.AudioTrack, Subtitles: got.Subtitles,
		ReadTitleAgain: got.CopyChanged, ProgressSeconds: ProgressSeconds}}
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

// sendPeerDownloadError answers a download a paired server didn't start,
// each refusal with the detail "peer" (the paired server's, not this
// server's): its pairing's downloads all used, or none allowed
// (stream-limit-reached); its transcodes all taken, no answer in time, or
// asked to wait (server-busy); the delivery or a target refused (the app
// asks for something else); the title gone there (gone) or the copy not
// found or changed (not-found: the app reads the title again); anything
// else, not available (not-playable).
func sendPeerDownloadError(w http.ResponseWriter, err error) {
	const peer = "peer"
	switch {
	case errors.Is(err, msfp.ErrStreamLimitReached):
		problem.Send(w, problem.StreamLimitReached, peer)
	case errors.Is(err, msfp.ErrServerBusy), errors.Is(err, msfp.ErrBackingOff), errors.Is(err, msfp.ErrUnreachable),
		errors.Is(err, msfp.ErrRateLimited), errors.Is(err, context.DeadlineExceeded):
		problem.Send(w, problem.ServerBusy, peer)
	case errors.Is(err, msfp.ErrDeliveryRefused):
		problem.Send(w, problem.DeliveryRefused, peer)
	case errors.Is(err, msfp.ErrTargetRefused):
		problem.Send(w, problem.TargetRefused, peer)
	case errors.Is(err, msfp.ErrGone):
		problem.Send(w, problem.Gone, peer)
	case errors.Is(err, msfp.ErrNotFound), errors.Is(err, msfp.ErrCopyChanged):
		problem.Send(w, problem.NotFound, peer)
	default:
		problem.Send(w, problem.NotPlayable, peer)
	}
}

// passReport passes a report on a paired server's copy's download on to
// that server, once kept here (downloadReport): one with at as a late
// report (msfp.Engine.ReportOffline: progress or stop with at, there
// for 30 days after its own play, the playback live or not); a live
// progress without at as watching's are (msfp.Engine.Progress, sent at
// its pace). A stop without at ends the download here, which stops it
// there (stopped). false when the paired server couldn't be reached in
// time: the app sends the report again later (here it changes nothing
// more). Any other failure (the pairing ended, its 30 days over there)
// is final: logged, the report kept here.
func (pb Playback) passReport(ctx context.Context, d *store.DownloadPlay, live *playback.Stream, call string, out wire.ReportOutcome,
	atSaid bool) bool {
	eng := pb.engine()
	if eng == nil || !out.HasPosition {
		return true
	}
	remote := d.Remote
	if live != nil && live.Remote != nil {
		remote = live.Remote.ID()
	}
	if !atSaid {
		if live != nil && live.Remote != nil && call == wire.CallProgress {
			eng.Progress(remote, out.PositionMs, out.Paused)
		}
		return true
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), peerCallTime)
	defer cancel()
	err := eng.ReportOffline(ctx, remote, msfp.OfflineReport{PositionMs: out.PositionMs, At: out.At, Stop: call == wire.CallStop})
	switch {
	case err == nil:
		return true
	case errors.Is(err, msfp.ErrServerBusy), errors.Is(err, msfp.ErrBackingOff), errors.Is(err, msfp.ErrUnreachable),
		errors.Is(err, msfp.ErrRateLimited), errors.Is(err, msfp.ErrPeerFailed), errors.Is(err, context.DeadlineExceeded):
		pb.Logger.Info("a download's report couldn't reach its paired server", "playback", d.ID, "peer", d.Peer, "err", err)
		return false
	}
	pb.Logger.Info("a paired server took no download's report", "playback", d.ID, "peer", d.Peer, "err", err)
	return true
}
