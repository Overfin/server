package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/overfin/server/internal/library"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/store"
)

// What each profile does with each title is Overfin's to keep (SECURITY.md
// rule 58): playbacks record where it stopped and what it watched, and the
// profile marks titles watched or favorites itself.

// When a playback counts: under resumeFrom of a title, nothing is recorded
// (a peek); from there to watchedFrom, where it stopped; past watchedFrom,
// or at the end, it's watched once more, when the playback ends. A playback
// that was never before watchedFrom isn't: it's the restart of one that
// counted already (another audio track in the credits).
const (
	resumeFrom  = 0.05
	watchedFrom = 0.90
)

// record keeps where the profile is in the playback's title, at
// positionMs; ending says the playback is over (only then is a title
// watched).
func (pb Playback) record(ctx context.Context, s *playback.Stream, positionMs int64, ending bool) {
	// A paired server's viewer: what they watch is kept on their own
	// server, never here.
	if strings.HasPrefix(s.ProfileID, playback.PeerPrefix) {
		return
	}
	watched, ok := watchedMs(s)
	if !ok {
		return
	}
	duration := s.DurationMs()
	finished := false
	switch {
	case float64(positionMs)/float64(duration) < resumeFrom && positionMs < watched:
		return
	case positionMs >= watched:
		if !ending {
			return
		}
		// Past the mark from its start, or counted already by a playback
		// it replaced (another version's mark falling earlier).
		if snap := pb.Tickets.Snapshot(s); snap.EarliestTicks/10_000 >= watched || snap.Counted {
			return
		}
		finished = true
	}
	st := pb.Library.Provisioner.Store
	var err error
	if s.Remote != nil {
		err = pb.recordPeer(ctx, s.ProfileID, s.Remote.PeerID, s.Remote.Key, positionMs, finished, time.Now())
	} else {
		var keys map[string]string
		keys, err = st.TitleKeys(ctx, []string{s.ItemID})
		if err == nil {
			err = pb.recordItem(ctx, s.ProfileID, keys[s.ItemID], s.ItemID, positionMs, finished, time.Now())
		}
	}
	if err != nil {
		pb.Logger.Error("recording where a profile is in a title failed", "playback", s.ID, "err", err)
	}
}

// recordPeer records where a profile is in a title played from a paired
// server's copy, at a time: the title, without a copy here. A copy
// holding several episodes, as that server said (MSFP video, section 4.2:
// with): watched to the end, all of them are.
func (pb Playback) recordPeer(ctx context.Context, profileID, peer, title string, positionMs int64, finished bool, at time.Time) error {
	st := pb.Library.Provisioner.Store
	if err := st.RecordPlay(ctx, profileID, title, "", positionMs, finished, at); err != nil || !finished {
		return err
	}
	with, err := st.PeerWith(ctx, peer, title)
	if err != nil {
		return err
	}
	for _, key := range with {
		if err := st.RecordPlay(ctx, profileID, key, "", 0, true, at); err != nil {
			return err
		}
	}
	return nil
}

// recordItem records where a profile is in the title of one of this
// server's items, at a time (store.RecordPlay). A file holding several
// episodes, watched to the end: all of them are (where it stopped stays
// on its first).
func (pb Playback) recordItem(ctx context.Context, profileID, title, itemID string, positionMs int64, finished bool, at time.Time) error {
	st := pb.Library.Provisioner.Store
	if err := st.RecordPlay(ctx, profileID, title, itemID, positionMs, finished, at); err != nil || !finished {
		return err
	}
	more, err := st.RangeKeys(ctx, itemID)
	if err != nil {
		return err
	}
	for _, key := range more {
		if err := st.RecordPlay(ctx, profileID, key, "", 0, true, at); err != nil {
			return err
		}
	}
	return nil
}

// watchedMs is where a playback's title counts as watched (watchedMark).
func watchedMs(s *playback.Stream) (int64, bool) { return watchedMark(s.DurationMs(), s.CreditsMs) }

// watchedMark is where a copy of a length counts as watched: from its
// final credits when they're known (MSFP: its last outro, creditsMs),
// else past watchedFrom of its length; false without a length.
func watchedMark(duration, creditsMs int64) (int64, bool) {
	if duration <= 0 {
		return 0, false
	}
	watched := int64(float64(duration) * watchedFrom)
	if c := creditsMs; c > 0 && c < duration {
		watched = c
	}
	return watched, true
}

// userState is what the profile did with a title, as the API gives it.
func (l Library) userState(ctx context.Context, p *store.Profile, title string) (library.UserState, error) {
	states, err := l.Provisioner.Store.PersonalStates(ctx, p.ID, []string{title})
	if err != nil {
		return library.UserState{}, err
	}
	s := states[title]
	out := library.UserState{PositionMs: s.PositionMs, Played: s.Played, PlayCount: s.PlayCount, Favorite: s.Favorite}
	if !s.LastPlayedAt.IsZero() {
		out.LastPlayedAt = s.LastPlayedAt.UTC().Format(time.RFC3339)
	}
	return out, nil
}

func (l Library) storeError(w http.ResponseWriter, err error) {
	if errors.Is(err, context.Canceled) {
		return // the client left: nobody to answer, nothing wrong
	}
	l.Logger.Error("reading or writing a profile's titles failed", "err", err)
	problem.Send(w, problem.Internal, "")
}

// clearHistory forgets what the active profile did with every title. A
// kids profile can't (its account's owner manages it).
func (l Library) clearHistory(w http.ResponseWriter, r *http.Request) {
	if !onlyParams(w, r) {
		return
	}
	p := l.active(w, r)
	if p == nil {
		return
	}
	if p.Kind == "kids" {
		problem.Send(w, problem.OwnerOnly, "")
		return
	}
	if err := l.Provisioner.Store.ClearPersonal(r.Context(), p.ID); err != nil {
		l.storeError(w, err)
		return
	}
	l.Logger.Info("a profile cleared its history", "profile", l.Provisioner.LogID(p.ID))
	w.WriteHeader(http.StatusNoContent)
}
