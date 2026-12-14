package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Downloads' playbacks (MSFP Media playing 6): each kept from its play
// for 30 days, across restarts, so that its late reports (progress and
// stop with at, for what was watched offline) still count; the profile's
// that downloaded (SECURITY.md rule 58), deleted with it, in its data
// download. The ticket is never kept.

// DownloadPlay is a download's playback as kept.
type DownloadPlay struct {
	ID        string
	AccountID string
	ProfileID string
	// Title is the item's title key as it played ("" when it had none);
	// ItemID, CopyID and ETag the copy downloaded; Method how it was
	// served: direct (the file) or transcode.
	Title  string
	ItemID string
	CopyID string
	ETag   string
	Method string
	// Peer, for a paired server's copy, is the pairing it came from
	// (ItemID then ""), Remote the MSFP engine's ID of its playback there,
	// which its late reports are passed on to; both "" for this server's
	// own copies.
	Peer   string
	Remote string
	// DurationMs is the copy's length, CreditsMs where its final credits
	// start (0: unknown): where a report finishes it.
	DurationMs int64
	CreditsMs  int64
	PlayedAt   time.Time
	// LastAt is the latest report's at kept for it, zero for none;
	// FinishedAt the at of the last finished viewing counted, zero for
	// none.
	LastAt     time.Time
	FinishedAt time.Time
}

// AddDownloadPlay keeps a download's playback as it starts, unless its
// account has made perDay downloads in the 24 hours before its play
// already (0: no daily cap): false then, nothing kept. One write: two
// downloads starting at once can't both take the day's last.
func (s *Store) AddDownloadPlay(ctx context.Context, d DownloadPlay, perDay int) (bool, error) {
	at := d.PlayedAt.Unix()
	res, err := s.db.ExecContext(ctx, `INSERT INTO download_plays (id, account_id, profile_id, title, item_id, copy_id, etag,
			method, duration_ms, credits_ms, played_at, peer, remote)
		SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?13, ?14
		WHERE ?12 = 0 OR (SELECT count(*) FROM download_plays WHERE account_id = ?2 AND played_at > ?11 - 86400) < ?12`,
		d.ID, d.AccountID, d.ProfileID, d.Title, d.ItemID, d.CopyID, d.ETag, d.Method, d.DurationMs, d.CreditsMs, at, perDay,
		d.Peer, d.Remote)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// DownloadsSince counts an account's downloads played after since (its
// day's, for a paired server's copy asked before that server is).
func (s *Store) DownloadsSince(ctx context.Context, accountID string, since time.Time) (int, error) {
	var n int
	err := s.read.QueryRowContext(ctx, `SELECT count(*) FROM download_plays WHERE account_id = ? AND played_at > ?`,
		accountID, since.Unix()).Scan(&n)
	return n, err
}

// SetDownloadRemote notes that a paired server's copy's download goes on
// under another playback there (a file's read cut, read on under a new
// one): its late reports go to that one.
func (s *Store) SetDownloadRemote(ctx context.Context, id, remote string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE download_plays SET remote = ? WHERE id = ?`, remote, id)
	return err
}

// DeleteDownloadPlay forgets a download's playback that never started:
// it counts in no day.
func (s *Store) DeleteDownloadPlay(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM download_plays WHERE id = ?`, id)
	return err
}

const downloadPlaySelect = `SELECT id, account_id, profile_id, title, item_id, copy_id, etag, method, duration_ms, credits_ms,
	played_at, last_at, finished_at, peer, remote FROM download_plays`

func scanDownloadPlay(sc scanner) (*DownloadPlay, error) {
	var d DownloadPlay
	var played int64
	var last, finished sql.NullInt64
	err := sc.Scan(&d.ID, &d.AccountID, &d.ProfileID, &d.Title, &d.ItemID, &d.CopyID, &d.ETag, &d.Method, &d.DurationMs, &d.CreditsMs,
		&played, &last, &finished, &d.Peer, &d.Remote)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d.PlayedAt = time.Unix(played, 0).UTC()
	if last.Valid {
		d.LastAt = time.Unix(last.Int64, 0).UTC()
	}
	if finished.Valid {
		d.FinishedAt = time.Unix(finished.Int64, 0).UTC()
	}
	return &d, nil
}

// DownloadPlay is an account's download playback by its ID; ErrNotFound
// for none (another account's included).
func (s *Store) DownloadPlay(ctx context.Context, id, accountID string) (*DownloadPlay, error) {
	return scanDownloadPlay(s.read.QueryRowContext(ctx, downloadPlaySelect+` WHERE id = ? AND account_id = ?`, id, accountID))
}

// DownloadPlays lists a profile's download playbacks kept, latest first
// (its data download).
func (s *Store) DownloadPlays(ctx context.Context, profileID string) ([]DownloadPlay, error) {
	rows, err := s.read.QueryContext(ctx, downloadPlaySelect+` WHERE profile_id = ? ORDER BY played_at DESC, id`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DownloadPlay
	for rows.Next() {
		d, err := scanDownloadPlay(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// DownloadReport keeps a report's at for a download's playback, as the
// latest (MSFP Media playing 3): kept is false, nothing changed, when it
// is older than the one kept. finished says the report finishes a
// viewing; count is whether it counts as watched: once per at (a stop
// sent again with the same at isn't counted twice). One write: two
// reports crossing can't both pass.
func (s *Store) DownloadReport(ctx context.Context, id string, at time.Time, finished bool) (kept, count bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	var last, done sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT last_at, finished_at FROM download_plays WHERE id = ?`, id).Scan(&last, &done)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	t := at.Unix()
	if last.Valid && t < last.Int64 {
		return false, false, nil
	}
	count = finished && (!done.Valid || done.Int64 != t)
	if count {
		_, err = tx.ExecContext(ctx, `UPDATE download_plays SET last_at = ?, finished_at = ? WHERE id = ?`, t, t, id)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE download_plays SET last_at = ? WHERE id = ?`, t, id)
	}
	if err != nil {
		return false, false, err
	}
	return true, count, tx.Commit()
}

// TrimDownloadPlays forgets the download playbacks played before then:
// past their 30 days, no late report counts.
func (s *Store) TrimDownloadPlays(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM download_plays WHERE played_at < ?`, before.Unix())
	return err
}
