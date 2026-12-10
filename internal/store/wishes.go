package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

// Wishlists (migration 078): each profile's titles to get, in its own
// order, and what Overfin needs to take turns between accounts.

// MaxWishes caps one profile's wishlist.
const MaxWishes = 200

var (
	// ErrWishlistFull: the profile has MaxWishes wishes already.
	ErrWishlistFull = errors.New("store: the wishlist is full")
	// ErrWishOrder: a new order isn't the wishlist's titles, each once.
	ErrWishOrder = errors.New("store: not the wishlist's titles")
)

// Wish is one of a profile's wished titles: a film or a season, by its
// key. A series is wished for season by season; its seasons stay together
// on the wishlist (GroupWishes).
type Wish struct {
	AccountID string
	ProfileID string
	Title     string
	// Position is the person's order, 1 first.
	Position int
	Added    time.Time
}

// Wishes lists a profile's wishes, in its order.
func (s *Store) Wishes(ctx context.Context, profileID string) ([]Wish, error) {
	return s.wishes(ctx, `WHERE w.profile_id = ?`, profileID)
}

// AllWishes lists every profile's wishes, but for profiles whose wishing
// is switched off: what the turns are taken among.
func (s *Store) AllWishes(ctx context.Context) ([]Wish, error) {
	return s.wishes(ctx, `WHERE w.profile_id NOT IN (SELECT profile_id FROM wish_off)`)
}

// EveryWish lists every profile's wishes, those whose wishing is off
// too: what the valuation counts.
func (s *Store) EveryWish(ctx context.Context) ([]Wish, error) {
	return s.wishes(ctx, ``)
}

func (s *Store) wishes(ctx context.Context, where string, args ...any) ([]Wish, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT p.account_id, w.profile_id, w.title, w.position, w.added_at
		FROM wishes w JOIN profiles p ON p.id = w.profile_id `+where+` ORDER BY w.profile_id, w.position`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Wish
	for rows.Next() {
		var w Wish
		var added int64
		if err := rows.Scan(&w.AccountID, &w.ProfileID, &w.Title, &w.Position, &added); err != nil {
			return nil, err
		}
		w.Added = time.Unix(added, 0)
		out = append(out, w)
	}
	return out, rows.Err()
}

// AddWish puts a title at the end of a profile's wishlist; one already on
// it stays where it is.
func (s *Store) AddWish(ctx context.Context, profileID, title string) error {
	return s.AddWishes(ctx, profileID, []string{title})
}

// AddWishes puts titles at the end of a profile's wishlist, in order (a
// series' seasons): all of them or, when the list hasn't room for those
// not on it yet, none (ErrWishlistFull). One already on it stays where it
// is.
func (s *Store) AddWishes(ctx context.Context, profileID string, titles []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// After the last: positions may have a gap (a title TMDB merged into
	// another wished for too left), so not at the count's.
	var n, last int
	if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(max(position), 0) FROM wishes WHERE profile_id = ?`,
		profileID).Scan(&n, &last); err != nil {
		return err
	}
	var add []string
	for _, title := range titles {
		title = s.CurrentKey(ctx, title)
		var there bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM wishes WHERE profile_id = ? AND title = ?)`,
			profileID, title).Scan(&there); err != nil {
			return err
		}
		if !there && !slices.Contains(add, title) {
			add = append(add, title)
		}
	}
	if len(add) == 0 {
		return nil
	}
	if n+len(add) > MaxWishes {
		return ErrWishlistFull
	}
	for i, title := range add {
		if _, err := tx.ExecContext(ctx, `INSERT INTO wishes (profile_id, title, position, added_at) VALUES (?, ?, ?, ?)`,
			profileID, title, last+1+i, s.now().Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RemoveWish takes a title off a profile's wishlist; the ones after it
// move up.
func (s *Store) RemoveWish(ctx context.Context, profileID, title string) error {
	title = s.CurrentKey(ctx, title)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var pos int
	err = tx.QueryRowContext(ctx, `DELETE FROM wishes WHERE profile_id = ? AND title = ? RETURNING position`, profileID, title).Scan(&pos)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE wishes SET position = position - 1 WHERE profile_id = ? AND position > ?`,
		profileID, pos); err != nil {
		return err
	}
	return tx.Commit()
}

// wishGroup is what a wish moves with on a wishlist: a season, its
// series' other seasons; a film, itself alone.
func wishGroup(title string) string {
	if r, ok := ParseTitleKey(title); ok && r.Kind == "season" {
		return r.Series().Key()
	}
	return title
}

// GroupWishes keeps a series' seasons together on a profile's wishlist,
// where its first one is, by season number; everything else keeps its
// place.
func (s *Store) GroupWishes(ctx context.Context, profileID string) error {
	list, err := s.Wishes(ctx, profileID)
	if err != nil {
		return err
	}
	titles := make([]string, len(list))
	for i, w := range list {
		titles[i] = w.Title
	}
	grouped := GroupedWishes(titles)
	if slices.Equal(grouped, titles) {
		return nil
	}
	return s.OrderWishes(ctx, profileID, grouped)
}

// GroupedWishes orders titles so that a series' seasons follow each other,
// where its first one is, by season number: a series moves as a whole,
// its seasons never on their own.
func GroupedWishes(titles []string) []string {
	var groups []string
	members := map[string][]string{}
	for _, t := range titles {
		g := wishGroup(t)
		if _, seen := members[g]; !seen {
			groups = append(groups, g)
		}
		members[g] = append(members[g], t)
	}
	out := make([]string, 0, len(titles))
	for _, g := range groups {
		seasons := members[g]
		slices.SortStableFunc(seasons, func(a, b string) int {
			ra, _ := ParseTitleKey(a)
			rb, _ := ParseTitleKey(b)
			return ra.Season - rb.Season
		})
		out = append(out, seasons...)
	}
	return out
}

// OrderWishes sets a profile's order: titles are its wishlist's, each once.
// Those it doesn't name (wishes the profile can't see now: an age lowered,
// a genre left out) keep their places; the ones named take the places
// they held between them, in the order given.
func (s *Store) OrderWishes(ctx context.Context, profileID string, titles []string) error {
	titles = s.currentKeyList(ctx, titles)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT title, position FROM wishes WHERE profile_id = ? ORDER BY position, title`, profileID)
	if err != nil {
		return err
	}
	held := map[string]int{}
	var all []string
	for rows.Next() {
		var title string
		var position int
		if err := rows.Scan(&title, &position); err != nil {
			rows.Close()
			return err
		}
		held[title] = position
		all = append(all, title)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	seen := make(map[string]bool, len(titles))
	for _, title := range titles {
		if _, ok := held[title]; !ok || seen[title] {
			return ErrWishOrder
		}
		seen[title] = true
	}
	// The places the named ones hold now, in order: theirs to share.
	var places []int
	for i, title := range all {
		if seen[title] {
			places = append(places, i+1)
		}
	}
	for i, title := range all {
		if !seen[title] {
			if _, err := tx.ExecContext(ctx, `UPDATE wishes SET position = ? WHERE profile_id = ? AND title = ?`, i+1, profileID, title); err != nil {
				return err
			}
		}
	}
	for i, title := range titles {
		if _, err := tx.ExecContext(ctx, `UPDATE wishes SET position = ? WHERE profile_id = ? AND title = ?`, places[i], profileID, title); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// WishedTitles lists every title someone wished, once each.
func (s *Store) WishedTitles(ctx context.Context) ([]string, error) {
	return s.strings(ctx, `SELECT DISTINCT title FROM wishes ORDER BY title`)
}

func (s *Store) strings(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Wish states: what the fetcher last said of a title.
const (
	WishUnreleased  = "unreleased"
	WishNotFound    = "notfound"
	WishDownloading = "downloading"
)

// WishState is what the fetcher last said of a wished title. A title
// without one is waiting.
type WishState struct {
	Title string
	State string
	// ReleaseOn is when an unreleased title comes out (YYYY-MM-DD), if
	// known; NextTry, when one not found is tried again.
	ReleaseOn string
	NextTry   time.Time
	Updated   time.Time
}

// WishStates returns every wished title's state, by title.
func (s *Store) WishStates(ctx context.Context) (map[string]WishState, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT title, state, coalesce(release_on, ''), coalesce(next_try, 0), updated_at FROM wish_states`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]WishState{}
	for rows.Next() {
		var st WishState
		var next, updated int64
		if err := rows.Scan(&st.Title, &st.State, &st.ReleaseOn, &next, &updated); err != nil {
			return nil, err
		}
		if next > 0 {
			st.NextTry = time.Unix(next, 0)
		}
		st.Updated = time.Unix(updated, 0)
		out[st.Title] = st
	}
	return out, rows.Err()
}

// SetWishState keeps what the fetcher said of a title; an empty state
// makes it waiting again.
func (s *Store) SetWishState(ctx context.Context, st WishState) error {
	return s.setWishState(ctx, s.db, st)
}

func (s *Store) setWishState(ctx context.Context, db execer, st WishState) error {
	if st.State == "" {
		_, err := db.ExecContext(ctx, `DELETE FROM wish_states WHERE title = ?`, st.Title)
		return err
	}
	var release, next any
	if st.ReleaseOn != "" {
		release = st.ReleaseOn
	}
	if !st.NextTry.IsZero() {
		next = st.NextTry.Unix()
	}
	_, err := db.ExecContext(ctx, `INSERT INTO wish_states (title, state, release_on, next_try, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (title) DO UPDATE SET state = excluded.state, release_on = excluded.release_on,
			next_try = excluded.next_try, updated_at = excluded.updated_at`,
		st.Title, st.State, release, next, s.now().Unix())
	return err
}

// WishTurn is when an account last had its turn, and whose wish went.
type WishTurn struct {
	At        time.Time
	ProfileID string
}

// WishTurns returns every account's last turn, by account.
func (s *Store) WishTurns(ctx context.Context) (map[string]WishTurn, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT account_id, turn_at, coalesce(profile_id, '') FROM wish_turns`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]WishTurn{}
	for rows.Next() {
		var account string
		var at int64
		var t WishTurn
		if err := rows.Scan(&account, &at, &t.ProfileID); err != nil {
			return nil, err
		}
		t.At = time.Unix(0, at) // nanoseconds: several turns go in a second
		out[account] = t
	}
	return out, rows.Err()
}

// WishTurnOf is whose turn a title was fetched on: an account, one of
// its profiles; empty when it wasn't anyone's in particular.
type WishTurnOf struct{ AccountID, ProfileID string }

// SpendWishTurn records that an account's turn went, on a profile's wish.
func (s *Store) SpendWishTurn(ctx context.Context, accountID, profileID string) error {
	return s.spendWishTurn(ctx, s.db, accountID, profileID)
}

func (s *Store) spendWishTurn(ctx context.Context, db execer, accountID, profileID string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO wish_turns (account_id, turn_at, profile_id) VALUES (?, ?, ?)
		ON CONFLICT (account_id) DO UPDATE SET turn_at = excluded.turn_at, profile_id = excluded.profile_id`,
		accountID, s.now().UnixNano(), profileID)
	return err
}

// SpendWishTurns spends the turn of every account that wished for a title,
// when it's fetched: each got it, so the others go next. ws are the wishes
// for it that turns are taken among (of profiles whose wishing is on, that
// may see it): an account whose only wishers are off or can't see it was
// never offered it, and keeps its turn. An account whose profiles wished it
// spends one turn, on the profile whose wish is highest; the account whose
// turn it was (turn), on the profile whose turn it was, so its next turn
// goes to its next profile. The title's new state, st, is kept with them,
// in one transaction: all or nothing. It reports how many accounts did.
func (s *Store) SpendWishTurns(ctx context.Context, ws []Wish, turn WishTurnOf, st WishState) (int, error) {
	ws = slices.Clone(ws)
	slices.SortFunc(ws, func(a, b Wish) int {
		return cmp.Or(cmp.Compare(a.AccountID, b.AccountID), cmp.Compare(a.Position, b.Position), cmp.Compare(a.ProfileID, b.ProfileID))
	})
	var accounts, profiles []string
	for _, w := range ws {
		if len(accounts) == 0 || accounts[len(accounts)-1] != w.AccountID {
			accounts, profiles = append(accounts, w.AccountID), append(profiles, w.ProfileID)
		}
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for i := range accounts {
			if accounts[i] == turn.AccountID && turn.ProfileID != "" {
				profiles[i] = turn.ProfileID
			}
			if err := s.spendWishTurn(ctx, tx, accounts[i], profiles[i]); err != nil {
				return err
			}
		}
		return s.setWishState(ctx, tx, st)
	})
	if err != nil {
		return 0, err
	}
	return len(accounts), nil
}

// ArriveWish settles a title that arrived: it leaves every wishlist it
// was on, into each profile's arrivals, and its state goes. It returns
// those profiles.
func (s *Store) ArriveWish(ctx context.Context, title string) ([]string, error) {
	return s.ArriveWishFor(ctx, title, true)
}

// ArriveWishFor is ArriveWish, kids profiles' wishes left out unless
// kidsToo: a title only paired servers the operator doesn't trust hold
// has arrived for others, not for them (catalog.TrustedOnly). Its state
// goes with its last wish.
func (s *Store) ArriveWishFor(ctx context.Context, title string, kidsToo bool) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT w.profile_id, w.position FROM wishes w JOIN profiles p ON p.id = w.profile_id
		WHERE w.title = ? AND (? OR p.kind != 'kids')`, title, kidsToo)
	if err != nil {
		return nil, err
	}
	type spot struct {
		profile  string
		position int
	}
	var spots []spot
	for rows.Next() {
		var sp spot
		if err := rows.Scan(&sp.profile, &sp.position); err != nil {
			rows.Close()
			return nil, err
		}
		spots = append(spots, sp)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	now := s.now().Unix()
	var profiles []string
	for _, sp := range spots {
		if _, err := tx.ExecContext(ctx, `DELETE FROM wishes WHERE profile_id = ? AND title = ?`, sp.profile, title); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE wishes SET position = position - 1 WHERE profile_id = ? AND position > ?`,
			sp.profile, sp.position); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO wish_arrivals (profile_id, title, arrived_at) VALUES (?, ?, ?)
			ON CONFLICT DO UPDATE SET arrived_at = excluded.arrived_at, seen = 0`, sp.profile, title, now); err != nil {
			return nil, err
		}
		profiles = append(profiles, sp.profile)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM wish_states WHERE title = ?
		AND NOT EXISTS (SELECT 1 FROM wishes WHERE wishes.title = wish_states.title)`, title); err != nil {
		return nil, err
	}
	return profiles, tx.Commit()
}

// WishArrival is a wished title that arrived for a profile.
type WishArrival struct {
	AccountID string
	ProfileID string
	Title     string
	At        time.Time
}

// UnseenArrivals lists what arrived for a profile that it wasn't told of
// yet, the latest first.
func (s *Store) UnseenArrivals(ctx context.Context, profileID string) ([]string, error) {
	return s.strings(ctx, `SELECT title FROM wish_arrivals WHERE profile_id = ? AND seen = 0 ORDER BY arrived_at DESC, title`, profileID)
}

// ProfileArrivals lists everything that arrived for a profile's wishes,
// by title, with when, for its data download.
func (s *Store) ProfileArrivals(ctx context.Context, profileID string) (map[string]time.Time, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT title, arrived_at FROM wish_arrivals WHERE profile_id = ?`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var title string
		var at int64
		if err := rows.Scan(&title, &at); err != nil {
			return nil, err
		}
		out[title] = time.Unix(at, 0).UTC()
	}
	return out, rows.Err()
}

// SeeArrivals marks what arrived for a profile as told.
func (s *Store) SeeArrivals(ctx context.Context, profileID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE wish_arrivals SET seen = 1 WHERE profile_id = ?`, profileID)
	return err
}

// Arrivals lists what arrived since a time, for the score.
func (s *Store) Arrivals(ctx context.Context, since time.Time) ([]WishArrival, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT p.account_id, a.profile_id, a.title, a.arrived_at
		FROM wish_arrivals a JOIN profiles p ON p.id = a.profile_id WHERE a.arrived_at >= ?`, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WishArrival
	for rows.Next() {
		var a WishArrival
		var at int64
		if err := rows.Scan(&a.AccountID, &a.ProfileID, &a.Title, &at); err != nil {
			return nil, err
		}
		a.At = time.Unix(at, 0)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ForgetArrivals deletes arrivals older than a time: they no longer weigh.
func (s *Store) ForgetArrivals(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM wish_arrivals WHERE arrived_at < ?`, before.Unix())
	return err
}

// WishesOff reports whether a profile's owner switched its wishing off.
func (s *Store) WishesOff(ctx context.Context, profileID string) (bool, error) {
	var one int
	err := s.read.QueryRowContext(ctx, `SELECT 1 FROM wish_off WHERE profile_id = ?`, profileID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// SetWishesOff switches a profile's wishing off or back on; its wishes
// are kept either way, and wait while it's off.
func (s *Store) SetWishesOff(ctx context.Context, profileID string, off bool) error {
	var err error
	if off {
		_, err = s.db.ExecContext(ctx, `INSERT INTO wish_off (profile_id) VALUES (?) ON CONFLICT DO NOTHING`, profileID)
	} else {
		_, err = s.db.ExecContext(ctx, `DELETE FROM wish_off WHERE profile_id = ?`, profileID)
	}
	return err
}
