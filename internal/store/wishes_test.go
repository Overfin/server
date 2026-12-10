package store

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func wishTitles(ws []Wish) []string {
	var out []string
	for _, w := range ws {
		out = append(out, w.Title)
	}
	return out
}

// A wishlist keeps the person's order: added at the end, moved, removed;
// a title already on it stays where it is.
func TestWishlistOrder(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, p, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	for _, title := range []string{"movie/tmdb/1", "series/tmdb/2", "series/tmdb/3/s2", "movie/tmdb/1"} {
		if err := s.AddWish(ctx, p.ID, title); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.Wishes(ctx, p.ID)
	if !slices.Equal(wishTitles(got), []string{"movie/tmdb/1", "series/tmdb/2", "series/tmdb/3/s2"}) || got[2].Position != 3 {
		t.Fatalf("added: %+v", got)
	}
	if err := s.OrderWishes(ctx, p.ID, []string{"series/tmdb/3/s2", "movie/tmdb/1", "series/tmdb/2"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"movie/tmdb/1", "movie/tmdb/1", "series/tmdb/2"}, {"movie/tmdb/9", "movie/tmdb/1", "series/tmdb/2"}} {
		if err := s.OrderWishes(ctx, p.ID, bad); !errors.Is(err, ErrWishOrder) {
			t.Errorf("order %v: %v", bad, err)
		}
	}
	// Some not named (the profile can't see them now): they keep their
	// places, the others share theirs. Order is s2, 1, 2; naming 2 then s2
	// leaves 1 in the middle.
	if err := s.OrderWishes(ctx, p.ID, []string{"series/tmdb/2", "series/tmdb/3/s2"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Wishes(ctx, p.ID); !slices.Equal(wishTitles(got), []string{"series/tmdb/2", "movie/tmdb/1", "series/tmdb/3/s2"}) {
		t.Errorf("with one not named: %v", wishTitles(got))
	}
	s.RemoveWish(ctx, p.ID, "movie/tmdb/1")
	got, _ = s.Wishes(ctx, p.ID)
	if !slices.Equal(wishTitles(got), []string{"series/tmdb/2", "series/tmdb/3/s2"}) || got[1].Position != 2 {
		t.Fatalf("after a removal: %+v", got)
	}
}

// A gap in the positions (a title TMDB merged into another wished for
// too goes, the ones after it staying): a new wish comes after the last,
// never beside it.
func TestWishAfterAGap(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, p, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	for _, title := range []string{"movie/tmdb/1", "movie/tmdb/2", "movie/tmdb/3"} {
		s.AddWish(ctx, p.ID, title)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM wishes WHERE title = 'movie/tmdb/2'`); err != nil {
		t.Fatal(err)
	}
	if err := s.AddWish(ctx, p.ID, "movie/tmdb/4"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Wishes(ctx, p.ID)
	if len(got) != 3 || got[2].Title != "movie/tmdb/4" || got[2].Position <= got[1].Position {
		t.Errorf("after a gap: %+v", got)
	}
}

func TestWishlistFull(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, p, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	for i := range MaxWishes {
		if err := s.AddWish(ctx, p.ID, "movie/tmdb/"+strconv.Itoa(i+1)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddWish(ctx, p.ID, "movie/tmdb/99999"); !errors.Is(err, ErrWishlistFull) {
		t.Fatalf("one too many: %v", err)
	}
	if err := s.AddWish(ctx, p.ID, "movie/tmdb/1"); err != nil {
		t.Fatalf("one already there: %v", err)
	}
}

// A series' seasons go on together or not at all: two places left, three
// seasons refused, none of them added.
func TestWishesAllOrNone(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, p, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	for i := range MaxWishes - 2 {
		if err := s.AddWish(ctx, p.ID, "movie/tmdb/"+strconv.Itoa(i+1)); err != nil {
			t.Fatal(err)
		}
	}
	seasons := []string{"series/tmdb/7/s1", "series/tmdb/7/s2", "series/tmdb/7/s3"}
	if err := s.AddWishes(ctx, p.ID, seasons); !errors.Is(err, ErrWishlistFull) {
		t.Fatalf("three in two places: %v", err)
	}
	if got, _ := s.Wishes(ctx, p.ID); len(got) != MaxWishes-2 {
		t.Errorf("%d wishes after a refusal, want %d", len(got), MaxWishes-2)
	}
	if err := s.AddWishes(ctx, p.ID, seasons[:2]); err != nil {
		t.Fatalf("two in two places: %v", err)
	}
	if got, _ := s.Wishes(ctx, p.ID); len(got) != MaxWishes || got[MaxWishes-1].Title != "series/tmdb/7/s2" {
		t.Errorf("after two: %d", len(got))
	}
}

// An arrived title leaves every wishlist it was on, into each profile's
// arrivals, told once; its state goes.
func TestWishArrives(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, a, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	_, b, _ := s.CreateAccount(ctx, "subject-2", owner("2"))
	s.AddWish(ctx, a.ID, "movie/tmdb/1")
	s.AddWish(ctx, a.ID, "movie/tmdb/2")
	s.AddWish(ctx, b.ID, "movie/tmdb/2")
	s.SetWishState(ctx, WishState{Title: "movie/tmdb/2", State: WishDownloading})
	profiles, err := s.ArriveWish(ctx, "movie/tmdb/2")
	slices.Sort(profiles)
	want := []string{a.ID, b.ID}
	slices.Sort(want)
	if err != nil || !slices.Equal(profiles, want) {
		t.Fatalf("arrived for %v, %v", profiles, err)
	}
	if got, _ := s.Wishes(ctx, a.ID); !slices.Equal(wishTitles(got), []string{"movie/tmdb/1"}) || got[0].Position != 1 {
		t.Fatalf("a's wishlist: %+v", got)
	}
	if states, _ := s.WishStates(ctx); len(states) != 0 {
		t.Fatalf("states: %v", states)
	}
	if got, _ := s.UnseenArrivals(ctx, b.ID); !slices.Equal(got, []string{"movie/tmdb/2"}) {
		t.Fatalf("b told: %v", got)
	}
	s.SeeArrivals(ctx, b.ID)
	if got, _ := s.UnseenArrivals(ctx, b.ID); len(got) != 0 {
		t.Fatalf("told twice: %v", got)
	}
	if got, _ := s.Arrivals(ctx, time.Now().Add(-time.Hour)); len(got) != 2 {
		t.Fatalf("arrivals for the score: %+v", got)
	}
}

// A title's state goes with its last wish, however it goes: removed, with
// its profile, with its account. The next person to wish for it starts
// from waiting, never from what was said for someone else.
func TestWishStateGoesWithTheLastWish(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, a, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	acctB, b, _ := s.CreateAccount(ctx, "subject-2", owner("2"))
	other, err := s.AddProfile(ctx, acctB.ID, NewProfile{Name: "Other", Kind: "standard"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{a.ID, b.ID} {
		s.AddWish(ctx, p, "movie/tmdb/1")
	}
	s.AddWish(ctx, other.ID, "movie/tmdb/2")
	s.AddWish(ctx, b.ID, "movie/tmdb/3")
	for _, title := range []string{"movie/tmdb/1", "movie/tmdb/2", "movie/tmdb/3"} {
		s.SetWishState(ctx, WishState{Title: title, State: WishDownloading})
	}
	has := func(title string) bool {
		states, err := s.WishStates(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, ok := states[title]
		return ok
	}
	// Another still wishes for it: kept.
	s.RemoveWish(ctx, a.ID, "movie/tmdb/1")
	if !has("movie/tmdb/1") {
		t.Fatal("state gone while b still wishes it")
	}
	s.RemoveWish(ctx, b.ID, "movie/tmdb/1")
	if has("movie/tmdb/1") {
		t.Error("state kept after its last wish was removed")
	}
	if err := s.DeleteProfile(ctx, acctB.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if has("movie/tmdb/2") {
		t.Error("state kept after its profile was deleted")
	}
	if err := s.DeleteAccount(ctx, acctB.ID); err != nil {
		t.Fatal(err)
	}
	if has("movie/tmdb/3") {
		t.Error("state kept after its account was deleted")
	}
}

// A profile whose wishing is off keeps its wishes, out of the turns.
func TestWishesOff(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	acct, p, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	s.AddWish(ctx, p.ID, "movie/tmdb/1")
	s.SetWishesOff(ctx, p.ID, true)
	if off, _ := s.WishesOff(ctx, p.ID); !off {
		t.Fatal("not off")
	}
	if all, _ := s.AllWishes(ctx); len(all) != 0 {
		t.Fatalf("in the turns while off: %+v", all)
	}
	s.SetWishesOff(ctx, p.ID, false)
	all, _ := s.AllWishes(ctx)
	if len(all) != 1 || all[0].AccountID != acct.ID {
		t.Fatalf("back on: %+v", all)
	}
	s.SpendWishTurn(ctx, acct.ID, p.ID)
	if turns, _ := s.WishTurns(ctx); turns[acct.ID].ProfileID != p.ID || time.Since(turns[acct.ID].At) > time.Minute {
		t.Fatalf("turns: %+v", turns)
	}
}

// Wishes weigh like requests: what's on a wishlist, and what arrived less
// than the kept days ago for a profile that hasn't watched it yet.
func TestWishesInTheValuation(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	acct, p, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	s.AddWish(ctx, p.ID, "movie/tmdb/1")
	s.AddWish(ctx, p.ID, "movie/tmdb/2")
	s.AddWish(ctx, p.ID, "movie/tmdb/3")
	s.ArriveWish(ctx, "movie/tmdb/2")
	s.ArriveWish(ctx, "movie/tmdb/3")
	s.RecordPlay(ctx, p.ID, "movie/tmdb/3", strings.Repeat("0", 32), 0, true, time.Now())
	requested := func(keptDays int) []string {
		t.Helper()
		f, err := s.ValuationFacts(ctx, time.Now(), nil, keptDays)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range f.Requests {
			if r.AccountID != acct.ID {
				t.Errorf("another account: %+v", r)
			}
			out = append(out, r.Title)
		}
		slices.Sort(out)
		return out
	}
	// The wish waiting, and the one that arrived unwatched; not the one
	// watched.
	if got := requested(60); !slices.Equal(got, []string{"movie/tmdb/1", "movie/tmdb/2"}) {
		t.Errorf("kept 60 days: %v", got)
	}
	// Once the kept days are over, an arrival weighs no more.
	if got := requested(0); !slices.Equal(got, []string{"movie/tmdb/1"}) {
		t.Errorf("not kept: %v", got)
	}
}

// A series' seasons follow each other, where its first one is, by season
// number; films keep their place.
func TestGroupedWishes(t *testing.T) {
	got := GroupedWishes([]string{"series/tmdb/1/s2", "movie/tmdb/9", "series/tmdb/5/s3", "series/tmdb/1/s1", "series/tmdb/5/s1"})
	want := []string{"series/tmdb/1/s1", "series/tmdb/1/s2", "movie/tmdb/9", "series/tmdb/5/s1", "series/tmdb/5/s3"}
	if !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
}

// A title several accounts wished for spends each one's turn when it's
// fetched: an account once, on its profile whose wish is highest.
func TestSpendWishTurns(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ann, a1, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	a2, err := s.AddProfile(ctx, ann.ID, NewProfile{Name: "Second", Kind: "standard"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	bob, b1, _ := s.CreateAccount(ctx, "subject-2", owner("2"))
	_, c1, _ := s.CreateAccount(ctx, "subject-3", owner("3"))
	s.AddWish(ctx, a1.ID, "movie/tmdb/9")
	s.AddWish(ctx, a1.ID, "movie/tmdb/1")
	s.AddWish(ctx, a2.ID, "movie/tmdb/1")
	s.AddWish(ctx, b1.ID, "movie/tmdb/1")
	s.AddWish(ctx, c1.ID, "movie/tmdb/2")
	n, err := s.SpendWishTurns(ctx, wishesFor(t, s, "movie/tmdb/1"), WishTurnOf{}, WishState{Title: "movie/tmdb/1"})
	if err != nil || n != 2 {
		t.Fatalf("%d accounts, %v", n, err)
	}
	turns, _ := s.WishTurns(ctx)
	if len(turns) != 2 || turns[ann.ID].ProfileID != a2.ID || turns[bob.ID].ProfileID != b1.ID {
		t.Fatalf("turns: %+v", turns)
	}
	// Fetched on the first profile's turn: that turn is recorded as the
	// first profile's, whatever the other's wish's place, so the account's
	// next turn goes to the other profile.
	s.AddWish(ctx, a1.ID, "movie/tmdb/3")
	s.AddWish(ctx, a2.ID, "movie/tmdb/3")
	if _, err := s.SpendWishTurns(ctx, wishesFor(t, s, "movie/tmdb/3"), WishTurnOf{AccountID: ann.ID, ProfileID: a1.ID}, WishState{Title: "movie/tmdb/3"}); err != nil {
		t.Fatal(err)
	}
	if turns, _ := s.WishTurns(ctx); turns[ann.ID].ProfileID != a1.ID {
		t.Errorf("the turn's profile: %+v", turns[ann.ID])
	}
}

// wishesFor are the wishes for title turns are taken among.
func wishesFor(t *testing.T, s *Store, title string) []Wish {
	t.Helper()
	all, err := s.AllWishes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []Wish
	for _, w := range all {
		if w.Title == title {
			out = append(out, w)
		}
	}
	return out
}
