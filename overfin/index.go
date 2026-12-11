package overfin

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	rtmdb "github.com/C0PT3R/reelid/tmdb"
	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/media"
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
// (media.VideoFile): Overfin's
// items and versions, their files from the walk, and the subtitle files
// beside each as reelid reads their names.
func indexedVersions(ctx context.Context, db *store.Store) ([]media.VideoFile, error) {
	files, err := db.IndexFiles(ctx, "", "")
	if err != nil {
		return nil, err
	}
	return versionsOf(files), nil
}

// itemVersions are one item's versions (indexedVersions), read alone.
func itemVersions(ctx context.Context, db *store.Store, item string) ([]media.VideoFile, error) {
	files, err := db.ItemIndexFiles(ctx, item)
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
func versionsOf(files map[string]store.IndexFile) []media.VideoFile {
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
	out := make([]media.VideoFile, 0, len(byVersion))
	for _, v := range byVersion {
		sort.Strings(v.paths)
		main := v.paths[0]
		vf := media.VideoFile{ItemID: v.item, SourceID: v.source, Path: main, Size: v.size, Parts: len(v.paths),
			Container: strings.TrimPrefix(strings.ToLower(filepath.Ext(main)), ".")}
		if len(v.paths) > 1 {
			vf.PartPaths = v.paths
		}
		n := 0
		for _, sub := range files[main].Subtitles {
			codec := subtitleCodecs[strings.ToLower(filepath.Ext(sub.Path))]
			if codec == "" {
				continue
			}
			index := externalIndex + n
			n++
			vf.Subtitles = append(vf.Subtitles, media.Stream{Index: index, Kind: "subtitle", Codec: codec, Language: sub.Language,
				Default: sub.Default, Forced: sub.Forced, HearingImpaired: sub.HearingImpaired, Text: codec != "hdmv_pgs_subtitle"})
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
func indexedFiles(db *store.Store, ready *atomic.Bool) func(ctx context.Context, each func(media.VideoFile) bool) error {
	return func(ctx context.Context, each func(media.VideoFile) bool) error {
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
func indexedVersion(ctx context.Context, db *store.Store, item, source string) (media.VideoFile, error) {
	vs, err := itemVersions(ctx, db, item)
	if err != nil {
		return media.VideoFile{}, err
	}
	for _, v := range vs {
		if v.ItemID == item && v.SourceID == source {
			return v, nil
		}
	}
	return media.VideoFile{}, errNoVersion
}

// indexedMain is an item's main version: its first by path.
func indexedMain(ctx context.Context, db *store.Store, item string) (media.VideoFile, error) {
	vs, err := itemVersions(ctx, db, item)
	if err != nil {
		return media.VideoFile{}, err
	}
	var best *media.VideoFile
	for i := range vs {
		if vs[i].ItemID == item && (best == nil || vs[i].Path < best.Path) {
			best = &vs[i]
		}
	}
	if best == nil {
		return media.VideoFile{}, errNoVersion
	}
	return *best, nil
}

// libraryFolders are the folders of Overfin's libraries: the only files
// the backend reads (rule 78).
func libraryFolders(db *store.Store) func(context.Context) (files.Libraries, error) {
	return func(ctx context.Context) (files.Libraries, error) {
		libs, err := db.MediaLibraries(ctx)
		if err != nil {
			return files.Libraries{}, err
		}
		var folders []string
		for _, l := range libs {
			folders = append(folders, l.Folders...)
		}
		return files.NewLibraries(folders), nil
	}
}
