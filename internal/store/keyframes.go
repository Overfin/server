package store

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"time"
)

// SetKeyframes keeps a file's video keyframes (ms, sorted), by its
// fingerprint; none for a file whose keyframes can't be read.
func (s *Store) SetKeyframes(ctx context.Context, fingerprint string, times []int64, now time.Time) error {
	var b []byte
	last := int64(0)
	for _, t := range times {
		if t < last {
			return errors.New("store: keyframes not sorted")
		}
		b = binary.AppendUvarint(b, uint64(t-last))
		last = t
	}
	if b == nil {
		b = []byte{}
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO copy_keyframes (fingerprint, times, read_at) VALUES (?, ?, ?)
		ON CONFLICT (fingerprint) DO UPDATE SET times = excluded.times, read_at = excluded.read_at`, fingerprint, b, now.Unix())
	return err
}

// Keyframes are a file's video keyframes (ms), by its fingerprint; ok
// false when they weren't read yet, an empty list when they can't be.
func (s *Store) Keyframes(ctx context.Context, fingerprint string) ([]int64, bool, error) {
	var b []byte
	err := s.read.QueryRowContext(ctx, `SELECT times FROM copy_keyframes WHERE fingerprint = ?`, fingerprint).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	out := []int64{}
	last := int64(0)
	for len(b) > 0 {
		d, n := binary.Uvarint(b)
		if n <= 0 {
			return nil, false, errors.New("store: keyframes unreadable")
		}
		last += int64(d)
		out = append(out, last)
		b = b[n:]
	}
	return out, true, nil
}

// KeyframesRead are the fingerprints whose keyframes were read.
func (s *Store) KeyframesRead(ctx context.Context) (map[string]bool, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT fingerprint FROM copy_keyframes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var fp string
		if err := rows.Scan(&fp); err != nil {
			return nil, err
		}
		out[fp] = true
	}
	return out, rows.Err()
}

// ForgetKeyframes forgets the keyframes of files no copy is of any more.
func (s *Store) ForgetKeyframes(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM copy_keyframes WHERE fingerprint NOT IN (SELECT fingerprint FROM catalog_copies)`)
	return err
}
