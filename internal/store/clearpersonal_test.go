package store

import (
	"context"
	"testing"
	"time"
)

// Clearing a profile's state is all or nothing: cut short, nothing of it
// is gone.
func TestClearPersonalAllOrNothing(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	if err := s.SetNotInterested(ctx, prof.ID, "movie/tmdb/1", true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordPlay(ctx, prof.ID, "movie/tmdb/2", "", 60_000, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TEMP TRIGGER refuse BEFORE DELETE ON profile_titles BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearPersonal(ctx, prof.ID); err == nil {
		t.Fatal("cleared, the last table refusing")
	}
	if got, err := s.NotInterested(ctx, prof.ID); err != nil || !got["movie/tmdb/1"] {
		t.Errorf("half cleared: not interested %v %v", got, err)
	}
	if _, err := s.db.ExecContext(ctx, `DROP TRIGGER refuse`); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearPersonal(ctx, prof.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.NotInterested(ctx, prof.ID); len(got) != 0 {
		t.Errorf("not cleared: %v", got)
	}
}

// The audio and subtitles a profile chose for each title go with its
// history: they'd still show what it watched.
func TestClearPersonalTracks(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	if err := s.SetTitleAudio(ctx, prof.ID, "movie/tmdb/2", "fr"); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearPersonal(ctx, prof.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.AllTitleTracks(ctx, prof.ID); err != nil || len(got) != 0 {
		t.Errorf("tracks kept: %v %v", got, err)
	}
}
