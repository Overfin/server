// Package walk keeps the files of Overfin's libraries: what each library's
// folders hold (path, size, date), from Linux's file events (inotify) as
// they happen, and from a walk of the folders now and then, which catches
// what events can't see (a change made from another machine on a network
// share). It reads names and sizes only, never a file's content.
//
// A file still being written (its size or date changed in the last
// Settle) waits until it's still; partial downloads (.part, .!qB) and
// hidden files are left out. A file a walk no longer finds where it read
// is gone at once (a rename seen by a walk alone is then one change); a
// folder that can't be read keeps its files, and a library folder that
// reads as empty keeps its titles until it holds some again: a network
// share's hiccup can make a folder look empty.
package walk

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/overfin/server/internal/files"
)

// Library is a library to keep: its ID and folders.
type Library struct {
	ID      string
	Folders []string
}

// File is a file of a library: its library, the library folder it's in
// (Root), its path from there with "/" between names (Rel), its size and
// date.
type File struct {
	Library, Root, Rel string
	Size               int64
	Mod                time.Time
}

// Path is the file's full path.
func (f File) Path() string { return filepath.Join(f.Root, filepath.FromSlash(f.Rel)) }

// Title is the folder (or the loose file) a file's title is in: the
// first name of its path in its library folder.
func (f File) Title() string {
	if i := strings.IndexByte(f.Rel, '/'); i >= 0 {
		return f.Rel[:i]
	}
	return f.Rel
}

// Change says a library's files changed: all its files now, and the
// titles (Title) that gained, lost or changed one.
type Change struct {
	Library Library
	Files   []File
	Titles  []string
	// Complete: told after a whole walk, Files are every title the
	// library holds, but those whose files are still being written
	// (Waiting): a title the index has and neither names left while
	// Overfin wasn't looking.
	Complete bool
	Waiting  []string
}

// Walker keeps the libraries' files.
type Walker struct {
	// Libraries are the libraries to keep, asked at each walk.
	Libraries func(ctx context.Context) ([]Library, error)
	// Changed is told of each library whose files changed, one at a time.
	Changed func(ctx context.Context, c Change)
	// Walked is told once, when the first walk is over: every library's
	// files then told to Changed (nil: not told).
	Walked func()
	// Again are a library's titles to tell Changed of at each whole walk,
	// changed or not: those the index left for another try (nil: none).
	Again func(library string) []string
	// Every is how often the folders are walked (the events' safety net);
	// Settle, how long a file must stay unchanged to be counted.
	Every, Settle time.Duration
	Logger        *slog.Logger
	now           func() time.Time

	mu    sync.Mutex
	libs  []Library
	files map[string]File // by full path: the files counted
	// seen are the files found but still changing, by full path, with
	// when they were last seen to change.
	seen map[string]seenFile
	// held are counted files gone while a new file of their title is
	// still settling, by full path, with when first missed: an upgrade
	// (the old file deleted, the new one still being written or just
	// copied) is one change, so the new file keeps the item.
	held   map[string]time.Time
	events *events
	wake   chan struct{}
	// owned says a folder is one of Overfin's own; files.Owned when nil.
	owned func(string) bool
	// unread are the titles, by library, the last walk couldn't read all
	// of.
	unread map[string]map[string]bool
	// again asks for a whole walk now (Walk).
	again bool
}

type seenFile struct {
	file    File
	changed time.Time
}

func (w *Walker) clock() time.Time {
	if w.now != nil {
		return w.now()
	}
	return time.Now()
}

// Files are a library's files counted now, by path.
func (w *Walker) Files(library string) []File {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []File
	for _, f := range w.files {
		if f.Library == library {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b File) int { return strings.Compare(a.Rel, b.Rel) })
	return out
}

// Run keeps the files until ctx ends: a walk now (the files' first
// count), then events as they come, and a walk every Every.
func (w *Walker) Run(ctx context.Context) {
	w.mu.Lock()
	w.files, w.seen = map[string]File{}, map[string]seenFile{}
	w.wake = make(chan struct{}, 1)
	w.mu.Unlock()
	ev, err := newEvents()
	if err != nil {
		w.Logger.Warn("file events unavailable: the libraries are walked only", "err", err)
	} else {
		w.events = ev
		defer ev.close()
		go ev.read(ctx, w.Wake)
	}
	last := time.Time{}
	walked := false
	for {
		if ctx.Err() != nil {
			return
		}
		full := w.clock().Sub(last) >= w.Every || (w.events != nil && w.events.overflowed()) || w.takeAgain()
		var err error
		if full {
			err = w.walk(ctx)
			if err == nil {
				last = w.clock()
				if !walked && w.Walked != nil {
					w.Walked()
				}
				walked = true
			}
		} else {
			err = w.dirty(ctx)
		}
		if err != nil && ctx.Err() == nil {
			w.Logger.Warn("walking the libraries", "err", err)
		}
		// Files still changing are looked at again once they may be still.
		wait := w.Every - w.clock().Sub(last)
		if w.pending() {
			wait = min(wait, w.Settle)
		}
		// A whole walk that failed (the libraries unreadable from the
		// database, say) is tried again in a moment, not every second.
		if full && err != nil {
			wait = max(wait, failedWait)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(max(wait, time.Second)):
		case <-w.wake:
			// A burst of events comes as one: a moment to gather them.
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
	}
}

// failedWait is how long a whole walk that failed waits to be tried again.
var failedWait = time.Minute

// Wake has the walker look at what events said now.
func (w *Walker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Walk has the walker walk every library's folders now: a library was
// added, changed or removed.
func (w *Walker) Walk() {
	w.mu.Lock()
	w.again = true
	w.mu.Unlock()
	w.Wake()
}

func (w *Walker) takeAgain() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	again := w.again
	w.again = false
	return again
}

// pending says a pass is due: files settling, or gone ones held for
// them (released by a pass, not left until the next whole walk).
func (w *Walker) pending() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.seen) > 0 || len(w.held) > 0
}

func (w *Walker) isOwned(path string) bool {
	if w.owned != nil {
		return w.owned(path)
	}
	return files.Owned(path)
}

// skip says a name isn't a file of the library: hidden, or a partial
// download.
func skip(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".!qB") ||
		strings.HasSuffix(name, ".!ut") || strings.HasSuffix(name, ".crdownload")
}

// walk walks every library folder: their files counted again, folders
// watched, files gone removed once confirmed.
func (w *Walker) walk(ctx context.Context) error {
	libs, err := w.Libraries(ctx)
	if err != nil {
		return err
	}
	found := map[string]File{}
	var dirs []string
	// unread are the titles a folder of couldn't be read this walk: not
	// taken for gone (Change.Waiting); unreadable, the folders and files
	// themselves, whose files stay as they were.
	unread := map[string]map[string]bool{}
	var unreadable []string
	for _, lib := range libs {
		for _, root := range lib.Folders {
			if w.isOwned(root) {
				continue // never a library's: its files leave
			}
			// A folder two libraries have is the first's, as events see it
			// (libraryOf).
			if id, at, _ := libraryOf(libs, root); id != lib.ID || at != root {
				continue
			}
			before := len(found)
			// A library folder that is itself a link is walked where it
			// leads (WalkDir doesn't follow it), its files still named
			// under the folder as set.
			from := root
			if info, err := os.Lstat(root); err == nil && info.Mode()&fs.ModeSymlink != 0 {
				if real, err := filepath.EvalSymlinks(root); err == nil {
					from = real
				}
			}
			err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if from != root {
					rel, rerr := filepath.Rel(from, path)
					if rerr != nil {
						return nil
					}
					path = filepath.Join(root, rel)
				}
				if err != nil {
					if path == root {
						return err
					}
					if rel, rerr := filepath.Rel(root, path); rerr == nil {
						if unread[lib.ID] == nil {
							unread[lib.ID] = map[string]bool{}
						}
						title, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
						unread[lib.ID][title] = true
					}
					unreadable = append(unreadable, path)
					return nil // unreadable now: the next walk
				}
				if path != root && skip(d.Name()) {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if d.IsDir() {
					// Overfin's own folders are never a library's.
					if w.isOwned(path) {
						return filepath.SkipDir
					}
					// Another library's folder inside this one is that
					// library's (the deepest, as files.Resolve has it).
					if _, at, _ := libraryOf(libs, path); path != root && at != root {
						return filepath.SkipDir
					}
					dirs = append(dirs, path)
					return nil
				}
				if !d.Type().IsRegular() {
					return nil
				}
				f, ok := fileOf(lib.ID, root, path)
				if ok {
					found[path] = f
				}
				return nil
			})
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				// A library folder that can't be read now (a share down):
				// its files stay as they were.
				w.Logger.Warn("a library folder can't be read now", "library", lib.ID, "err", err)
				unreadable = append(unreadable, root)
				continue
			}
			// A library folder that reads as empty while it had files (a
			// share not mounted): its files stay as they were (decided
			// 2026-12-03; a library emptied on purpose is removed in the
			// control panel).
			if len(found) == before {
				had := false
				w.mu.Lock()
				for _, f := range w.files {
					if f.Root == root {
						had = true
						break
					}
				}
				w.mu.Unlock()
				if had {
					w.Logger.Warn("a library folder reads as empty: its files are kept until it holds some again", "library", lib.ID)
					unreadable = append(unreadable, root)
				}
			}
		}
	}
	// What couldn't be read stays as it was, but a file another library
	// found this walk (a library folder inside that one) is that one's.
	w.mu.Lock()
	for p, f := range w.files {
		if _, ok := found[p]; ok {
			continue
		}
		for _, u := range unreadable {
			if p == u || strings.HasPrefix(p, u+string(filepath.Separator)) {
				found[p] = f
				break
			}
		}
	}
	w.mu.Unlock()
	if w.events != nil {
		w.events.watch(dirs)
	}
	w.mu.Lock()
	w.libs = libs
	changed := w.apply(found, nil, true)
	w.mu.Unlock()
	w.mu.Lock()
	w.unread = unread
	w.mu.Unlock()
	w.tell(ctx, changed, true)
	return nil
}

// holds says whether a library folder can be read and holds something.
func holds(root string) bool {
	f, err := os.Open(root)
	if err != nil {
		return false
	}
	defer f.Close()
	names, _ := f.Readdirnames(1)
	return len(names) > 0
}

// dirty looks again at the folders events named: their files counted
// again, new folders walked and watched.
func (w *Walker) dirty(ctx context.Context) error {
	var dirs []string
	if w.events != nil {
		dirs = w.events.dirty()
	}
	w.mu.Lock()
	libs := w.libs
	w.mu.Unlock()
	found := map[string]File{}
	looked := map[string]bool{}
	var watch []string
	for _, dir := range dirs {
		lib, root, ok := libraryOf(libs, dir)
		if !ok {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			// Gone, its files with it; but not when its library folder
			// is gone or empty too (a share not mounted): as it was, as
			// a folder that can't be read, until a walk reads it.
			if errors.Is(err, fs.ErrNotExist) && holds(root) {
				looked[dir] = true
			}
			continue
		}
		// A library folder that reads as empty (a share unmounted from
		// it): its files stay, as in the whole walk.
		if dir == root && len(entries) == 0 {
			continue
		}
		looked[dir] = true
		// A folder in it that's gone (deleted, or renamed: a move) takes
		// its files with it now, not at the next walk, so a file moved
		// within the libraries leaves in the same pass it arrives.
		there := map[string]bool{}
		for _, e := range entries {
			there[e.Name()] = true
		}
		w.mu.Lock()
		for p := range w.files {
			rel, ok := strings.CutPrefix(p, dir+string(filepath.Separator))
			if !ok {
				continue
			}
			if child, _, nested := strings.Cut(rel, string(filepath.Separator)); nested && !there[child] {
				looked[filepath.Dir(p)] = true
			}
		}
		w.mu.Unlock()
		for _, e := range entries {
			path := filepath.Join(dir, e.Name())
			if skip(e.Name()) {
				continue
			}
			if e.IsDir() {
				// A new folder (a series, a season) and what it already holds.
				filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
					if err != nil || skip(d.Name()) && p != path {
						if err == nil && d.IsDir() {
							return filepath.SkipDir
						}
						return nil
					}
					if d.IsDir() {
						if w.isOwned(p) {
							return filepath.SkipDir
						}
						watch = append(watch, p)
						looked[p] = true
					} else if d.Type().IsRegular() {
						if f, ok := fileOf(lib, root, p); ok {
							found[p] = f
						}
					}
					return nil
				})
				continue
			}
			if e.Type().IsRegular() {
				if f, ok := fileOf(lib, root, path); ok {
					found[path] = f
				}
			}
		}
	}
	if w.events != nil {
		w.events.watch(watch)
	}
	// Files still changing are looked at again, named by an event or not.
	w.mu.Lock()
	var waiting []seenFile
	for _, s := range w.seen {
		waiting = append(waiting, s)
	}
	w.mu.Unlock()
	for _, s := range waiting {
		p := s.file.Path()
		if _, ok := found[p]; ok {
			continue
		}
		if f, ok := fileOf(s.file.Library, s.file.Root, p); ok {
			found[p] = f
		} else {
			looked[filepath.Dir(p)] = true // gone before it was still
		}
	}
	w.mu.Lock()
	changed := w.apply(found, looked, false)
	w.mu.Unlock()
	w.tell(ctx, changed, false)
	return nil
}

// libraryOf is the library and library folder a folder is in: the
// deepest library folder holding it (as files.Resolve has it), the first
// listed of a folder two libraries have.
func libraryOf(libs []Library, dir string) (string, string, bool) {
	id, at := "", ""
	for _, l := range libs {
		for _, root := range l.Folders {
			if (dir == root || strings.HasPrefix(dir, root+string(filepath.Separator))) && len(root) > len(at) {
				id, at = l.ID, root
			}
		}
	}
	return id, at, at != ""
}

// fileOf is the file at path, as the library counts it.
func fileOf(library, root, path string) (File, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return File{}, false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return File{}, false
	}
	return File{Library: library, Root: root, Rel: filepath.ToSlash(rel), Size: info.Size(), Mod: info.ModTime()}, true
}

// holdFor, in Settles, is the longest a gone file waits for a new file of
// its title to settle (a download that never ends): an hour by default.
const holdFor = 60

// apply counts what was found: from a whole walk (full: a file not found
// is removed once two walks in a row miss it), or from the folders looked
// at again (looked: a file of theirs not found is gone). New and changed
// files are counted once still for Settle. It says the titles that
// changed, by library. w.mu is held.
func (w *Walker) apply(found map[string]File, looked map[string]bool, full bool) map[string]map[string]bool {
	now := w.clock()
	changed := map[string]map[string]bool{}
	mark := func(f File) {
		if changed[f.Library] == nil {
			changed[f.Library] = map[string]bool{}
		}
		changed[f.Library][f.Title()] = true
	}
	for p, f := range found {
		old, counted := w.files[p]
		if counted && old.Size == f.Size && old.Mod.Equal(f.Mod) {
			delete(w.seen, p)
			// The same file, now another library's (a library folder
			// added inside another's): it moves at once.
			if old.Library != f.Library || old.Root != f.Root {
				w.files[p] = f
				mark(old)
				mark(f)
			}
			continue
		}
		s, waiting := w.seen[p]
		if !waiting || s.file.Size != f.Size || !s.file.Mod.Equal(f.Mod) {
			// New or still changing: counted once still for Settle.
			w.seen[p] = seenFile{file: f, changed: now}
			if now.Sub(f.Mod) < w.Settle {
				continue
			}
			// Written long ago (found on a first walk): counted at once.
		} else if now.Sub(s.changed) < w.Settle {
			continue
		}
		delete(w.seen, p)
		w.files[p] = f
		mark(f)
	}
	// A file that was settling and is gone (a download cancelled) holds
	// nothing back: forgotten before what's settling is known.
	for p := range w.seen {
		if _, ok := found[p]; !ok && (full || looked[filepath.Dir(p)]) {
			delete(w.seen, p)
		}
	}
	settling := map[[2]string]bool{}
	for _, s := range w.seen {
		settling[[2]string{s.file.Library, s.file.Title()}] = true
	}
	for p, f := range w.files {
		if _, ok := found[p]; ok {
			delete(w.held, p)
			continue
		}
		// Not found where it was read: gone (moved or deleted), at once,
		// so a move seen by a walk alone is one change, the file found
		// again (by fingerprint) in the same pass it left. Unless a new
		// file of its title is still settling: then once that one is
		// counted, in the same change (an upgrade), or after holdFor.
		_, wasHeld := w.held[p]
		if wasHeld && !full && !looked[filepath.Dir(p)] && !gone(p) {
			// Put back where it was, its folder not read: it stays, and
			// holds no pass due until the next whole walk.
			delete(w.held, p)
			continue
		}
		if full || looked[filepath.Dir(p)] || wasHeld && gone(p) {
			if settling[[2]string{f.Library, f.Title()}] {
				if w.held == nil {
					w.held = map[string]time.Time{}
				}
				since, ok := w.held[p]
				if !ok {
					w.held[p], since = now, now
				}
				if now.Sub(since) < holdFor*w.Settle {
					continue
				}
			}
			delete(w.held, p)
			delete(w.files, p)
			mark(f)
		}
	}
	return changed
}

// gone says a held file is still not there (its folder may not be
// looked at again when its title's new file is: a new season folder).
func gone(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// tell tells Changed of each library whose titles changed.
func (w *Walker) tell(ctx context.Context, changed map[string]map[string]bool, full bool) {
	if w.Changed == nil {
		return
	}
	w.mu.Lock()
	libs := w.libs
	waiting := map[string]map[string]bool{}
	for _, s := range w.seen {
		if waiting[s.file.Library] == nil {
			waiting[s.file.Library] = map[string]bool{}
		}
		waiting[s.file.Library][s.file.Title()] = true
	}
	for lib, titles := range w.unread {
		for t := range titles {
			if waiting[lib] == nil {
				waiting[lib] = map[string]bool{}
			}
			waiting[lib][t] = true
		}
	}
	w.mu.Unlock()
	for _, lib := range libs {
		titles := changed[lib.ID]
		if full && w.Again != nil {
			for _, t := range w.Again(lib.ID) {
				if titles == nil {
					titles = map[string]bool{}
				}
				titles[t] = true
			}
		}
		if len(titles) == 0 {
			continue
		}
		list := make([]string, 0, len(titles))
		for t := range titles {
			list = append(list, t)
		}
		slices.Sort(list)
		c := Change{Library: lib, Files: w.Files(lib.ID), Titles: list, Complete: full}
		if full {
			for t := range waiting[lib.ID] {
				c.Waiting = append(c.Waiting, t)
			}
			slices.Sort(c.Waiting)
		}
		w.Changed(ctx, c)
	}
}

// ErrNoEvents is a system without file events.
var ErrNoEvents = errors.New("walk: no file events")
