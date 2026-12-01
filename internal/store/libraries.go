package store

import (
	"context"
	"database/sql"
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

// LibrariesPending says Overfin's libraries still wait for their folders,
// copied once from Jellyfin (migration 149).
func (s *Store) LibrariesPending(ctx context.Context) (bool, error) {
	var v []byte
	err := s.read.QueryRowContext(ctx, `SELECT value FROM meta WHERE name = 'libraries-folders'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return string(v) == "pending", err
}

// SetMediaLibraries replaces Overfin's libraries with libs, in order, and
// notes that their folders are known: the copy from Jellyfin, done once.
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
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta (name, value) VALUES ('libraries-folders', CAST('done' AS BLOB))
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`); err != nil {
		return err
	}
	return tx.Commit()
}

// Library is a library as the site and federation read it: its ID, and
// its name and kind as Jellyfin's view of a library writes them (Id,
// Name, Type CollectionFolder, CollectionType movies or tvshows), as JSON.
type Library struct {
	ID   string
	Item json.RawMessage
}

// collectionTypes are the libraries' kinds as Jellyfin names them.
var collectionTypes = map[string]string{"films": "movies", "series": "tvshows"}

// Libraries are Overfin's libraries as the site and federation read them,
// in order.
func (s *Store) Libraries(ctx context.Context) ([]Library, error) {
	libs, err := s.MediaLibraries(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Library, 0, len(libs))
	for _, l := range libs {
		item, err := json.Marshal(map[string]string{"Id": l.ID, "Name": l.Name, "Type": "CollectionFolder", "CollectionType": collectionTypes[l.Kind]})
		if err != nil {
			return nil, err
		}
		out = append(out, Library{ID: l.ID, Item: item})
	}
	return out, nil
}

// LibraryKinds are this server's libraries' kinds as Jellyfin types them
// (movies, tvshows), by ID: MSFP sends no library kind (its titles' keys
// tell it), so the panels name ours by Jellyfin's.
func (s *Store) LibraryKinds(ctx context.Context) (map[string]string, error) {
	libs, err := s.MediaLibraries(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, l := range libs {
		out[l.ID] = collectionTypes[l.Kind]
	}
	return out, nil
}
