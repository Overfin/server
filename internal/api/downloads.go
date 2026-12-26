package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/store"
)

// Downloads' reports (MSFP Media playing 3, 4 and 6). A download's
// playback is its profile's, kept 30 days after its play
// (store.DownloadPlay): what the profile watches of the copy, offline
// or from the device online, comes as progress and stop with at, on that
// playback, from any session of the account (the app's session may
// change in 30 days), whatever profile it is on, or none; in kids mode,
// only for its own profile. While the download is under way they are
// live reports; once it ended (stopped, its 24 hours past, a restart),
// late ones: kept with at for 30 days after the play, the playback still
// ended; without at, as for any ended playback (progress 410, stop
// unchanged). Per playback, the latest at wins: an older one is ignored.
// A paired server's copy's download records its reports here too, and
// passes them on to that server (peerdownload.go).
// What a report keeps of the title is recorded by its time
// (store.RecordPlay): one older than the title's last play leaves where
// the profile is as it is, and a finished viewing counts once per at.

// reportRequest is a progress's or a stop's body: where the viewer is,
// whether paused (progress), and when it was there (at, Unix seconds;
// absent: now).
type reportRequest struct {
	PositionMs *int64 `json:"positionMs"`
	Paused     bool   `json:"paused"`
	At         *int64 `json:"at"`
}

// readReport reads a report's body, its position and at within MSFP's
// bounds (at: 30 days before now to 5 minutes after); false: malformed.
func readReport(r *http.Request, now time.Time) (reportRequest, bool) {
	var req reportRequest
	if !decode(r, &req) {
		return req, false
	}
	if p := req.PositionMs; p != nil && (*p < 0 || *p > maxPositionMs) {
		return req, false
	}
	if at := req.At; at != nil && (*at < now.Add(-wire.AtBefore).Unix() || *at > now.Add(wire.AtAfter).Unix()) {
		return req, false
	}
	return req, true
}

// position is where the report says the viewer is, 0 when it doesn't.
func (req reportRequest) position() int64 {
	if req.PositionMs == nil {
		return 0
	}
	return *req.PositionMs
}

// downloadReport answers a report (call: progress or stop) on one of the
// account's downloads; false, having answered nothing, when the ID names
// none of them that this session may report on: the caller answers it as
// any other playback's.
func (pb Playback) downloadReport(w http.ResponseWriter, r *http.Request, c *Caller, call string, req reportRequest, now time.Time) bool {
	ctx := r.Context()
	id := r.PathValue("id")
	st := pb.Library.Provisioner.Store
	d, err := st.DownloadPlay(ctx, id, c.Account.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return false
	case err != nil:
		pb.Library.storeError(w, err)
		return true
	}
	if c.Session.LoginKids && (c.Profile == nil || c.Profile.ID != d.ProfileID) {
		return false // kids mode: another profile's is as unknown
	}
	state := wire.PlaybackState{State: wire.StateEnded, Purpose: wire.PurposeDownload, PlayedAt: d.PlayedAt, LastAt: d.LastAt}
	live, ok := pb.Tickets.Find(id, now)
	if ok && live.AccountID == d.AccountID && live.Download() {
		state.State = wire.StateActive
	} else {
		live = nil
	}
	rep := wire.Report{ID: id, At: now, Paused: req.Paused}
	if req.PositionMs != nil {
		rep.PositionMs, rep.HasPosition = *req.PositionMs, true
	}
	if req.At != nil {
		rep.At, rep.AtSaid = time.Unix(*req.At, 0), true
	}
	// Its play is kept in whole seconds: the 30 days' last second is
	// taken whole (MSFP Media playing 6: "that last second included").
	out, err := state.Apply(call, rep, now.Truncate(time.Second))
	if err != nil {
		var rf *wire.PlayRefusal
		if errors.As(err, &rf) && rf.Status == http.StatusGone {
			problem.Send(w, problem.PlaybackStopped, "")
		} else {
			problem.Send(w, problem.InvalidRequest, "")
		}
		return true
	}
	recorded := out.Effect == wire.EffectRecorded || out.Effect == wire.EffectRecordedAndEnded
	if recorded && out.HasPosition {
		// The playback's order is by its at as sent; what the title keeps,
		// at most now: a device's clock ahead (at up to 5 minutes after
		// the server's) would leave the title's live reports older.
		played := out.At
		if played.After(now) {
			played = now
		}
		pb.recordDownload(ctx, d, out.PositionMs, out.At, played, call == wire.CallStop)
	}
	// A paired server's copy: the report goes on to it (passReport),
	// before the download ends here (which stops it there).
	reached := true
	if d.Peer != "" && recorded {
		reached = pb.passReport(ctx, d, live, call, out, rep.AtSaid)
	}
	if live != nil && (out.Effect == wire.EffectRecordedAndEnded || out.Effect == wire.EffectEnded) {
		pb.end(live, "stopped", "")
	}
	if !reached {
		// Kept here; the paired server is to be told still: the app sends
		// it again (here, the same report changes nothing more).
		problem.Send(w, problem.ServerBusy, "peer")
		return true
	}
	w.WriteHeader(http.StatusNoContent)
	return true
}

// downloadTracks keeps the audio or the subtitles chosen while watching a
// download's copy from the device (chooseTracks), on the download's
// playback: taken as its reports are, from any session of the account,
// on whatever profile or none (in kids mode, only for its own profile),
// for 30 days after its play, and kept for the profile that downloaded,
// by the languages of the copy downloaded. A paired server's copy keeps
// nothing (its tracks are known there only). false, having answered
// nothing, when the ID names none of the account's downloads that this
// session may tell.
func (pb Playback) downloadTracks(w http.ResponseWriter, r *http.Request, c *Caller, audio, subtitle *string) bool {
	ctx := r.Context()
	st := pb.Library.Provisioner.Store
	d, err := st.DownloadPlay(ctx, r.PathValue("id"), c.Account.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return false
	case err != nil:
		pb.Library.storeError(w, err)
		return true
	}
	if c.Session.LoginKids && (c.Profile == nil || c.Profile.ID != d.ProfileID) {
		return false // kids mode: another profile's is as unknown
	}
	if time.Now().Truncate(time.Second).After(d.PlayedAt.Add(wire.LateReports)) {
		problem.Send(w, problem.PlaybackStopped, "")
		return true
	}
	ref, ok := store.ParseTitleKey(d.Title)
	if d.Peer != "" || d.ItemID == "" || !ok {
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	copies, err := st.ItemCopies(ctx, d.ItemID)
	if err != nil {
		pb.Library.storeError(w, err)
		return true
	}
	for _, cp := range copies {
		if cp.CopyID == d.CopyID {
			if err := pb.keepCopyTracks(ctx, d.ProfileID, tracksKey(ref), cp.Facts, audio, subtitle); err != nil {
				pb.Library.storeError(w, err)
				return true
			}
			break
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return true
}

// recordDownload keeps where a download's report says its profile is in
// the title, at its time (at; played, the time the title keeps): the latest at of the playback only
// (store.DownloadReport), and by the same marks as a live playback's
// (record): under resumeFrom, a peek, nothing; past the title's watched
// mark, nothing until the viewing ends (stop), then watched once more,
// once for that at. A download's reports say nothing of where a viewing
// began: one that stops past the mark is a viewing finished.
func (pb Playback) recordDownload(ctx context.Context, d *store.DownloadPlay, positionMs int64, at, played time.Time, ending bool) {
	// The report is answered: a client leaving now doesn't undo it.
	ctx = context.WithoutCancel(ctx)
	st := pb.Library.Provisioner.Store
	watched, ok := watchedMark(d.DurationMs, d.CreditsMs)
	finished := ending && ok && positionMs >= watched
	kept, count, err := st.DownloadReport(ctx, d.ID, at, finished)
	switch {
	case err != nil:
		pb.Logger.Error("keeping a download's report failed", "playback", d.ID, "err", err)
		return
	case !kept:
		return
	}
	title := d.Title
	if title == "" {
		keys, err := st.TitleKeys(ctx, []string{d.ItemID})
		if err != nil {
			pb.Logger.Error("reading a download's title failed", "playback", d.ID, "err", err)
			return
		}
		title = keys[d.ItemID]
	}
	pb.downloadEvent(ctx, d, title, positionMs, played, ending)
	switch {
	case !ok:
		return
	case finished && !count:
		return // that viewing counted already
	case !finished && (positionMs >= watched || float64(positionMs)/float64(d.DurationMs) < resumeFrom):
		return
	}
	if d.Peer != "" {
		// A paired server's copy: the title, without a copy here.
		if err := pb.recordPeer(ctx, d.ProfileID, d.Peer, d.Title, positionMs, finished, played); err != nil {
			pb.Logger.Error("recording where a profile is in a title failed", "playback", d.ID, "err", err)
		}
		return
	}
	if err := pb.recordItem(ctx, d.ProfileID, title, d.ItemID, positionMs, finished, played); err != nil {
		pb.Logger.Error("recording where a profile is in a title failed", "playback", d.ID, "err", err)
	}
}
