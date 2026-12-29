package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/overfin/server/internal/seal"
)

// A download's playback is kept for its late reports: within the
// account's downloads of the day (a day's cap counting the last 24 hours,
// across restarts, as it's in the database), read back by its account
// only, forgotten when it never started, past its 30 days, and with its
// profile or account.
func TestDownloadPlays(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	acct, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	other, _, _ := s.CreateAccount(ctx, "subject-2", owner("2"))
	now := time.Unix(10_000_000, 0).UTC()
	play := func(id string, at time.Time) DownloadPlay {
		return DownloadPlay{ID: id, AccountID: acct.ID, ProfileID: prof.ID, Title: "movie/tmdb/949", ItemID: "item1", CopyID: "v1",
			ETag: "etag1", Method: "direct", DurationMs: 6_000_000, CreditsMs: 4_800_000, PlayedAt: at}
	}
	// Two a day: one 25 hours ago counts no more.
	for _, tc := range []struct {
		id   string
		at   time.Time
		kept bool
	}{{"play_old", now.Add(-25 * time.Hour), true}, {"play_a", now.Add(-time.Hour), true}, {"play_b", now, true}, {"play_c", now, false}} {
		if ok, err := s.AddDownloadPlay(ctx, play(tc.id, tc.at), 2); err != nil || ok != tc.kept {
			t.Errorf("%s: %v %v", tc.id, ok, err)
		}
	}
	// No daily cap.
	if ok, err := s.AddDownloadPlay(ctx, play("play_d", now), 0); err != nil || !ok {
		t.Errorf("no cap: %v %v", ok, err)
	}
	d, err := s.DownloadPlay(ctx, "play_b", acct.ID)
	if err != nil || d.ProfileID != prof.ID || d.CopyID != "v1" || d.ETag != "etag1" || d.Method != "direct" || d.CreditsMs != 4_800_000 ||
		!d.PlayedAt.Equal(now) || !d.LastAt.IsZero() {
		t.Fatalf("read back: %+v %v", d, err)
	}
	if _, err := s.DownloadPlay(ctx, "play_b", other.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another account's: %v", err)
	}
	// One that didn't start counts in no day.
	s.DeleteDownloadPlay(ctx, "play_d")
	if _, err := s.DownloadPlay(ctx, "play_d", acct.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("forgotten: %v", err)
	}
	// Past its 30 days, gone.
	if err := s.TrimDownloadPlays(ctx, now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DownloadPlay(ctx, "play_old", acct.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("trimmed: %v", err)
	}
	if all, _ := s.DownloadPlays(ctx, prof.ID); len(all) != 2 {
		t.Errorf("the profile's: %+v", all)
	}
	// With its profile.
	kid, _ := s.AddProfile(ctx, acct.ID, NewProfile{Name: "Kid", Kind: "standard"}, 5)
	k := play("play_kid", now)
	k.ProfileID = kid.ID
	s.AddDownloadPlay(ctx, k, 0)
	if err := s.DeleteProfile(ctx, acct.ID, kid.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DownloadPlay(ctx, "play_kid", acct.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("its profile deleted: %v", err)
	}
	// With its account.
	if err := s.DeleteAccount(ctx, acct.ID); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.DownloadPlays(ctx, prof.ID); len(all) != 0 {
		t.Errorf("its account deleted: %+v", all)
	}
}

// A download's reports, per playback: the latest at is kept, an older one
// ignored; a finished viewing counts once per at.
func TestDownloadReports(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	acct, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	now := time.Unix(10_000_000, 0).UTC()
	s.AddDownloadPlay(ctx, DownloadPlay{ID: "play_a", AccountID: acct.ID, ProfileID: prof.ID, ItemID: "i", CopyID: "v", ETag: "e",
		Method: "transcode", DurationMs: 1000, PlayedAt: now}, 0)
	for i, tc := range []struct {
		at              time.Time
		finished        bool
		kept, countDone bool
	}{
		{now.Add(time.Hour), false, true, false},
		{now.Add(time.Minute), false, false, false}, // older
		{now.Add(2 * time.Hour), true, true, true},
		{now.Add(2 * time.Hour), true, true, false}, // the same stop again
		{now.Add(3 * time.Hour), true, true, true},
		{now.Add(2 * time.Hour), true, false, false}, // an older stop
	} {
		kept, count, err := s.DownloadReport(ctx, "play_a", tc.at, tc.finished)
		if err != nil || kept != tc.kept || count != tc.countDone {
			t.Errorf("%d: kept %v counted %v %v", i, kept, count, err)
		}
	}
	if d, _ := s.DownloadPlay(ctx, "play_a", acct.ID); !d.LastAt.Equal(now.Add(3*time.Hour)) || !d.FinishedAt.Equal(now.Add(3*time.Hour)) {
		t.Errorf("kept: %+v", d)
	}
	if kept, _, err := s.DownloadReport(ctx, "play_none", now, false); kept || err != nil {
		t.Errorf("unknown: %v %v", kept, err)
	}
}

// A report older than the title's last play (a download's late report)
// leaves where the profile is, and when it last played it, as they are;
// finished, it still counts as watched once more. A newer one is kept.
func TestRecordPlayByTime(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	key := "movie/tmdb/949"
	at := time.Unix(10_000_000, 0).UTC()
	state := func() Personal {
		t.Helper()
		states, err := s.PersonalStates(ctx, prof.ID, []string{key})
		if err != nil {
			t.Fatal(err)
		}
		return states[key]
	}
	s.RecordPlay(ctx, prof.ID, key, "", 600_000, false, at)
	s.RecordPlay(ctx, prof.ID, key, "", 300_000, false, at.Add(-time.Hour))
	if st := state(); st.PositionMs != 600_000 || !st.LastPlayedAt.Equal(at) {
		t.Errorf("an older report: %+v", st)
	}
	s.RecordPlay(ctx, prof.ID, key, "", 0, true, at.Add(-2*time.Hour))
	if st := state(); st.PositionMs != 600_000 || !st.LastPlayedAt.Equal(at) || !st.Played || st.PlayCount != 1 {
		t.Errorf("an older finished viewing: %+v", st)
	}
	s.RecordPlay(ctx, prof.ID, key, "", 900_000, false, at.Add(time.Hour))
	if st := state(); st.PositionMs != 900_000 || !st.LastPlayedAt.Equal(at.Add(time.Hour)) {
		t.Errorf("a newer report: %+v", st)
	}
	s.RecordPlay(ctx, prof.ID, key, "", 0, true, at.Add(2*time.Hour))
	if st := state(); st.PositionMs != 0 || !st.LastPlayedAt.Equal(at.Add(2*time.Hour)) || st.PlayCount != 2 {
		t.Errorf("a newer finished viewing: %+v", st)
	}
}

// A download counts in its account's day however its profile goes: its
// record goes with the profile (rule 58), its start stays, so deleting a
// profile gives no download back; one that never started counts in no
// day.
func TestDownloadDayOutlivesProfile(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	acct, _, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	now := time.Now().UTC().Truncate(time.Second)
	two, _ := s.AddProfile(ctx, acct.ID, NewProfile{Name: "Two", Kind: "standard"}, 5)
	d := DownloadPlay{ID: "play_two", AccountID: acct.ID, ProfileID: two.ID, Title: "movie/tmdb/949", ItemID: "item1", CopyID: "v1",
		ETag: "etag1", Method: "direct", DurationMs: 6_000_000, PlayedAt: now}
	if ok, err := s.AddDownloadPlay(ctx, d, 1); !ok || err != nil {
		t.Fatalf("the day's one: %v %v", ok, err)
	}
	if err := s.DeleteProfile(ctx, acct.ID, two.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DownloadPlay(ctx, "play_two", acct.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the record, its profile deleted: %v", err)
	}
	three, _ := s.AddProfile(ctx, acct.ID, NewProfile{Name: "Three", Kind: "standard"}, 5)
	d.ID, d.ProfileID = "play_three", three.ID
	if ok, err := s.AddDownloadPlay(ctx, d, 1); ok || err != nil {
		t.Errorf("a second of the day, the first's profile deleted: %v %v", ok, err)
	}
	if n, err := s.DownloadsSince(ctx, acct.ID, now.Add(-24*time.Hour)); n != 1 || err != nil {
		t.Errorf("the day's: %d %v", n, err)
	}
	// One that never started counts in no day.
	d.ID = "play_four"
	if ok, _ := s.AddDownloadPlay(ctx, d, 2); !ok {
		t.Fatal("the day's second, of two")
	}
	if err := s.DeleteDownloadPlay(ctx, "play_four"); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.DownloadsSince(ctx, acct.ID, now.Add(-24*time.Hour)); n != 1 {
		t.Errorf("after one that didn't start: %d", n)
	}
	// Past their 30 days, starts go with the records.
	if err := s.TrimDownloadPlays(ctx, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.DownloadsSince(ctx, acct.ID, now.Add(-24*time.Hour)); n != 0 {
		t.Errorf("trimmed: %d", n)
	}
}

// Migration 187 on a database that kept downloads already: the day's so
// far keep counting.
func TestDownloadStartsMigrated(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	acct, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	now := time.Now().UTC().Truncate(time.Second)
	if ok, err := s.AddDownloadPlay(ctx, DownloadPlay{ID: "play_one", AccountID: acct.ID, ProfileID: prof.ID, Title: "movie/tmdb/949",
		ItemID: "item1", CopyID: "v1", ETag: "etag1", Method: "direct", DurationMs: 1, PlayedAt: now}, 0); !ok || err != nil {
		t.Fatal(ok, err)
	}
	path := s.path
	if _, err := s.db.ExecContext(ctx, `DROP TABLE download_starts; DROP TABLE playback_events; ALTER TABLE users ADD COLUMN email_key TEXT; CREATE UNIQUE INDEX users_by_email_key ON users (email_key); PRAGMA user_version = 186`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	box, _ := seal.New(bytes.Repeat([]byte{9}, 32))
	again, err := Open(ctx, path, box)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if n, err := again.DownloadsSince(ctx, acct.ID, now.Add(-24*time.Hour)); n != 1 || err != nil {
		t.Errorf("the day's after the migration: %d %v", n, err)
	}
}

// Downloads starting at once never take more of the day than it has.
func TestDownloadDayAtOnce(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	acct, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	now := time.Now().UTC()
	var wg sync.WaitGroup
	var kept atomic.Int32
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.AddDownloadPlay(ctx, DownloadPlay{ID: fmt.Sprintf("play_%d", i), AccountID: acct.ID, ProfileID: prof.ID,
				Title: "movie/tmdb/949", ItemID: "item1", CopyID: "v1", ETag: "e", Method: "direct", DurationMs: 1, PlayedAt: now}, 3)
			if err != nil {
				t.Error(err)
			}
			if ok {
				kept.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := kept.Load(); n != 3 {
		t.Errorf("kept %d of a day of 3", n)
	}
}
