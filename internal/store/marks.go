package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/msfp-io/msfp-go/wire"
)

// Marks is whether Overfin marks intros, recaps and end credits itself
// (package marks): on unless the operator turned it off.
func (s *Store) Marks(ctx context.Context) (bool, error) {
	var v []byte
	err := s.read.QueryRowContext(ctx, `SELECT value FROM meta WHERE name = 'marks'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return string(v) != "off", err
}

// SetMarks saves whether Overfin marks intros, recaps and end credits.
func (s *Store) SetMarks(ctx context.Context, on bool) error {
	v := "off"
	if on {
		v = "on"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta (name, value) VALUES ('marks', ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, []byte(v))
	return err
}

// MarkItem is a film or an episode as the marks need it: its kind, its
// season (an episode's, "" for a film), its place in it, and when it
// arrived (Unix seconds, 0 when unknown).
type MarkItem struct {
	Kind            string
	SeasonID        string
	Episode, Season int
	AddedAt         int64
}

// MarkItems are the index's films and episodes, by item ID.
func (s *Store) MarkItems(ctx context.Context) (map[string]MarkItem, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id, kind, coalesce(season_id, ''), coalesce(season_number, 0),
		coalesce(episode_number, 0), coalesce(added_at, 0) FROM catalog_items WHERE kind IN ('movie', 'episode')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]MarkItem{}
	for rows.Next() {
		var id string
		var m MarkItem
		if err := rows.Scan(&id, &m.Kind, &m.SeasonID, &m.Season, &m.Episode, &m.AddedAt); err != nil {
			return nil, err
		}
		out[id] = m
	}
	return out, rows.Err()
}

// FileMark is a file's marks as kept: what they were found from, the
// marks (JSON, as copy_segments keeps them), and whether reelmark failed
// to read the file, and when.
type FileMark struct {
	Basis    string
	Segments string
	Failed   bool
	At       time.Time
}

// FileMarks are the marks kept, by file fingerprint.
func (s *Store) FileMarks(ctx context.Context) (map[string]FileMark, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT fingerprint, basis, segments, failed, marked_at FROM file_marks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]FileMark{}
	for rows.Next() {
		var fp string
		var m FileMark
		var at int64
		if err := rows.Scan(&fp, &m.Basis, &m.Segments, &m.Failed, &at); err != nil {
			return nil, err
		}
		m.At = time.Unix(at, 0)
		out[fp] = m
	}
	return out, rows.Err()
}

// Version is a film's or an episode's version: its item and source IDs.
type Version struct{ ItemID, SourceID string }

// PutFileMarks keeps a file's marks, found from basis, and puts them on
// each of its versions (copy_segments): those kept before for them,
// Intro Skipper's included, are replaced. Versions the index doesn't
// have are skipped.
func (s *Store) PutFileMarks(ctx context.Context, fingerprint, basis string, segments []wire.CopySegment, versions []Version, at time.Time) error {
	if segments == nil {
		segments = []wire.CopySegment{}
	}
	b, err := json.Marshal(segments)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO file_marks (fingerprint, basis, segments, failed, marked_at) VALUES (?, ?, ?, 0, ?)
		ON CONFLICT (fingerprint) DO UPDATE SET basis = excluded.basis, segments = excluded.segments, failed = 0,
		marked_at = excluded.marked_at`, fingerprint, basis, string(b), at.Unix()); err != nil {
		return err
	}
	if err := putVersionMarks(ctx, tx, string(b), versions); err != nil {
		return err
	}
	return tx.Commit()
}

// PutVersionMarks puts a file's kept marks (JSON) on versions that don't
// have them yet: a version that arrived with a file already marked.
func (s *Store) PutVersionMarks(ctx context.Context, segments string, versions []Version) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := putVersionMarks(ctx, tx, segments, versions); err != nil {
		return err
	}
	return tx.Commit()
}

// putVersionMarks replaces each version's skip markers with segments
// (JSON; "[]" leaves it none), when they differ, and rehashes its item's
// copies as served.
func putVersionMarks(ctx context.Context, tx *sql.Tx, segments string, versions []Version) error {
	for _, v := range versions {
		var old string
		err := tx.QueryRowContext(ctx, `SELECT segments FROM copy_segments WHERE item_id = ? AND source_id = ?`,
			v.ItemID, v.SourceID).Scan(&old)
		switch {
		case err == nil && old == segments:
			continue
		case errors.Is(err, sql.ErrNoRows) && segments == "[]":
			continue
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return err
		}
		var known int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM catalog_items WHERE id = ?`, v.ItemID).Scan(&known); err != nil {
			return err
		}
		if known == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM copy_segments WHERE item_id = ? AND source_id = ?`, v.ItemID, v.SourceID); err != nil {
			return err
		}
		if segments != "[]" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO copy_segments (item_id, source_id, segments) VALUES (?, ?, ?)`,
				v.ItemID, v.SourceID, segments); err != nil {
				return err
			}
		}
		if err := rehashCopies(ctx, tx, v.ItemID); err != nil {
			return err
		}
	}
	return nil
}

// MarksFailed notes that reelmark couldn't read a file: tried again
// later, the marks its versions have left as they are.
func (s *Store) MarksFailed(ctx context.Context, fingerprint, basis string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO file_marks (fingerprint, basis, segments, failed, marked_at) VALUES (?, ?, '[]', 1, ?)
		ON CONFLICT (fingerprint) DO UPDATE SET basis = excluded.basis, failed = 1, marked_at = excluded.marked_at`,
		fingerprint, basis, at.Unix())
	return err
}

// ProbedVersions are the versions whose file the copy index probed (its
// media type sniffed, its headers read) and found a video in, each with
// the fingerprint of the file probed: the only ones marked, and only while
// their file is still that one. A file that sniffed as audio (an MP3's ID3
// tag can head a playlist or a concat script) or was replaced since is
// never handed to ffmpeg (SECURITY.md rule 141).
func (s *Store) ProbedVersions(ctx context.Context) (map[Version]string, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT item_id, source_id, fingerprint FROM catalog_copies
		WHERE minimal = 0 AND json_extract(facts, '$.video') IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[Version]string{}
	for rows.Next() {
		var v Version
		var fp string
		if err := rows.Scan(&v.ItemID, &v.SourceID, &fp); err != nil {
			return nil, err
		}
		out[v] = fp
	}
	return out, rows.Err()
}

// AllCopySegments are every version's skip markers as kept (JSON).
func (s *Store) AllCopySegments(ctx context.Context) (map[Version]string, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT item_id, source_id, segments FROM copy_segments`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[Version]string{}
	for rows.Next() {
		var v Version
		var segs string
		if err := rows.Scan(&v.ItemID, &v.SourceID, &segs); err != nil {
			return nil, err
		}
		out[v] = segs
	}
	return out, rows.Err()
}
