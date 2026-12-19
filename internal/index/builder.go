// Package index builds Overfin's index of its libraries: from the files
// Overfin's walk finds (package walk), reelid says what each is (a film,
// a series' episode, a version, a part) and which TMDB title (with
// Overfin's TMDB data, Source), and the index (catalog_items,
// index_files) is written.
//
// An item's ID is given once and kept: an item stays the same as long as
// it holds one of its files or its folder: nothing that names it changes
// (viewers' data, copies, marks, fixes, links).
package index

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/C0PT3R/reelid/analyse"
	"github.com/C0PT3R/reelid/match"
	rtmdb "github.com/C0PT3R/reelid/tmdb"
	"github.com/overfin/server/internal/catalog"
	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/walk"
)

// TMDB is reelid's source of TMDB data (Source, Overfin's), and a way
// to have a season's English names kept.
type TMDB interface {
	rtmdb.Source
	EnsureEnglish(ctx context.Context, series, season int) error
}

// Builder writes the index from the walk's changes.
type Builder struct {
	DB     Store
	Source TMDB
	// Built is told after each change was indexed: the catalog's keepers
	// (titles, wishes) look at what arrived.
	Built func()
	// Files are a library's files as the walk counts them now
	// (Walker.Files): what Rematch indexes again.
	Files  func(library string) []walk.File
	Logger *slog.Logger

	mu sync.Mutex
	// again are the titles, by library, a change left as they were
	// because TMDB couldn't be asked about them: indexed again with the
	// library's next change, or at the next whole walk (Again).
	again map[string]map[string]bool
}

// matchFailed is a title TMDB couldn't be asked about (out of reach, an
// error): the title is left as it was, the rest of its change indexed.
type matchFailed struct{ err error }

func (e matchFailed) Error() string { return "index: matching a title: " + e.err.Error() }

// passes bounds how many times a change is indexed again without the
// titles that failed: TMDB failing for every title gives up after it.
const passes = 3

// Again are the titles of a library left for another try: the walker
// tells them again at each whole walk.
func (b *Builder) Again(library string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for t := range b.again[library] {
		out = append(out, t)
	}
	slices.Sort(out)
	return out
}

// keepAgain keeps a library's titles to index again (again).
func (b *Builder) keepAgain(library string, titles []string) {
	if b.again == nil {
		b.again = map[string]map[string]bool{}
	}
	if b.again[library] == nil {
		b.again[library] = map[string]bool{}
	}
	for _, t := range titles {
		b.again[library][t] = true
	}
}

// newID is a new item's or version's ID: 32 lowercase hexadecimal digits,
// the form every check of an ID takes.
func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Changed indexes a library's changed titles (walk.Walker's Changed).
func (b *Builder) Changed(ctx context.Context, c walk.Change) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.changed(ctx, c); err != nil && ctx.Err() == nil {
		b.Logger.Warn("index: a library's changes couldn't be indexed", "library", c.Library.ID, "err", err)
	}
}

// Prune takes the libraries that are no longer Overfin's (removed in the
// control panel) out of the index: their titles go as titles whose files
// all left, so their items go, and a file found again in another library
// keeps its item and version (by fingerprint), as any move does.
func (b *Builder) Prune(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	libs, err := b.DB.MediaLibraries(ctx)
	if err != nil {
		return err
	}
	ours := map[string]bool{}
	for _, l := range libs {
		ours[l.ID] = true
	}
	indexed, err := b.DB.IndexLibraries(ctx)
	if err != nil {
		return err
	}
	for _, id := range indexed {
		if ours[id] {
			continue
		}
		titles, err := b.DB.IndexTitles(ctx, id)
		if err != nil {
			return err
		}
		if err := b.changed(ctx, walk.Change{Library: walk.Library{ID: id}, Titles: titles}); err != nil {
			return err
		}
	}
	return nil
}

// Rematch indexes again the title folders of items, as they are on disk
// (the walk's files, subtitles with them), their titles matched afresh:
// for titles TMDB removed (an ID it removed is never a hint). A folder
// the walk doesn't hold (none yet, before its first walk) is left as it
// is.
func (b *Builder) Rematch(ctx context.Context, items []string) error {
	// Locked before the index is read: a change indexed meanwhile isn't
	// undone from a stale reading.
	b.mu.Lock()
	defer b.mu.Unlock()
	libs, err := b.DB.MediaLibraries(ctx)
	if err != nil {
		return err
	}
	files, err := b.DB.IndexFiles(ctx, "", "")
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, id := range items {
		want[id] = true
	}
	// The items' title folders, by library.
	titles := map[string]map[string]bool{}
	for _, f := range files {
		if want[f.ItemID] {
			if titles[f.Library] == nil {
				titles[f.Library] = map[string]bool{}
			}
			titles[f.Library][f.Title] = true
		}
	}
	for _, l := range libs {
		if len(titles[l.ID]) == 0 || b.Files == nil {
			continue
		}
		c := walk.Change{Library: walk.Library{ID: l.ID, Folders: l.Folders}, Files: b.Files(l.ID)}
		held := map[string]bool{}
		for _, f := range c.Files {
			held[f.Title()] = true
		}
		for t := range titles[l.ID] {
			if held[t] {
				c.Titles = append(c.Titles, t)
			}
		}
		if len(c.Titles) == 0 {
			continue
		}
		if err := b.changed(ctx, c); err != nil {
			return err
		}
	}
	return nil
}

// work is one title folder being indexed.
type work struct {
	title string
	files []walk.File
	old   map[string]store.IndexFile
	items []store.CatalogItem
	rows  []store.IndexFile
	// matches are reelid's matches of the folder's films and series, by
	// item.
	matches map[string]store.Match
	// moved are the folder's files found again after leaving another
	// place (by fingerprint), with the item and version they had there;
	// fps, the fingerprints taken of its new files. Shared by a pass's
	// folders.
	moved map[string]seed
	fps   map[string]string
}

// staying are the items of the folder's files from before that are still
// here, or anywhere else: a file of theirs the walk found again, where it
// was, renamed or moved to another folder (found again by fingerprint,
// this pass), so that none is taken for a departed one.
func (w *work) staying() map[string]bool {
	here := make(map[string]bool, len(w.files))
	out := map[string]bool{}
	for _, f := range w.files {
		here[f.Path()] = true
	}
	for _, s := range w.moved {
		out[s.item] = true
	}
	for p, o := range w.old {
		if here[p] {
			out[o.ItemID] = true
		}
	}
	return out
}

func (b *Builder) changed(ctx context.Context, c walk.Change) error {
	// The titles left for another try come with this change.
	for t := range b.again[c.Library.ID] {
		if !slices.Contains(c.Titles, t) {
			c.Titles = append(c.Titles, t)
		}
	}
	delete(b.again, c.Library.ID)
	// A title TMDB couldn't be asked about is left as it was, kept for
	// another try, and the change indexed again without it.
	skip := map[string]bool{}
	defer func() {
		if len(skip) == 0 {
			return
		}
		b.keepAgain(c.Library.ID, slices.Collect(maps.Keys(skip)))
		b.Logger.Warn("index: titles TMDB couldn't be asked about are left as they were, tried again at the next walk",
			"library", c.Library.ID, "titles", len(skip))
	}()
	for range passes {
		failed, err := b.index(ctx, c, skip)
		if err != nil {
			// Nothing written (WriteIndex is whole): the change's titles
			// are indexed again with the library's next change, or at the
			// next whole walk.
			b.keepAgain(c.Library.ID, c.Titles)
			return err
		}
		if len(failed) == 0 {
			return nil
		}
		for _, t := range failed {
			skip[t] = true
		}
	}
	return errors.New("index: TMDB failed for titles in every pass")
}

// index indexes a change, but the titles of skip (left as they were). It
// writes nothing and says which titles TMDB failed for, if any did.
func (b *Builder) index(ctx context.Context, c walk.Change, skip map[string]bool) ([]string, error) {
	byTitle := map[string][]walk.File{}
	for _, f := range c.Files {
		byTitle[f.Title()] = append(byTitle[f.Title()], f)
	}
	// After a whole walk, the titles the index has that are no longer
	// there (gone while Overfin wasn't looking) go too.
	if c.Complete {
		had, err := b.DB.IndexTitles(ctx, c.Library.ID)
		if err != nil {
			return nil, err
		}
		told := map[string]bool{}
		for _, t := range slices.Concat(c.Waiting, c.Titles) {
			told[t] = true
		}
		for _, t := range had {
			if _, there := byTitle[t]; !there && !told[t] {
				c.Titles = append(c.Titles, t)
				told[t] = true
			}
		}
	}
	var works []*work
	oldItems := map[string]bool{}
	for _, t := range c.Titles {
		if skip[t] {
			continue
		}
		old, err := b.DB.IndexFiles(ctx, c.Library.ID, t)
		if err != nil {
			return nil, err
		}
		w := &work{title: t, files: byTitle[t], old: old}
		for _, f := range old {
			oldItems[f.ItemID] = true
		}
		works = append(works, w)
	}
	found, left, err := b.moves(ctx, c, works)
	if err != nil {
		return nil, err
	}
	used := map[string]bool{}
	var failed []string
	for _, w := range works {
		var mf matchFailed
		if err := b.title(ctx, c.Library.ID, w, used); errors.As(err, &mf) {
			failed = append(failed, w.title)
		} else if err != nil {
			return nil, err
		}
	}
	if len(failed) > 0 {
		return failed, nil
	}
	// The files' fingerprints, where known: kept from before while a file
	// is unchanged, else taken now.
	for _, w := range works {
		for i, r := range w.rows {
			if o, ok := w.old[r.Path]; ok && o.Fingerprint != "" && o.Size == r.Size && o.Modified.Equal(r.Modified) {
				w.rows[i].Fingerprint = o.Fingerprint
			} else if fp := w.fps[r.Path]; fp != "" {
				w.rows[i].Fingerprint = fp
			}
		}
	}
	var items []store.CatalogItem
	for _, w := range works {
		items = append(items, w.items...)
	}
	st, err := b.DB.CatalogState(ctx)
	if err != nil {
		return nil, err
	}
	pass := st.Pass
	if pass == 0 {
		pass = 1
	}
	// reelid's matches, kept as the items' matches: what they're taken for
	// (an admin's choice first), and the doubts and other candidates the
	// control panel's Identification shows.
	var ms []store.ItemMatch
	for _, w := range works {
		for _, it := range w.items {
			if m, ok := w.matches[it.ID]; ok {
				ms = append(ms, store.ItemMatch{ItemID: it.ID, Match: m, FolderName: it.FolderName, FileName: it.FileName})
			}
		}
	}
	// Items no file holds any more go, with a series or a season left
	// with nothing (its episodes gone, or gone elsewhere: a file renamed
	// into another season, a folder merged into another series'); not one
	// a file in another title folder still holds (a version that left,
	// found again there).
	var gone []string
	if len(oldItems) > 0 {
		ids := make([]string, 0, len(oldItems))
		for id := range oldItems {
			ids = append(ids, id)
		}
		known, err := b.DB.IndexedItems(ctx, ids)
		if err != nil {
			return nil, err
		}
		parents := map[string]bool{}
		for id, it := range known {
			if !used[id] {
				gone = append(gone, id)
			}
			if it.SeriesID != "" {
				parents[it.SeriesID] = true
			}
			if it.SeasonID != "" {
				parents[it.SeasonID] = true
			}
		}
		for p := range parents {
			if !used[p] {
				gone = append(gone, p)
			}
		}
		titles := make([]string, 0, len(works))
		for _, w := range works {
			titles = append(titles, w.title)
		}
		held, err := b.DB.HeldElsewhere(ctx, gone, c.Library.ID, titles)
		if err != nil {
			return nil, err
		}
		gone = slices.DeleteFunc(gone, func(id string) bool { return held[id] })
	}
	// Written whole: a write that fails leaves the index as it was, and
	// the change is indexed again (changed).
	write := store.IndexWrite{Library: c.Library.ID, Items: items, Pass: pass, Left: left, Found: found, Matches: ms, Gone: gone, At: time.Now()}
	for _, w := range works {
		write.Titles = append(write.Titles, store.TitleFiles{Title: w.title, Files: w.rows})
	}
	if err := b.DB.WriteIndex(ctx, write); err != nil {
		return nil, err
	}
	if err := b.DB.RefreshTitleKeys(ctx); err != nil {
		return nil, err
	}
	st.Pass, st.FullAt, st.ChangesAt = pass, time.Now(), time.Now()
	if err := b.DB.SetCatalogState(ctx, st); err != nil {
		return nil, err
	}
	b.Logger.Info("index: titles indexed", "library", c.Library.ID, "titles", len(works), "items", len(items), "removed", len(gone))
	if b.Built != nil {
		b.Built()
	}
	return nil, nil
}

// title indexes one title folder: what reelid finds there, matched, its
// items and their files.
func (b *Builder) title(ctx context.Context, library string, w *work, used map[string]bool) error {
	if len(w.files) == 0 {
		return nil
	}
	// The folder's files read together, unless two of the library's
	// folders hold the same path in it: then each folder's apart, so both
	// files are kept (as two titles) and a subtitle stays with its own
	// folder's video.
	groups := [][]walk.File{w.files}
	seen := map[string]bool{}
	for _, f := range w.files {
		if seen[f.Rel] {
			groups = byRoot(w.files)
			break
		}
		seen[f.Rel] = true
	}
	for _, files := range groups {
		entries := make([]analyse.Entry, 0, len(files))
		byRel := map[string]walk.File{}
		for _, f := range files {
			entries = append(entries, analyse.Entry{Path: f.Rel, Size: f.Size})
			byRel[f.Rel] = f
		}
		res := analyse.Analyse(entries)
		for _, t := range res.Titles {
			if len(t.Videos) == 0 {
				continue
			}
			if err := b.analysed(ctx, library, w, t, byRel, used); err != nil {
				return err
			}
		}
	}
	return nil
}

// byRoot are files by their library folder, in the order first met.
func byRoot(files []walk.File) [][]walk.File {
	var out [][]walk.File
	at := map[string]int{}
	for _, f := range files {
		i, ok := at[f.Root]
		if !ok {
			i = len(out)
			at[f.Root] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], f)
	}
	return out
}

// seed is what the index already says of a file: its item and version,
// by its path (kept from before), or by its fingerprint after a move.
type seed struct {
	item, source string
	added        time.Time
}

func (b *Builder) seedOf(w *work, f walk.File, known map[string]store.IndexedItem) (seed, bool) {
	p := f.Path()
	if o, ok := w.old[p]; ok {
		return seed{o.ItemID, o.SourceID, o.AddedAt}, true
	}
	if s, ok := w.moved[p]; ok {
		return s, true
	}
	return seed{}, false
}

// analysed indexes one title reelid found in a title folder.
func (b *Builder) analysed(ctx context.Context, library string, w *work, t *analyse.Title, byRel map[string]walk.File, used map[string]bool) error {
	// What the index already knows of these files, and of the folder's
	// files before (an upgraded file keeps its item: its folder).
	var own, departed []string
	for _, v := range t.Videos {
		f := byRel[v.Path]
		if o, ok := w.old[f.Path()]; ok {
			own = append(own, o.ItemID)
		} else if m, ok := w.moved[f.Path()]; ok {
			own = append(own, m.item)
		}
	}
	// Then the folder's items whose files are all gone (one may be this
	// title's, its file upgraded), never another title's still here.
	stays := w.staying()
	for _, o := range w.old {
		if !stays[o.ItemID] {
			departed = append(departed, o.ItemID)
		}
	}
	known, err := b.DB.IndexedItems(ctx, append(slices.Clone(own), departed...))
	if err != nil {
		return err
	}
	// The title's match, from the hint of what the index had it as.
	q := match.QueryOf(t)
	kind := rtmdb.Movie
	if t.Kind == analyse.Show {
		kind = rtmdb.TV
	}
	gone, err := b.DB.Gone(ctx)
	if err != nil {
		return err
	}
	// An ID TMDB removed is dropped: the title is matched afresh. An ID
	// that says no kind is dropped when either kind's title is gone.
	ids := q.IDs[:0]
	for _, id := range q.IDs {
		if id.TMDB != 0 {
			for _, k := range []rtmdb.Kind{rtmdb.Movie, rtmdb.TV} {
				if id.TMDBKind != "" && id.TMDBKind != k {
					continue
				}
				if _, removed := gone[kindName(k)+"/"+strconv.Itoa(id.TMDB)]; removed {
					id.TMDB, id.TMDBKind = 0, ""
					break
				}
			}
		}
		if id.TMDB != 0 || id.IMDB != "" {
			ids = append(ids, id)
		}
	}
	q.IDs = ids
	seriesHint := map[string]string{} // a series' TMDB ID, read once
	hintOf := func(id string) int {
		it := known[id]
		hint := it.TMDB
		if it.Kind == "episode" && it.SeriesID != "" {
			h, ok := seriesHint[it.SeriesID]
			if !ok {
				if s, err := b.DB.IndexedItems(ctx, []string{it.SeriesID}); err == nil {
					h = s[it.SeriesID].TMDB
				}
				seriesHint[it.SeriesID] = h
			}
			hint = h
		}
		if _, removed := gone[kindName(kind)+"/"+hint]; removed {
			return 0 // TMDB removed it: matched afresh
		}
		if n, err := strconv.Atoi(hint); err == nil && n > 0 {
			return n
		}
		return 0
	}
	// What the index had the title as is a hint, weakest of all: it
	// only breaks near ties.
	for _, id := range own {
		if n := hintOf(id); n > 0 {
			q.Hint = &match.Hint{Kind: kind, ID: n}
			break
		}
	}
	// A departed item can be this title only when the new files' name
	// agrees with one of its names: a new film beside an upgraded one
	// would otherwise be matched as it, and take its item.
	fits := b.fits(ctx, w, t, q.Name, kind, hintOf)
	var departedFit []string
	for _, id := range departed {
		if fits(id) {
			departedFit = append(departedFit, id)
		}
	}
	if q.Hint == nil {
		// The departed items' title, only when they all had that one: two
		// films of a collection folder both upgraded would otherwise both
		// take the first one's.
		one := 0
		for i, id := range departedFit {
			if n := hintOf(id); i == 0 || n == one {
				one = n
			} else {
				one = 0
				break
			}
		}
		if one > 0 {
			q.Hint = &match.Hint{Kind: kind, ID: one}
		}
	}
	r, err := match.Match(ctx, b.Source, q)
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		return matchFailed{err}
	}
	tmdbID := ""
	if r.Best != nil && r.Best.Kind == kind {
		tmdbID = strconv.Itoa(r.Best.ID)
	}
	now := time.Now()
	// The film's or the series' item, made by film or series, takes the
	// match.
	before := len(w.items)
	defer func() {
		for _, it := range w.items[min(before, len(w.items)):] {
			if it.Kind == "movie" || it.Kind == "series" {
				if w.matches == nil {
					w.matches = map[string]store.Match{}
				}
				w.matches[it.ID] = matchOf(r, tmdbID)
			}
		}
	}()
	if t.Kind != analyse.Show {
		return b.film(library, w, t, byRel, known, used, tmdbID, fits, now)
	}
	var places map[string]match.Place
	if r.Best != nil && r.Best.Kind == rtmdb.TV {
		b.english(ctx, r.Best.ID, t)
		if places, err = match.Places(ctx, b.Source, t, r.Best.ID); err != nil {
			// TMDB out of reach for a season: this title waits for another
			// try, as one it couldn't match, not the whole change.
			if ctx.Err() != nil {
				return err
			}
			return matchFailed{err}
		}
	}
	return b.series(ctx, library, w, t, byRel, known, used, tmdbID, places, now)
}

// fits says whether a departed item may be title t, named name: when
// that name, or one its files' names say (a lone file in a collection
// folder is named after the folder), agrees with one of the item's names
// (its old files', or its TMDB title's, original and other names
// included); or when neither names anything.
func (b *Builder) fits(ctx context.Context, w *work, t *analyse.Title, name string, kind rtmdb.Kind,
	hintOf func(id string) int) func(id string) bool {
	// A file's name read two ways gives both names.
	fileNames := func(p string) []string {
		base := path.Base(filepath.ToSlash(p))
		return mapped(analyse.ParseName(strings.TrimSuffix(base, path.Ext(base))),
			func(r analyse.NameReading) string { return r.Name })
	}
	names := []string{name}
	for _, v := range t.Videos {
		names = append(names, fileNames(v.Path)...)
	}
	var keys []string
	for _, n := range names {
		if k := analyse.Key(n); k != "" && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	agrees := func(other string) bool {
		k := analyse.Key(other)
		for _, key := range keys {
			if k == "" {
				return false
			}
			a, b := key, k
			if len(a) > len(b) {
				a, b = b, a
			}
			if a == b || strings.HasPrefix(b, a+" ") {
				return true
			}
		}
		return false
	}
	said := map[string]bool{}
	return func(id string) bool {
		if len(keys) == 0 {
			return true
		}
		if ok, done := said[id]; done {
			return ok
		}
		ok := false
		for _, o := range w.old {
			if o.ItemID != id {
				continue
			}
			if slices.ContainsFunc(fileNames(o.Path), agrees) {
				ok = true
				break
			}
		}
		if !ok {
			if n := hintOf(id); n > 0 {
				if t, found, err := b.DB.MatchTitleOf(ctx, kindName(kind), strconv.Itoa(n)); err == nil && found {
					ok = slices.ContainsFunc(append([]string{t.Name, t.OriginalName}, t.Names...), agrees)
				}
			}
		}
		said[id] = ok
		return ok
	}
}

// mapped is f of each of xs.
func mapped[X, Y any](xs []X, f func(X) Y) []Y {
	out := make([]Y, 0, len(xs))
	for _, x := range xs {
		out = append(out, f(x))
	}
	return out
}

// film indexes a film: one item, each version a file (a film in parts, its
// first part's version).
func (b *Builder) film(library string, w *work, t *analyse.Title, byRel map[string]walk.File,
	known map[string]store.IndexedItem, used map[string]bool, tmdbID string, fits func(id string) bool, now time.Time) error {
	item, added := "", now
	for _, v := range t.Videos {
		if s, ok := b.seedOf(w, byRel[v.Path], known); ok && !used[s.item] {
			if item == "" || s.item < item {
				item = s.item
			}
			if !s.added.IsZero() && s.added.Before(added) {
				added = s.added
			}
		}
	}
	if item == "" {
		// None of its files is known: the film its folder held before,
		// whose files are all gone (an upgrade), never one another film
		// here still has; only when there was one such film, else which
		// is this one can't be told (a collection folder's two films both
		// upgraded: each would take the first one's item).
		stays := w.staying()
		one, oneAdded, many := "", time.Time{}, false
		for _, o := range w.old {
			if it, ok := known[o.ItemID]; ok && it.Kind == "movie" && !stays[o.ItemID] && o.ItemID != one && fits(o.ItemID) {
				many = one != ""
				one, oneAdded = o.ItemID, o.AddedAt
			}
			if many {
				break
			}
		}
		if one != "" && !many && !used[one] {
			item, added = one, oneAdded
		}
	}
	if item == "" {
		item = newID()
	}
	used[item] = true
	it := known[item]
	main := byRel[t.Videos[0].Path]
	ci := store.CatalogItem{ID: item, Kind: "movie", Name: t.Name, SortName: store.SortName(t.Name), Year: t.Year, TMDB: tmdbID,
		LibraryID: library, AddedAt: added, FolderName: t.Folder, FileName: path.Base(main.Rel), RuntimeMs: it.RuntimeMs,
		PremiereDate: it.PremiereDate, CommunityRating: it.CommunityRating}
	if ci.Name == "" {
		ci.Name, ci.SortName = path.Base(main.Rel), store.SortName(path.Base(main.Rel))
	}
	w.items = append(w.items, ci)
	b.versions(w, item, t.Videos, byRel, known, added)
	return nil
}

// versions gives an item's videos their versions: a file's version kept,
// or a new one; a film's parts after the first are their first part's
// version, the one with the same label (a 720p cd2 joins the 720p cd1).
func (b *Builder) versions(w *work, item string, videos []*analyse.Video, byRel map[string]walk.File,
	known map[string]store.IndexedItem, added time.Time) {
	taken := map[string]bool{}
	firstPart := map[string]string{} // by version label
	sorted := slices.Clone(videos)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Part < sorted[j].Part })
	for _, v := range sorted {
		f := byRel[v.Path]
		source := ""
		if s, ok := b.seedOf(w, f, known); ok && s.item == item && !taken[s.source] {
			source = s.source
		}
		first, ok := firstPart[v.Version]
		if !ok && len(firstPart) == 1 {
			for _, only := range firstPart { // labels written differently, one version
				first, ok = only, true
			}
		}
		if v.Part > 1 && ok {
			source = first
		} else if source == "" || taken[source] {
			source = newID()
		}
		if v.Part == 1 {
			firstPart[v.Version] = source
		}
		taken[source] = true
		var subs []store.IndexSubtitle
		for _, sub := range v.Subtitles {
			subs = append(subs, store.IndexSubtitle{Path: path.Join(f.Root, sub.Path), Language: sub.Language, Forced: sub.Forced,
				HearingImpaired: sub.HearingImpaired, Default: sub.Default})
		}
		w.rows = append(w.rows, store.IndexFile{Path: f.Path(), Library: f.Library, Title: w.title, Size: f.Size, Modified: f.Mod,
			ItemID: item, SourceID: source, AddedAt: added, Subtitles: subs})
	}
}

// english keeps the English names of a series' seasons whose files name
// their episodes in another language than the server's (one request a
// season, once).
func (b *Builder) english(ctx context.Context, series int, t *analyse.Title) {
	named := map[int][]string{}
	for _, v := range t.Videos {
		if v.Name != "" && v.Season >= 0 {
			named[v.Season] = append(named[v.Season], analyse.Key(v.Name))
		}
	}
	for s, names := range named {
		eps, err := b.Source.Season(ctx, series, s)
		if err != nil {
			continue
		}
		theirs := map[string]bool{}
		for _, e := range eps {
			theirs[analyse.Key(e.Name)] = true
		}
		hits := 0
		for _, n := range names {
			if theirs[n] {
				hits++
			}
		}
		// Most names don't match the stored ones: they're in another
		// language than the server's.
		if 4*hits < 3*len(names) {
			b.Source.EnsureEnglish(ctx, series, s)
		}
	}
}

// episode is one of a series' episodes being indexed: where it is, and
// the files holding it.
type episode struct {
	season, number, end int
	tmdbID              string
	name                string
	videos              []*analyse.Video
}

// series indexes a series: the series, its seasons, its episodes, each
// episode's versions.
func (b *Builder) series(ctx context.Context, library string, w *work, t *analyse.Title, byRel map[string]walk.File, known map[string]store.IndexedItem, used map[string]bool, tmdbID string,
	places map[string]match.Place, now time.Time) error {
	// The series' item: the one its files' episodes are in, kept; first
	// those of files this folder held, before one moved in from another
	// series' folder (a misfiled episode put back keeps neither series
	// from its own ID).
	here := map[string]bool{}
	for _, o := range w.old {
		here[o.ItemID] = true
	}
	seriesID, added, fromHere := "", now, false
	for id, it := range known {
		if it.SeriesID != "" && !used[it.SeriesID] {
			h := here[id]
			if seriesID == "" || (h && !fromHere) || (h == fromHere && it.SeriesID < seriesID) {
				seriesID, fromHere = it.SeriesID, h
			}
		}
		if !it.AddedAt.IsZero() && it.AddedAt.Before(added) {
			added = it.AddedAt
		}
	}
	if seriesID == "" {
		seriesID = newID()
	}
	used[seriesID] = true
	children, err := b.DB.SeriesItems(ctx, seriesID)
	if err != nil {
		return err
	}
	name := t.Name
	if name == "" {
		name = w.title
	}
	w.items = append(w.items, store.CatalogItem{ID: seriesID, Kind: "series", Name: name, SortName: store.SortName(name), Year: t.Year,
		TMDB: tmdbID, LibraryID: library, AddedAt: added, FolderName: t.Folder})

	// Episodes, by where reelid placed each file (else its numbers), and
	// the range it holds: "E01E02" beside "E01" is an episode of its own,
	// not a version of E01.
	eps := map[[3]int]*episode{}
	numberless := map[[2]string]int{}
	var order [][3]int
	for _, v := range t.Videos {
		season, numbers, ids := v.Season, v.Episodes, []int(nil)
		if p, ok := places[v.Path]; ok && len(p.Episodes) > 0 {
			season, numbers, ids = p.Season, p.Episodes, p.IDs
			// A half of a double episode TMDB lists whole ("Name (2)"):
			// that episode's part, in its first part's version.
			if p.Part > 0 && v.Part == 0 {
				half := *v
				half.Part = p.Part
				v = &half
			}
		}
		if season < 0 {
			season = 1
		}
		first, end := 0, 0
		if len(numbers) > 0 {
			first = numbers[0]
			if last := numbers[len(numbers)-1]; len(numbers) > 1 && last > first {
				end = last
			}
		}
		k := [3]int{season, first, end}
		if first == 0 {
			// No number: one episode per name (its versions together), not
			// every numberless file of the season in one. Keys below -1, which no stored episode has (-1 is
			// "none").
			nk := [2]string{strconv.Itoa(season), analyse.Key(numberlessName(v))}
			n, ok := numberless[nk]
			if !ok {
				n = -2 - len(numberless)
				numberless[nk] = n
			}
			k[1] = n
		}
		e, ok := eps[k]
		if !ok {
			e = &episode{season: season, number: first, end: end, name: v.Name}
			if len(ids) > 0 {
				e.tmdbID = strconv.Itoa(ids[0])
			}
			eps[k] = e
			order = append(order, k)
		}
		e.videos = append(e.videos, v)
	}
	// Seasons: kept by number, else an episode's, else new.
	seasons := map[int]string{}
	for _, it := range children {
		if it.Kind == "season" && it.Season >= 0 && !used[it.ID] {
			seasons[it.Season] = it.ID
		}
	}
	for _, it := range known {
		if it.Kind == "episode" && it.SeriesID == seriesID && it.SeasonID != "" && it.Season >= 0 {
			if _, ok := seasons[it.Season]; !ok && !used[it.SeasonID] {
				seasons[it.Season] = it.SeasonID
			}
		}
	}
	for _, k := range order {
		s := k[0]
		if _, ok := seasons[s]; !ok {
			seasons[s] = newID()
		}
	}
	for s, id := range seasons {
		if !slices.ContainsFunc(order, func(k [3]int) bool { return k[0] == s }) {
			continue
		}
		used[id] = true
		n := s
		name := "Season " + strconv.Itoa(s)
		if s == 0 {
			name = "Specials"
		}
		w.items = append(w.items, store.CatalogItem{ID: id, Kind: "season", Name: name, SortName: store.SortName(name),
			SeriesID: seriesID, SeasonNumber: &n, LibraryID: library, AddedAt: added})
	}
	// Each episode's item: its files' kept, else the
	// series' episode at that place, else new.
	byPlace := map[[2]int]string{}
	for _, it := range children {
		if it.Kind == "episode" && !used[it.ID] {
			byPlace[[2]int{it.Season, it.Episode}] = it.ID
		}
	}
	for _, k := range order {
		e := eps[k]
		item, eadded := "", now
		for _, v := range e.videos {
			if s, ok := b.seedOf(w, byRel[v.Path], known); ok && !used[s.item] {
				if item == "" || s.item < item {
					item = s.item
				}
				if !s.added.IsZero() && s.added.Before(eadded) {
					eadded = s.added
				}
			}
		}
		if item == "" && k[1] < -1 {
			// A numberless episode is placed by no number: its file upgraded
			// (all its files gone) keeps its item by name.
			item = departedByName(w, known, seriesID, e.season, numberlessName(e.videos[0]), used)
		}
		if item == "" {
			if id, ok := byPlace[[2]int{k[0], k[1]}]; ok && !used[id] {
				item = id
			} else {
				item = newID()
			}
		}
		used[item] = true
		season, number := e.season, e.number
		ci := store.CatalogItem{ID: item, Kind: "episode", SeriesID: seriesID, SeasonID: seasons[e.season], SeasonNumber: &season,
			LibraryID: library, AddedAt: eadded, TMDB: e.tmdbID, FileName: path.Base(e.videos[0].Path)}
		if e.number > 0 {
			ci.EpisodeNumber = &number
		}
		if e.end > 0 {
			end := e.end
			ci.EpisodeNumberEnd = &end
		}
		ci.Name = e.name
		if ci.Name == "" {
			ci.Name = strings.TrimSuffix(ci.FileName, path.Ext(ci.FileName))
		}
		ci.SortName = store.SortName(ci.Name)
		w.items = append(w.items, ci)
		b.versions(w, item, e.videos, byRel, known, eadded)
	}
	return nil
}

// numberlessName is a numberless episode's name: reelid names an episode
// only after its numbers, so the file's name then, its version label
// aside ("Bloopers 1080p").
func numberlessName(v *analyse.Video) string {
	if v.Name != "" {
		return v.Name
	}
	base := path.Base(v.Path)
	return strings.Replace(strings.TrimSuffix(base, path.Ext(base)), v.Version, "", 1)
}

// departedByName is the departed numberless episode of seriesID's season
// whose old file's name agrees with name (the shorter of the two names
// beginning the longer: the old one's version label isn't known), when
// one does, or one alone does exactly; "" otherwise.
func departedByName(w *work, known map[string]store.IndexedItem, seriesID string, season int, name string, used map[string]bool) string {
	key := analyse.Key(name)
	if key == "" {
		return ""
	}
	stays := w.staying()
	var exact, near []string
	for _, o := range w.old {
		it, ok := known[o.ItemID]
		if !ok || it.Kind != "episode" || it.SeriesID != seriesID || it.Season != season || it.Episode >= 0 ||
			stays[o.ItemID] || used[o.ItemID] {
			continue
		}
		base := path.Base(filepath.ToSlash(o.Path))
		old := analyse.Key(strings.TrimSuffix(base, path.Ext(base)))
		switch {
		case old == key:
			if !slices.Contains(exact, o.ItemID) {
				exact = append(exact, o.ItemID)
			}
		case strings.HasPrefix(old, key+" ") || strings.HasPrefix(key, old+" "):
			if !slices.Contains(near, o.ItemID) {
				near = append(near, o.ItemID)
			}
		}
	}
	switch {
	case len(exact) == 1:
		return exact[0]
	case len(exact) == 0 && len(near) == 1:
		return near[0]
	}
	return ""
}

// Status says where the index stands, for the control panel.
func (b *Builder) Status(ctx context.Context) (catalog.Status, error) {
	st, err := b.DB.CatalogState(ctx)
	if err != nil {
		return catalog.Status{}, err
	}
	titles, err := b.DB.CatalogCounts(ctx)
	if err != nil {
		return catalog.Status{}, err
	}
	unmatched, err := b.DB.CatalogUnmatched(ctx)
	if err != nil {
		return catalog.Status{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return catalog.Status{Titles: titles, Unmatched: unmatched, FullAt: st.FullAt, ChangesAt: st.ChangesAt}, nil
}

// reasonTexts say reelid's doubts about a match in words.
var reasonTexts = map[match.Reason]string{
	match.ReasonWeak:          "No TMDB title fits clearly.",
	match.ReasonClose:         "Other TMDB titles fit nearly as well.",
	match.ReasonNameNear:      "The name is only near the title's names.",
	match.ReasonYearOff:       "The year differs from TMDB's.",
	match.ReasonOtherKind:     "A film taken for a series, or a series for a film.",
	match.ReasonRuntimeOff:    "The film's length is far from TMDB's.",
	match.ReasonLengthsOff:    "The episodes' lengths are far from TMDB's.",
	match.ReasonSeasonsMisfit: "A season on disk that TMDB doesn't have.",
	match.ReasonEpisodesOver:  "An episode number beyond TMDB's count.",
}

// matchOf is reelid's match of a title as the store keeps it: what it's
// taken for, whether that's sure, why not, and the candidates weighed
// (the best first).
func matchOf(r match.Result, tmdbID string) store.Match {
	m := store.Match{TMDB: tmdbID, Sure: r.Confidence == match.Sure && tmdbID != ""}
	for _, why := range r.Reasons {
		text := reasonTexts[why]
		if text == "" {
			text = string(why)
		}
		m.Reasons = append(m.Reasons, store.MatchReason{Code: string(why), Text: text})
	}
	cands := r.Others
	if r.Best != nil {
		cands = append([]match.Candidate{*r.Best}, cands...)
	}
	for _, c := range cands {
		m.Candidates = append(m.Candidates, store.MatchCandidate{TMDB: strconv.Itoa(c.ID), Name: c.Name, Year: c.Year, Score: c.Score})
	}
	return m
}

// kindName is a TMDB kind as the store names it.
func kindName(k rtmdb.Kind) string {
	if k == rtmdb.TV {
		return "series"
	}
	return "movie"
}

// moves finds the pass's new files that are files that left another place
// (moved): those that left its folders in this pass, and those that left
// in another lately (store.DepartedFiles), by fingerprint. A new file is
// read for its fingerprint only when some file left, or a hand fix keeps
// files: a first build reads none. It returns the fingerprints found again, and the files that left
// and weren't, to wait for.
func (b *Builder) moves(ctx context.Context, c walk.Change, works []*work) ([]string, []store.Departed, error) {
	moved, fps := map[string]seed{}, map[string]string{}
	for _, w := range works {
		w.moved, w.fps = moved, fps
	}
	now := map[string]bool{}
	for _, w := range works {
		for _, f := range w.files {
			now[f.Path()] = true
		}
	}
	var leaving []store.IndexFile
	var unknown [][2]string
	for _, w := range works {
		for p, o := range w.old {
			if !now[p] {
				leaving = append(leaving, o)
				if o.Fingerprint == "" {
					unknown = append(unknown, [2]string{o.ItemID, o.SourceID})
				}
			}
		}
	}
	taken, err := b.DB.VersionFingerprints(ctx, unknown)
	if err != nil {
		return nil, nil, err
	}
	pool, err := b.DB.DepartedFiles(ctx)
	if err != nil {
		return nil, nil, err
	}
	var left []store.Departed
	for _, o := range leaving {
		fp := o.Fingerprint
		if fp == "" {
			fp = taken[[2]string{o.ItemID, o.SourceID}]
		}
		if fp != "" {
			d := store.Departed{Fingerprint: fp, ItemID: o.ItemID, SourceID: o.SourceID, AddedAt: o.AddedAt}
			pool[fp] = d
			left = append(left, d)
		}
	}
	// A hand fix keeping files: new files are read too, so a fixed one
	// back under a new item is written as fixed (store.FixesKeepFiles).
	fixed, err := b.DB.FixesKeepFiles(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(pool) == 0 && !fixed {
		return nil, nil, nil
	}
	libs := files.NewLibraries(c.Library.Folders)
	var found []string
	for _, w := range works {
		for _, f := range w.files {
			p := f.Path()
			if _, ok := w.old[p]; ok {
				continue
			}
			file, err := libs.Open(p)
			if err != nil {
				continue // unreadable now: a new file
			}
			fp, err := files.Fingerprint(file)
			file.Close()
			if err != nil {
				continue
			}
			fps[p] = fp
			if d, ok := pool[fp]; ok {
				moved[p] = seed{d.ItemID, d.SourceID, d.AddedAt}
				delete(pool, fp)
				found = append(found, fp)
			}
		}
	}
	// What left and wasn't found again is waited for.
	gone := left[:0]
	for _, d := range left {
		if _, still := pool[d.Fingerprint]; still {
			gone = append(gone, d)
		}
	}
	return found, gone, nil
}
