package overfin

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	rtmdb "github.com/C0PT3R/reelid/tmdb"
	"github.com/overfin/server/internal/jellyfin"
	"github.com/overfin/server/internal/store"
)

// reelidOrders answers a series' other orders (TMDB's episode groups) for
// reelid, through its own client, with Overfin's TMDB token: only asked
// when a series' files are numbered otherwise than TMDB's default order.
type reelidOrders struct {
	token func(ctx context.Context) string
	cache string

	mu  sync.Mutex
	tok string
	c   *rtmdb.Client
}

func (o *reelidOrders) client(ctx context.Context) (*rtmdb.Client, error) {
	tok := o.token(ctx)
	if tok == "" {
		return nil, rtmdb.ErrNotFound
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.c == nil || o.tok != tok {
		o.c, o.tok = rtmdb.NewClient(tok, o.cache, 4), tok
	}
	return o.c, nil
}

func (o *reelidOrders) Orders(ctx context.Context, id int) ([]rtmdb.Order, error) {
	c, err := o.client(ctx)
	if err != nil {
		return nil, nil
	}
	return c.Orders(ctx, id)
}

func (o *reelidOrders) OrderSeasons(ctx context.Context, order string) ([]rtmdb.OrderSeason, error) {
	c, err := o.client(ctx)
	if err != nil {
		return nil, err
	}
	return c.OrderSeasons(ctx, order)
}

// indexedVersions are the index's versions as the keepers read files
// (jellyfin.VideoFile, the record's type until Jellyfin goes): Overfin's
// items and versions, their files from the walk, and the subtitle files
// beside each as reelid reads their names.
func indexedVersions(ctx context.Context, db *store.Store) ([]jellyfin.VideoFile, error) {
	files, err := db.IndexFiles(ctx, "", "")
	if err != nil {
		return nil, err
	}
	return versionsOf(files), nil
}

// itemVersions are one item's versions (indexedVersions), read alone.
func itemVersions(ctx context.Context, db *store.Store, item string) ([]jellyfin.VideoFile, error) {
	files, _, err := db.ItemIndexFiles(ctx, item)
	if err != nil {
		return nil, err
	}
	return versionsOf(files), nil
}

// externalIndex numbers the subtitle files beside a video, as their
// tracks' streams: past any stream index a file has (ffprobe's).
const externalIndex = 10_000

// subtitleCodecs are the subtitle files Overfin reads, by extension, as
// the registry names their formats.
var subtitleCodecs = map[string]string{".srt": "subrip", ".ass": "ass", ".ssa": "ssa", ".vtt": "webvtt", ".sup": "hdmv_pgs_subtitle"}

// versionsOf groups files into versions (a version's parts are its
// files), each as a VideoFile, by item and version.
func versionsOf(files map[string]store.IndexFile) []jellyfin.VideoFile {
	type version struct {
		item, source string
		paths        []string
		size         int64
	}
	byVersion := map[[2]string]*version{}
	for p, f := range files {
		k := [2]string{f.ItemID, f.SourceID}
		v := byVersion[k]
		if v == nil {
			v = &version{item: f.ItemID, source: f.SourceID}
			byVersion[k] = v
		}
		v.paths = append(v.paths, p)
		if len(v.paths) == 1 || p < v.paths[0] {
			v.size = f.Size
		}
	}
	out := make([]jellyfin.VideoFile, 0, len(byVersion))
	for _, v := range byVersion {
		sort.Strings(v.paths)
		main := v.paths[0]
		vf := jellyfin.VideoFile{ItemID: v.item, SourceID: v.source, Path: main, Size: v.size, Parts: len(v.paths),
			Container: strings.TrimPrefix(strings.ToLower(filepath.Ext(main)), ".")}
		n := 0
		for _, sub := range files[main].Subtitles {
			codec := subtitleCodecs[strings.ToLower(filepath.Ext(sub.Path))]
			if codec == "" {
				continue
			}
			index := externalIndex + n
			n++
			vf.Streams = append(vf.Streams, jellyfin.MediaStream{Index: index, Type: "Subtitle", Codec: codec, Language: sub.Language,
				IsDefault: sub.Default, IsForced: sub.Forced, IsHearingImpaired: sub.HearingImpaired, IsExternal: true,
				IsTextSubtitleStream: codec != "hdmv_pgs_subtitle"})
			if vf.SubtitleFiles == nil {
				vf.SubtitleFiles = map[int]string{}
			}
			vf.SubtitleFiles[index] = sub.Path
		}
		out = append(out, vf)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ItemID != out[j].ItemID {
			return out[i].ItemID < out[j].ItemID
		}
		return out[i].SourceID < out[j].SourceID
	})
	return out
}

// indexedFiles lists the index's versions for a keeper, once the
// libraries' first walk is over (ready): none before, so a keeper never
// takes the files of a library not indexed yet for gone (a first index
// is built a library at a time, and a keeper forgets what isn't listed).
func indexedFiles(db *store.Store, ready *atomic.Bool) func(ctx context.Context, each func(jellyfin.VideoFile) bool) error {
	return func(ctx context.Context, each func(jellyfin.VideoFile) bool) error {
		if !ready.Load() {
			return nil
		}
		vs, err := indexedVersions(ctx, db)
		if err != nil {
			return err
		}
		for _, v := range vs {
			if !each(v) {
				return nil
			}
		}
		return nil
	}
}

// errNoVersion is a version the index doesn't have.
var errNoVersion = errors.New("overfin: no such version in the index")

// indexedVersion is one of the index's versions.
func indexedVersion(ctx context.Context, db *store.Store, item, source string) (jellyfin.VideoFile, error) {
	vs, err := itemVersions(ctx, db, item)
	if err != nil {
		return jellyfin.VideoFile{}, err
	}
	for _, v := range vs {
		if v.ItemID == item && v.SourceID == source {
			return v, nil
		}
	}
	return jellyfin.VideoFile{}, errNoVersion
}

// keepJellyfinFiles keeps what Jellyfin knows of the files (its items,
// versions and streams, by path), now and every every, for its transcoder:
// the only reading of Jellyfin's library left.
func keepJellyfinFiles(ctx context.Context, db *store.Store, jf *jellyfin.Client, admin func() jellyfin.Auth, logger *slog.Logger, every time.Duration) {
	for {
		if err := readJellyfinFiles(ctx, db, jf, admin()); err != nil && ctx.Err() == nil {
			logger.Warn("reading Jellyfin's files failed; tried again later", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

func readJellyfinFiles(ctx context.Context, db *store.Store, jf *jellyfin.Client, admin jellyfin.Auth) error {
	var files []store.JellyfinFile
	err := jf.VideoFiles(ctx, admin, func(f jellyfin.VideoFile) bool {
		path := f.Path
		f.Path = ""
		b, err := json.Marshal(f)
		if err == nil {
			files = append(files, store.JellyfinFile{Path: path, ItemID: f.ItemID, SourceID: f.SourceID, File: b})
		}
		return true
	})
	if err != nil {
		return err
	}
	return db.SetJellyfinFiles(ctx, files)
}

// indexedMain is an item's main version: its first by path.
func indexedMain(ctx context.Context, db *store.Store, item string) (jellyfin.VideoFile, error) {
	vs, err := itemVersions(ctx, db, item)
	if err != nil {
		return jellyfin.VideoFile{}, err
	}
	var best *jellyfin.VideoFile
	for i := range vs {
		if vs[i].ItemID == item && (best == nil || vs[i].Path < best.Path) {
			best = &vs[i]
		}
	}
	if best == nil {
		return jellyfin.VideoFile{}, errNoVersion
	}
	return *best, nil
}
