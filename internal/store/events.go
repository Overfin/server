package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Playback events (migration 188): the History page's lines, one per
// playback, apart from what a profile did with a title (profile_titles).
// Marking watched by hand makes none; removing one, or all, changes
// nothing else.

// EventMinMs is how long a playback plays before it is an event that's
// listed: a title opened by mistake isn't (decided 2026-12-26).
const EventMinMs = 15_000

// Event is one of a profile's playback events.
type Event struct {
	ID     int64
	Title  string
	ItemID string
	At     time.Time
}

// StreamEvent keeps a live playback's event, playback (its first
// playback's ID) of title, played as itemID ("" for a paired server's
// copy), watched so long by at. Under EventMinMs it isn't kept yet: one
// listed is kept from then on, its time and when it was last watched the
// latest.
func (s *Store) StreamEvent(ctx context.Context, profileID, playback, title, itemID string, watchedMs int64, at time.Time) error {
	if watchedMs < EventMinMs {
		return nil
	}
	title = s.CurrentKey(ctx, title)
	_, err := s.db.ExecContext(ctx, `INSERT INTO playback_events (profile_id, playback, title, item_id, watched_ms, at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (profile_id, playback) WHERE open = 1 AND playback <> '' DO UPDATE SET
			title = excluded.title, item_id = coalesce(excluded.item_id, item_id),
			watched_ms = max(watched_ms, excluded.watched_ms), at = max(at, excluded.at)`,
		profileID, "stream/"+playback, title, nullString(itemID), watchedMs, at.Unix())
	return err
}

// DownloadEvent keeps the event of a download's viewing (its playback
// playID), a report of it at positionMs, at: its reports say nothing of
// how long it played, so how far it moved from where the viewing began
// is that time (decided 2026-12-26). The first report after a stop begins
// a viewing; a stop (ending) ends it. Reports come in their order: an
// older one never reaches here (DownloadReport).
func (s *Store) DownloadEvent(ctx context.Context, profileID, playID, title, itemID string, positionMs int64, at time.Time, ending bool) error {
	title = s.CurrentKey(ctx, title)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	playback := "download/" + playID
	open := 1
	if ending {
		open = 0
	}
	var id, start int64
	err = tx.QueryRowContext(ctx, `SELECT id, start_ms FROM playback_events WHERE profile_id = ? AND playback = ? AND open = 1`,
		profileID, playback).Scan(&id, &start)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.ExecContext(ctx, `INSERT INTO playback_events (profile_id, playback, open, title, item_id, start_ms, at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, profileID, playback, open, title, nullString(itemID), positionMs, at.Unix())
	case err == nil:
		_, err = tx.ExecContext(ctx, `UPDATE playback_events SET open = ?, watched_ms = max(watched_ms, ?), at = max(at, ?)
			WHERE id = ?`, open, positionMs-start, at.Unix(), id)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Events lists a profile's events that are listed (EventMinMs), the last
// watched first, after the event (at, id) a page ended on (zero: from
// the first).
func (s *Store) Events(ctx context.Context, profileID string, afterAt time.Time, afterID int64, limit int) ([]Event, error) {
	q := `SELECT id, title, coalesce(item_id, ''), at FROM playback_events
		WHERE profile_id = ? AND watched_ms >= ?`
	args := []any{profileID, EventMinMs}
	if afterID > 0 {
		q += ` AND (at < ? OR (at = ? AND id < ?))`
		args = append(args, afterAt.Unix(), afterAt.Unix(), afterID)
	}
	rows, err := s.read.QueryContext(ctx, q+` ORDER BY at DESC, id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEvents(rows)
}

// AllEvents is all a profile's events, those too short to be listed
// included, the last watched first: for its data download.
func (s *Store) AllEvents(ctx context.Context, profileID string) ([]Event, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id, title, coalesce(item_id, ''), at FROM playback_events
		WHERE profile_id = ? ORDER BY at DESC, id DESC`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEvents(rows)
}

func scanEvents(rows *sql.Rows) ([]Event, error) {
	var out []Event
	for rows.Next() {
		var e Event
		var at int64
		if err := rows.Scan(&e.ID, &e.Title, &e.ItemID, &at); err != nil {
			return nil, err
		}
		e.At = time.Unix(at, 0).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// RemoveEvent removes one of a profile's events; false when it has no
// such event.
func (s *Store) RemoveEvent(ctx context.Context, profileID string, id int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM playback_events WHERE profile_id = ? AND id = ?`, profileID, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// RemoveEvents removes all of a profile's events.
func (s *Store) RemoveEvents(ctx context.Context, profileID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM playback_events WHERE profile_id = ?`, profileID)
	return err
}

// copiedEvents makes an event of each film's and episode's last play in
// a history copied in (states, under the keys kept here), as migration
// 188 did of the plays kept before events were.
func copiedEvents(ctx context.Context, tx *sql.Tx, profileID string, states []Personal) error {
	for _, p := range states {
		r, ok := ParseTitleKey(p.Title)
		if p.LastPlayedAt.IsZero() || !ok || (r.Kind != "movie" && r.Kind != "episode" && r.Kind != "item") {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO playback_events (profile_id, playback, open, title, item_id, watched_ms, at)
			VALUES (?, '', 0, ?, ?, ?, ?)`, profileID, p.Title, nullString(p.ItemID), EventMinMs, p.LastPlayedAt.Unix()); err != nil {
			return err
		}
	}
	return nil
}

// moveEvents moves the events under the keys from maps (mergeMarks' from,
// the same select over playback_events in place of profile_titles): two
// events stay two, under the new key.
func moveEvents(ctx context.Context, tx *sql.Tx, from string, args ...any) error {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT p.profile_id, p.title, n.new `+from, args...)
	if err != nil {
		return err
	}
	type move struct{ profile, title, new string }
	var moves []move
	for rows.Next() {
		var m move
		if err := rows.Scan(&m.profile, &m.title, &m.new); err != nil {
			rows.Close()
			return err
		}
		moves = append(moves, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, m := range moves {
		if _, err := tx.ExecContext(ctx, `UPDATE playback_events SET title = ? WHERE profile_id = ? AND title = ?`,
			m.new, m.profile, m.title); err != nil {
			return err
		}
	}
	return nil
}
