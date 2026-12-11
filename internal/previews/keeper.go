package previews

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/media"
	"github.com/overfin/server/internal/streak"
)

// unusedFor is how long previews no file has are kept: a file being moved
// isn't caught halfway.
const unusedFor = 7 * 24 * time.Hour

// retryAfter is how long a file ffmpeg failed on waits to be tried again.
const retryAfter = 7 * 24 * time.Hour

// newFor is how long a file counts as a new arrival: made before the rest.
const newFor = 7 * 24 * time.Hour

// Keeper keeps every file's previews: it fingerprints the libraries'
// files, makes those missing, the new arrivals first then the most valued, while
// the operator has seek-bar previews on, and deletes those no file has had
// for a week.
type Keeper struct {
	wake     chan struct{}
	wakeOnce sync.Once

	Store  *Store
	DB     Database
	Maker  Maker
	Format Format
	// Files lists the libraries' files (Overfin's index).
	Files func(ctx context.Context, each func(media.VideoFile) bool) error
	// Libraries are the libraries' folders (rule 78): a file whose real
	// path isn't under one is never read.
	Libraries func(ctx context.Context) (files.Libraries, error)
	// On says whether the operator has seek-bar previews on.
	On func(ctx context.Context) (bool, error)
	// Hardware are ffmpeg's options for the GPU the operator chose, asked
	// at each pass (HardwareFor); nil decodes on the processor.
	Hardware func(ctx context.Context) []string
	// Made, if set, is told when sets were made or taken over (the first
	// at once, then at most every tellEvery, and at a pass's end): the
	// copy index puts their layouts on its copies, which players read.
	Made   func()
	Every  time.Duration
	Logger *slog.Logger
	now    func() time.Time
	// retry is failedWait's wait, for tests.
	retry time.Duration
	// suspects are the files that failed once (streak).
	suspects streak.Suspects
}

// Run keeps previews until ctx ends: a pass now, then every Every (a
// minute after a failed one), or at once when woken (Wake: the panel
// switched them on).
func (k *Keeper) Run(ctx context.Context) {
	k.Store.clearMaking()
	for {
		wait := k.Every
		if err := k.pass(ctx); err != nil && ctx.Err() == nil {
			k.Logger.Warn("seek-bar previews", "err", err)
			wait = min(wait, k.failedWait())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		case <-k.woken():
		}
	}
}

// Wake starts a pass now rather than at the next one (an action in the
// panel shows at once); a pass under way is followed by another.
func (k *Keeper) Wake() {
	select {
	case k.woken() <- struct{}{}:
	default:
	}
}

// failedWait is how long a failed pass waits for the next: a minute, not
// Every (nothing is made until a pass gets through).
func (k *Keeper) failedWait() time.Duration {
	if k.retry > 0 {
		return k.retry
	}
	return time.Minute
}

func (k *Keeper) woken() chan struct{} {
	k.wakeOnce.Do(func() { k.wake = make(chan struct{}, 1) })
	return k.wake
}

func (k *Keeper) clock() time.Time {
	if k.now != nil {
		return k.now()
	}
	return time.Now()
}

// todo is a file whose previews are to be made.
type todo struct {
	fp, path string
	itemID   string
	added    bool // a new arrival
}

// pass fingerprints every file, makes the missing ones (while on), and
// deletes the long unused.
func (k *Keeper) pass(ctx context.Context) error {
	start := k.clock()
	on, err := k.On(ctx)
	if err != nil {
		return err
	}
	if k.Hardware != nil {
		k.Maker.Hardware = k.Hardware(ctx)
	}
	failed, err := k.DB.PreviewsFailedSince(ctx, start.Add(-retryAfter))
	if err != nil {
		return err
	}
	libs, err := k.Libraries(ctx)
	if err != nil {
		return err
	}
	var queue []todo
	seen := map[string]bool{}        // fingerprints
	versions := map[[2]string]bool{} // item and source IDs
	listed := 0
	err = k.Files(ctx, func(f media.VideoFile) bool {
		if ctx.Err() != nil {
			return false
		}
		listed++
		versions[[2]string{f.ItemID, f.SourceID}] = true
		if f.Parts > 1 {
			return true // a stacked film: its first part's pictures alone would be shown along all of it
		}
		fp, real, newFile, err := k.fingerprint(ctx, libs, f, start)
		if err != nil {
			return true // unreadable now, or not a library's: next pass
		}
		if seen[fp] {
			return true // another copy of the same file
		}
		seen[fp] = true
		if _, ok := k.Store.Get(fp); ok {
			return true
		}
		// A file ffmpeg failed on (sound only, a broken release) waits
		// retryAfter.
		if !failed[fp] {
			queue = append(queue, todo{fp: fp, path: real, itemID: f.ItemID, added: newFile})
		}
		return true
	})
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if listed > 0 {
		// Versions not listed are gone; their previews, once unused a week.
		if err := k.DB.ForgetPreviewFiles(ctx, versions); err != nil {
			return err
		}
		if err := k.sweep(ctx, start); err != nil {
			return err
		}
	}
	if !on || len(queue) == 0 {
		return nil
	}
	ranks, err := k.DB.ItemRanks(ctx)
	if err != nil {
		return err
	}
	slices.SortStableFunc(queue, func(a, b todo) int {
		// A file that failed once is tried after the rest.
		if sa, sb := k.suspects.Has(a.fp), k.suspects.Has(b.fp); sa != sb {
			if sb {
				return -1
			}
			return 1
		}
		if a.added != b.added {
			if a.added {
				return -1
			}
			return 1
		}
		ra, rb := ranks[a.itemID], ranks[b.itemID]
		switch {
		case ra == rb:
			return 0
		case ra == 0:
			return 1
		case rb == 0:
			return -1
		}
		return ra - rb
	})
	made := 0
	failures := streak.Pass{Suspects: &k.suspects}
	var told time.Time // when Made was last told, during this pass
	untold := false    // sets made since
	for _, t := range queue {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if on, err := k.On(ctx); err != nil || !on {
			break
		}
		// Opened again through the libraries' checks, and still the file
		// fingerprinted (a swap since): ffmpeg reads that one.
		file, err := libs.Open(t.path)
		if err != nil {
			continue // unreadable now: next pass
		}
		if fp, err := files.Fingerprint(file); err != nil || fp != t.fp {
			file.Close()
			continue
		}
		_, err = k.Maker.Make(ctx, k.Store, t.fp, file.File, k.Format)
		file.Close()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// Not the file's (ffmpeg couldn't start, a disk full): the
			// pass ends, tried again soon, and no file waits a week for it.
			if !errors.Is(err, errFileFailed) {
				return err
			}
			// Recorded at its second failure, in a later pass: three
			// in a row are the machine's, likelier than the files'.
			record, stop := failures.Failed(t.fp)
			if record {
				k.Logger.Warn("seek-bar previews of a file failed again; tried again in a week", "item", t.itemID, "err", err)
				k.DB.PreviewFailed(ctx, t.fp, k.clock())
				continue
			}
			k.Logger.Warn("seek-bar previews of a file failed; tried again at the next pass", "item", t.itemID, "err", err)
			if stop {
				k.Logger.Warn("seek-bar previews failed for several files in a row: the pass stops")
				break
			}
			continue
		}
		failures.Went(t.fp)
		made++
		untold = true
		if made%100 == 0 {
			k.Logger.Info("seek-bar previews made", "files", made, "of", len(queue))
		}
		// Each set reaches players soon after it's made, not at the
		// pass's end, hours later on a library being started; a pass
		// making sets every few seconds (a GPU) doesn't start a copy
		// index pass for each.
		if now := k.clock(); told.IsZero() || now.Sub(told) >= tellEvery {
			told, untold = now, false
			k.made()
		}
	}
	if made > 0 {
		k.Logger.Info("seek-bar previews made", "files", made)
	}
	if untold {
		k.made()
	}
	return nil
}

// tellEvery is how often, at most, a pass tells Made of the sets it made.
const tellEvery = time.Minute

// made tells Made, if set.
func (k *Keeper) made() {
	if k.Made != nil {
		k.Made()
	}
}

// fingerprint is a version's fingerprint (files.Cache) and its real path,
// for ffmpeg to read; the file must be a library's (files.Libraries.Open).
// newFile says the file arrived lately.
func (k *Keeper) fingerprint(ctx context.Context, libs files.Libraries, f media.VideoFile, now time.Time) (string, string, bool, error) {
	file, err := libs.Open(f.Path)
	if err != nil {
		return "", "", false, err
	}
	defer file.Close()
	newFile := now.Sub(file.Info.ModTime()) < newFor
	fp, err := files.Cache{DB: k.DB}.Fingerprint(ctx, f.ItemID, f.SourceID, file, now)
	return fp, file.Real, newFile, err
}

// sweep deletes previews no file has had for a week.
func (k *Keeper) sweep(ctx context.Context, now time.Time) error {
	all, err := k.Store.All()
	if err != nil {
		return err
	}
	used, err := k.DB.PreviewFingerprints(ctx)
	if err != nil {
		return err
	}
	var unused []string
	for _, fp := range all {
		if !used[fp] {
			unused = append(unused, fp)
		}
	}
	gone, err := k.DB.UnusedPreviews(ctx, unused, now, now.Add(-unusedFor))
	if err != nil {
		return err
	}
	for _, fp := range gone {
		if err := k.Store.Remove(fp); err != nil {
			return err
		}
	}
	if len(gone) > 0 {
		k.Logger.Info("seek-bar previews of files gone for a week deleted", "sets", len(gone))
	}
	return nil
}

// ForVersion is a version's previews in the store: its fingerprint and
// set; ok is false when the store has none (yet).
func (k *Keeper) ForVersion(ctx context.Context, itemID, sourceID string) (fp string, set Set, ok bool) {
	if k == nil {
		return "", Set{}, false
	}
	pf, found, err := k.DB.PreviewFileOf(ctx, itemID, sourceID)
	if err != nil || !found {
		return "", Set{}, false
	}
	set, ok = k.Store.Get(pf.Fingerprint)
	return pf.Fingerprint, set, ok
}
