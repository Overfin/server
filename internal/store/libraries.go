package store

import (
	"context"
	"encoding/json"
	"errors"
)

// MediaLibrary is one of Overfin's libraries: its ID, name, kind ("films"
// or "series") and folders, as the backend sees them.
type MediaLibrary struct {
	ID, Name, Kind string
	Folders        []string
}

// ErrNoLibrary is a library that isn't there.
var ErrNoLibrary = errors.New("store: no such library")

// MediaLibraries are Overfin's libraries, in order.
func (s *Store) MediaLibraries(ctx context.Context) ([]MediaLibrary, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id, name, kind, folders FROM libraries ORDER BY position, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MediaLibrary
	for rows.Next() {
		var l MediaLibrary
		var folders string
		if err := rows.Scan(&l.ID, &l.Name, &l.Kind, &folders); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(folders), &l.Folders); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// PutMediaLibrary adds a library, last, or replaces the one of its ID
// (its name, kind and folders), keeping its place.
func (s *Store) PutMediaLibrary(ctx context.Context, l MediaLibrary) error {
	if l.Folders == nil {
		l.Folders = []string{}
	}
	folders, err := json.Marshal(l.Folders)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO libraries (id, name, kind, folders, position)
		VALUES (?, ?, ?, ?, (SELECT coalesce(max(position), -1) + 1 FROM libraries))
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, kind = excluded.kind, folders = excluded.folders`,
		l.ID, l.Name, l.Kind, string(folders))
	return err
}

// RemoveMediaLibrary removes a library; ErrNoLibrary when there's none
// of that ID.
func (s *Store) RemoveMediaLibrary(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM libraries WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoLibrary
	}
	return nil
}

// SetMediaLibraries replaces Overfin's libraries with libs, in order.
// What names a library that goes (profiles, categories, offers) is left
// as it is, as when a library is removed.
func (s *Store) SetMediaLibraries(ctx context.Context, libs []MediaLibrary) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM libraries`); err != nil {
		return err
	}
	for i, l := range libs {
		if l.Folders == nil {
			l.Folders = []string{}
		}
		folders, err := json.Marshal(l.Folders)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO libraries (id, name, kind, folders, position) VALUES (?, ?, ?, ?, ?)`,
			l.ID, l.Name, l.Kind, string(folders), i); err != nil {
			return err
		}
	}
	return tx.Commit()
}
