package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/overfin/server/internal/cursor"
	"github.com/overfin/server/internal/library"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/store"
)

// The profile's playback events, its History page (store.Event): each
// playback of a film or an episode that played 15 seconds at least, the
// last watched first. Every one is listed, a title the profile may no
// longer see too (its age or categories changed since, or it left the
// libraries), so that an account's owner can check what a kids profile
// watched; such a title comes without its page (linked false). A kids
// profile can't remove its events, as it can't clear its history.

// eventJSON is one event: its ID, when it was last watched, the title.
type eventJSON struct {
	ID     string               `json:"id"`
	At     string               `json:"at"`
	Title  library.TitleSummary `json:"title"`
	Linked bool                 `json:"linked"`
}

type eventPage struct {
	Items      []eventJSON `json:"items"`
	NextCursor string      `json:"nextCursor,omitempty"`
}

func eventID(id int64) string { return "event_" + strconv.FormatInt(id, 10) }

func parseEventID(s string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimPrefix(s, "event_"), 10, 64)
	return n, err == nil && n > 0 && strings.HasPrefix(s, "event_")
}

// playbackEvents lists the profile's events, a page at a time: the cursor
// is the last event of the page before (its time and ID), so a removal
// meanwhile skips none.
func (l Library) playbackEvents(w http.ResponseWriter, r *http.Request) {
	if !onlyParams(w, r, "limit", "cursor") {
		return
	}
	limit, ok := parseLimit(r.URL.Query().Get("limit"))
	if !ok {
		problem.Send(w, problem.InvalidRequest, "")
		return
	}
	p := l.active(w, r)
	if p == nil {
		return
	}
	var afterAt time.Time
	var afterID int64
	if c := r.URL.Query().Get("cursor"); c != "" {
		payload, err := cursor.Decode(l.CursorKey, cursorBinding(r, p.ID), c)
		var at int64
		if err != nil {
			problem.Send(w, problem.InvalidCursor, "")
			return
		}
		if _, err := fmt.Sscanf(string(payload), "e%d:%d", &at, &afterID); err != nil || afterID <= 0 {
			problem.Send(w, problem.InvalidCursor, "")
			return
		}
		afterAt = time.Unix(at, 0)
	}
	ctx := r.Context()
	events, err := l.Provisioner.Store.Events(ctx, p.ID, afterAt, afterID, limit+1)
	if err != nil {
		l.storeError(w, err)
		return
	}
	out := eventPage{Items: []eventJSON{}}
	if len(events) > limit {
		events = events[:limit]
		last := events[limit-1]
		out.NextCursor, _ = cursor.Encode(l.CursorKey, cursorBinding(r, p.ID), fmt.Appendf(nil, "e%d:%d", last.At.Unix(), last.ID))
	}
	if out.Items, err = l.eventLines(ctx, p, events); err != nil {
		l.storeError(w, err)
		return
	}
	writeOK(w, out)
}

// eventLines makes each event's line, its title as summaries has it,
// what the profile did with it included; one the profile may not see is
// there without that (linked false). An event whose title isn't known
// at all any more (a file no library has, never identified) is left out.
func (l Library) eventLines(ctx context.Context, p *store.Profile, events []store.Event) ([]eventJSON, error) {
	out := []eventJSON{}
	if len(events) == 0 {
		return out, nil
	}
	keys := make([]string, 0, len(events))
	for _, e := range events {
		keys = append(keys, e.Title)
	}
	shown, err := l.summaries(ctx, p, keys, false)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]library.TitleSummary, len(shown))
	for _, s := range shown {
		byID[s.ID] = s
	}
	infos, err := l.Provisioner.Store.TitleInfos(ctx, keys, today(), p.TextLanguage)
	if err != nil {
		return nil, err
	}
	for _, e := range events {
		line := eventJSON{ID: eventID(e.ID), At: e.At.UTC().Format(time.RFC3339)}
		if s, ok := byID[titleID(e.Title)]; ok {
			line.Title, line.Linked = s, true
		} else if t := infos[e.Title]; t != nil {
			line.Title = summaryOf(t)
		} else {
			continue
		}
		out = append(out, line)
	}
	return out, nil
}

// removePlaybackEvent removes one of the profile's events.
func (l Library) removePlaybackEvent(w http.ResponseWriter, r *http.Request) {
	if !onlyParams(w, r) {
		return
	}
	p := l.eventsOwner(w, r)
	if p == nil {
		return
	}
	id, ok := parseEventID(r.PathValue("id"))
	if !ok {
		problem.Send(w, problem.NotFound, "")
		return
	}
	found, err := l.Provisioner.Store.RemoveEvent(r.Context(), p.ID, id)
	if err != nil {
		l.storeError(w, err)
		return
	}
	if !found {
		problem.Send(w, problem.NotFound, "")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// removePlaybackEvents removes all of the profile's events; nothing else
// of its history (clearHistory is that).
func (l Library) removePlaybackEvents(w http.ResponseWriter, r *http.Request) {
	if !onlyParams(w, r) {
		return
	}
	p := l.eventsOwner(w, r)
	if p == nil {
		return
	}
	if err := l.Provisioner.Store.RemoveEvents(r.Context(), p.ID); err != nil {
		l.storeError(w, err)
		return
	}
	l.Logger.Info("a profile removed its playback events", "profile", l.Provisioner.LogID(p.ID))
	w.WriteHeader(http.StatusNoContent)
}

// eventsOwner is the active profile, when it may remove its events: a
// kids profile can't (its account's owner checks what it watched).
func (l Library) eventsOwner(w http.ResponseWriter, r *http.Request) *store.Profile {
	p := l.active(w, r)
	if p == nil {
		return nil
	}
	if p.Kind == "kids" {
		problem.Send(w, problem.OwnerOnly, "")
		return nil
	}
	return p
}

// streamEvent keeps the event of a live playback, as it reports or ends:
// how long it played so far (the registry's count). A paired server's
// viewer's is kept on their own server; a download's comes in its
// reports (downloadEvent).
func (pb Playback) streamEvent(ctx context.Context, s *playback.Stream) {
	if strings.HasPrefix(s.ProfileID, playback.PeerPrefix) || s.Download() {
		return
	}
	snap := pb.Tickets.Snapshot(s)
	if snap.Watched.Milliseconds() < store.EventMinMs {
		return
	}
	st := pb.Library.Provisioner.Store
	title, item := "", s.ItemID
	if s.Remote != nil {
		title, item = s.Remote.Key, ""
	} else {
		keys, err := st.TitleKeys(ctx, []string{s.ItemID})
		if err != nil {
			pb.Logger.Error("reading a playback's title failed", "playback", s.ID, "err", err)
			return
		}
		title = keys[s.ItemID]
	}
	if !eventTitle(title) {
		return
	}
	if err := st.StreamEvent(ctx, s.ProfileID, snap.Event, title, item, snap.Watched.Milliseconds(), time.Now()); err != nil {
		pb.Logger.Error("keeping a playback event failed", "playback", s.ID, "err", err)
	}
}

// downloadEvent keeps the event of a download's viewing, from one of its
// reports (store.DownloadEvent).
func (pb Playback) downloadEvent(ctx context.Context, d *store.DownloadPlay, title string, positionMs int64, at time.Time, ending bool) {
	if !eventTitle(title) {
		return
	}
	item := d.ItemID
	if d.Peer != "" {
		item = ""
	}
	if err := pb.Library.Provisioner.Store.DownloadEvent(ctx, d.ProfileID, d.ID, title, item, positionMs, at, ending); err != nil {
		pb.Logger.Error("keeping a download's playback event failed", "playback", d.ID, "err", err)
	}
}

// eventTitle says whether a title key is one events are kept for: a film
// or an episode, or a file never identified.
func eventTitle(key string) bool {
	r, ok := store.ParseTitleKey(key)
	return ok && (r.Kind == "movie" || r.Kind == "episode" || r.Kind == "item")
}
