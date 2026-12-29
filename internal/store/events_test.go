package store

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/overfin/server/internal/seal"
)

func eventTitles(t *testing.T, s *Store, profileID string) []string {
	t.Helper()
	events, err := s.Events(context.Background(), profileID, time.Time{}, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range events {
		out = append(out, e.Title)
	}
	return out
}

// A download's viewings: each one an event, from its first report after a
// stop to the next stop, listed once it moved 15 seconds; a play that
// moves nothing (another profile's, a renewal) is none.
func TestDownloadEvents(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	now := time.Now().Truncate(time.Second)
	at := func(m int) time.Time { return now.Add(time.Duration(m) * time.Minute) }
	report := func(pos int64, m int, ending bool) {
		t.Helper()
		if err := s.DownloadEvent(ctx, prof.ID, "play_d", "movie/tmdb/949", "item1", pos, at(m), ending); err != nil {
			t.Fatal(err)
		}
	}
	// A play and a stop at once, where it is: nothing moved.
	report(600_000, 0, false)
	report(600_000, 0, true)
	if got := eventTitles(t, s, prof.ID); len(got) != 0 {
		t.Fatalf("nothing moved: %v", got)
	}
	// A viewing that moved 10 seconds: not yet; 20: listed, at its stop.
	report(0, 10, false)
	report(10_000, 11, false)
	if got := eventTitles(t, s, prof.ID); len(got) != 0 {
		t.Fatalf("10 seconds: %v", got)
	}
	report(20_000, 12, true)
	// The next viewing is another event.
	report(20_000, 30, false)
	report(3_000_000, 80, true)
	events, _ := s.Events(ctx, prof.ID, time.Time{}, 0, 50)
	if len(events) != 2 || !events[0].At.Equal(at(80)) || !events[1].At.Equal(at(12)) {
		t.Fatalf("two viewings: %+v", events)
	}
}

// Migration 188: each film's and episode's last real play kept before it
// is an event; a series' row, and a title never really played, isn't.
func TestEventsMigrated(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	now := time.Now().Truncate(time.Second)
	s.RecordPlay(ctx, prof.ID, "movie/tmdb/949", "item1", 0, true, now.Add(-time.Hour))
	s.RecordPlay(ctx, prof.ID, "series/tmdb/70523/s1/e1", "item2", 0, true, now)
	s.SetPlayed(ctx, prof.ID, map[string]string{"series/tmdb/70523": ""}, true, now)
	s.SetPlayed(ctx, prof.ID, map[string]string{"movie/tmdb/603": ""}, true, now)
	path := s.path
	if _, err := s.db.ExecContext(ctx, `DROP TABLE playback_events; ALTER TABLE users ADD COLUMN email_key TEXT; CREATE UNIQUE INDEX users_by_email_key ON users (email_key); PRAGMA user_version = 187`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	box, _ := seal.New(bytes.Repeat([]byte{9}, 32))
	again, err := Open(ctx, path, box)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if got := fmt.Sprint(eventTitles(t, again, prof.ID)); got != "[series/tmdb/70523/s1/e1 movie/tmdb/949]" {
		t.Errorf("after the migration: %s", got)
	}
}

// A title's events move with its key (a correction, TMDB merging two),
// each one kept; a history copied in makes an event of each film's and
// episode's last play.
func TestEventsMoveAndCopy(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	now := time.Now().Truncate(time.Second)
	s.StreamEvent(ctx, prof.ID, "play_a", "movie/tmdb/1", "item1", 60_000, now.Add(-time.Hour))
	s.StreamEvent(ctx, prof.ID, "play_b", "movie/tmdb/1", "item1", 60_000, now)
	if err := s.MoveGone(ctx, "movie", "1", "2", now); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(eventTitles(t, s, prof.ID)); got != "[movie/tmdb/2 movie/tmdb/2]" {
		t.Errorf("moved: %s", got)
	}

	_, other, _ := s.CreateAccount(ctx, "subject-2", owner("2"))
	if err := s.MergePersonal(ctx, other.ID, []Personal{
		{Title: "movie/tmdb/949", Played: true, LastPlayedAt: now},
		{Title: "series/tmdb/70523", Favorite: true, LastPlayedAt: now},
		{Title: "movie/tmdb/603", Favorite: true},
	}); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(eventTitles(t, s, other.ID)); got != "[movie/tmdb/949]" {
		t.Errorf("copied: %s", got)
	}
}
