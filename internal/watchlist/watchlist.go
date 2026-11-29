// Package watchlist is the watchlist module: each profile's own list of
// titles to watch, movies, whole shows, seasons or single episodes, as the
// person chooses. A show on it is the show itself, so its new episodes come
// along.
//
// It's written on the internal feature contract (internal/feature), with
// its own database.
package watchlist

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/overfin/server/internal/feature"
)

//go:embed migrations/*.sql
var files embed.FS

// Max caps one profile's watchlist.
const Max = 1000

// Module is the watchlist module.
type Feature struct{}

func (Feature) Info() feature.Info {
	migrations, _ := fs.Sub(files, "migrations")
	return feature.Info{
		Name:        "watchlist",
		Needs:       []string{"library"},
		Description: "Each profile's own list of movies, shows, seasons and episodes to watch",
		Migrations:  migrations,
	}
}

func (Feature) Setup(h feature.Host) error {
	w := handlers{db: h.DB(), log: h.Logger()}
	for pattern, fn := range map[string]feature.Handler{
		"GET /api/v1/me/watchlist":         w.list,
		"GET /api/v1/me/watchlist/{id}":    w.has,
		"PUT /api/v1/me/watchlist/{id}":    w.add,
		"DELETE /api/v1/me/watchlist/{id}": w.remove,
	} {
		if err := h.Handle(pattern, fn); err != nil {
			return err
		}
	}
	return nil
}

// Interests lists every profile's watchlist titles, for the title
// valuation; entries not yet turned into titles are left out.
func (Feature) Interests(ctx context.Context, db *sql.DB) ([]feature.Interest, error) {
	rows, err := db.QueryContext(ctx, `SELECT profile_id, item_id FROM watchlist WHERE item_id LIKE 'title\_%' ESCAPE '\'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []feature.Interest
	for rows.Next() {
		var i feature.Interest
		if err := rows.Scan(&i.ProfileID, &i.TitleID); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// ForgetProfiles deletes deleted profiles' watchlists.
func (Feature) ForgetProfiles(ctx context.Context, db *sql.DB, profileIDs []string) error {
	for _, id := range profileIDs {
		if _, err := db.ExecContext(ctx, `DELETE FROM watchlist WHERE profile_id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// ForgetAccount has nothing to do: watchlists belong to profiles.
func (Feature) ForgetAccount(context.Context, *sql.DB, string) error { return nil }

// Export includes the profile's watchlist in "Download my data".
func (Feature) Export(ctx context.Context, h feature.Host, c *feature.Caller) (any, error) {
	// The whole list, as kept (SECURITY.md rule 75).
	return items(ctx, h.DB(), c, true)
}

// Add puts a title on a profile's watchlist, for the core: a wish that
// arrived goes there. One already on it, or a full list, changes nothing.
func Add(ctx context.Context, db *sql.DB, profileID, titleID string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO watchlist (profile_id, item_id, added_at)
		SELECT ?, ?, ? WHERE (SELECT count(*) FROM watchlist WHERE profile_id = ?) < ?
		ON CONFLICT DO NOTHING`, profileID, titleID, time.Now().Unix(), profileID, Max)
	return err
}

type handlers struct {
	db  *sql.DB
	log *slog.Logger
}

// watchable are the kinds of titles one watches.
var watchable = map[string]bool{"movie": true, "series": true, "season": true, "episode": true, "other": true}

// ids lists a profile's watchlist, most recently added first. Entries kept
// before titles had IDs of their own (library items) become their titles
// here, once.
func ids(ctx context.Context, db *sql.DB, c *feature.Caller) ([]string, error) {
	if err := toTitles(ctx, db, c); err != nil {
		return nil, err
	}
	profileID := c.ProfileID
	rows, err := db.QueryContext(ctx, `SELECT item_id FROM watchlist WHERE profile_id = ? ORDER BY added_at DESC, rowid DESC`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// toTitles turns a profile's entries that are library items into their
// titles; one whose title is already on the list goes. One whose title
// isn't known now (not identified yet, a doubt waiting in Identification,
// not indexed again yet) is kept, not listed, and tried again next time:
// what isn't known now may be soon, and an entry deleted is lost for good.
func toTitles(ctx context.Context, db *sql.DB, c *feature.Caller) error {
	rows, err := db.QueryContext(ctx, `SELECT item_id FROM watchlist WHERE profile_id = ? AND item_id LIKE 'item\_%' ESCAPE '\'`, c.ProfileID)
	if err != nil {
		return err
	}
	var old []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		old = append(old, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range old {
		title, err := c.Backend.TitleOfItem(ctx, id)
		if err != nil {
			return err
		}
		if title == "" {
			continue
		}
		if _, err := db.ExecContext(ctx, `UPDATE OR IGNORE watchlist SET item_id = ? WHERE profile_id = ? AND item_id = ?`,
			title, c.ProfileID, id); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM watchlist WHERE profile_id = ? AND item_id = ?`, c.ProfileID, id); err != nil {
			return err
		}
	}
	return nil
}

// items reads the watchlist's titles through the backend as the caller, in
// the list's order: what the profile can't see, or what's gone, is left
// out, or with all, comes with its ID alone.
func items(ctx context.Context, db *sql.DB, c *feature.Caller, all bool) ([]feature.Title, error) {
	list, err := ids(ctx, db, c)
	if err != nil {
		return nil, err
	}
	found, err := c.Backend.Titles(ctx, list)
	if err != nil {
		return nil, err
	}
	byID := map[string]feature.Title{}
	for _, it := range found {
		byID[it.ID] = it
	}
	out := []feature.Title{}
	for _, id := range list {
		if it, ok := byID[id]; ok {
			out = append(out, it)
		} else if all {
			out = append(out, feature.Title{ID: id})
		}
	}
	return out, nil
}

func (w handlers) list(c *feature.Caller, rw http.ResponseWriter, r *http.Request) {
	out, err := items(r.Context(), w.db, c, false)
	if err != nil {
		w.log.Error("reading a watchlist failed", "err", err)
		feature.Problem(rw, feature.Internal, "")
		return
	}
	feature.JSON(rw, map[string]any{"items": out})
}

// has answers whether a title is on the list: off it is an answer too, not
// "not found".
func (w handlers) has(c *feature.Caller, rw http.ResponseWriter, r *http.Request) {
	id, ok := feature.TitleID(r.PathValue("id"))
	if !ok {
		feature.Problem(rw, feature.NotFound, "")
		return
	}
	var one int
	err := w.db.QueryRowContext(r.Context(), `SELECT 1 FROM watchlist WHERE profile_id = ? AND item_id = ?`, c.ProfileID, id).Scan(&one)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		feature.Problem(rw, feature.Internal, "")
		return
	}
	feature.JSON(rw, map[string]bool{"on": err == nil})
}

func (w handlers) add(c *feature.Caller, rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := feature.TitleID(r.PathValue("id"))
	if !ok {
		feature.Problem(rw, feature.NotFound, "")
		return
	}
	// Only a title this profile can see, and only kinds one watches.
	it, err := c.Backend.Title(ctx, id)
	if errors.Is(err, feature.ErrNotFound) {
		feature.Problem(rw, feature.NotFound, "")
		return
	} else if err != nil {
		w.log.Error("looking up a title failed", "err", err)
		feature.Problem(rw, feature.Internal, "")
		return
	}
	if !watchable[it.Kind] {
		feature.Problem(rw, feature.InvalidRequest, "only films, series, seasons, episodes and videos go on a watchlist")
		return
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		feature.Problem(rw, feature.Internal, "")
		return
	}
	defer tx.Rollback()
	// A title already on it is fine, full or not: adding it changes nothing.
	var n, there int
	if err := tx.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE item_id = ?) FROM watchlist WHERE profile_id = ?`,
		id, c.ProfileID).Scan(&n, &there); err != nil {
		feature.Problem(rw, feature.Internal, "")
		return
	}
	if n >= Max && there == 0 {
		feature.Problem(rw, feature.InvalidRequest, "the watchlist is full")
		return
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO watchlist (profile_id, item_id, added_at) VALUES (?, ?, ?)
		ON CONFLICT DO NOTHING`, c.ProfileID, id, time.Now().Unix()); err != nil || tx.Commit() != nil {
		feature.Problem(rw, feature.Internal, "")
		return
	}
	feature.NoContent(rw)
}

func (w handlers) remove(c *feature.Caller, rw http.ResponseWriter, r *http.Request) {
	id, ok := feature.TitleID(r.PathValue("id"))
	if !ok {
		feature.Problem(rw, feature.NotFound, "")
		return
	}
	if _, err := w.db.ExecContext(r.Context(), `DELETE FROM watchlist WHERE profile_id = ? AND item_id = ?`, c.ProfileID, id); err != nil {
		feature.Problem(rw, feature.Internal, "")
		return
	}
	feature.NoContent(rw)
}
