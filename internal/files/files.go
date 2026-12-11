// Package files is how the backend reads the libraries' files (rule 78):
// a path the index gives is resolved to its real path, which must be under
// one of the libraries' folders and under none of Overfin's own; the file
// is opened read-only and checked to be a regular file, the one the real
// path names. A path is never logged or kept: only what a file holds (its
// fingerprint, its facts) is.
//
// Its Cache keeps each version's fingerprint while the file's size, time,
// inode and change time don't change, for the seek-bar previews and the
// copies alike.
package files

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// Own are Overfin's own folders and files, never a library's nor under
// one: its data, secret key, cache, local socket, pairing, temporary files
// and configuration, each as its real path. Overfin sets them at start from
// its settings; until then, the backend image's.
var Own = []string{"/data", "/secrets", "/cache", "/local", "/pairing", "/tmp", "/config", "/etc/overfin"}

// Errors of Open and Resolve. None carries the path.
var (
	// ErrOutside is a path whose real path isn't under a library folder,
	// or is under one of Own.
	ErrOutside = errors.New("files: not in a library folder")
	// ErrNotRegular is a path that isn't a regular file: a directory, a
	// FIFO, a device, a socket.
	ErrNotRegular = errors.New("files: not a regular file")
	// ErrUnreadable is a file that can't be resolved, opened or read now.
	ErrUnreadable = errors.New("files: can't be read")
)

// Libraries are the libraries' folders, each as its real path; folders
// that don't resolve, or are under one of Own, are left out.
type Libraries struct {
	roots []string
}

// NewLibraries resolves the libraries' folders as their settings list
// them.
func NewLibraries(folders []string) Libraries {
	var l Libraries
	for _, f := range folders {
		if !filepath.IsAbs(f) {
			continue
		}
		real, err := filepath.EvalSymlinks(f)
		if err != nil || ownFolder(real) {
			continue
		}
		l.roots = append(l.roots, filepath.Clean(real))
	}
	return l
}

// Empty says no folder is left: every file is refused.
func (l Libraries) Empty() bool { return len(l.roots) == 0 }

// under says whether path is dir or below it.
func under(path, dir string) bool {
	if dir == string(filepath.Separator) {
		return true
	}
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// within says whether path is dir or under it: by name, or by device and
// inode, as a filesystem that folds case or normalises Unicode (ext4
// casefold, ZFS, NTFS or exFAT) may name dir otherwise ("/srv/OVERFIN"
// for "/srv/overfin").
func within(path, dir string) bool {
	if under(path, dir) {
		return true
	}
	d, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for p := path; ; p = filepath.Dir(p) {
		if fi, err := os.Stat(p); err == nil && os.SameFile(fi, d) {
			return true
		}
		if p == filepath.Dir(p) {
			return false
		}
	}
}

// Owned says whether path, links resolved, is one of Own or under one:
// the walk leaves such folders out. A path that doesn't resolve isn't.
func Owned(path string) bool {
	real, err := filepath.EvalSymlinks(path)
	return err == nil && ownFolder(filepath.Clean(real))
}

// Holds says whether path, links resolved, is one of Own, under one, or a
// folder holding one: a folder served whole (site.serve) would serve them.
// A path that doesn't resolve does.
func Holds(path string) bool {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return true
	}
	real = filepath.Clean(real)
	for _, o := range Own {
		if within(real, o) || within(o, real) {
			return true
		}
	}
	return false
}

// ownFolder says whether path is one of Own or under one, as within does,
// each folder read once.
func ownFolder(path string) bool {
	var owns []os.FileInfo
	for _, o := range Own {
		if under(path, o) {
			return true
		}
		if fi, err := os.Stat(o); err == nil {
			owns = append(owns, fi)
		}
	}
	if len(owns) == 0 {
		return false
	}
	for p := path; ; p = filepath.Dir(p) {
		if fi, err := os.Stat(p); err == nil && slices.ContainsFunc(owns, func(o os.FileInfo) bool { return os.SameFile(fi, o) }) {
			return true
		}
		if p == filepath.Dir(p) {
			return false
		}
	}
}

// Resolve is path's real path and its library folder: links resolved, the
// result under a library folder and none of Own.
func (l Libraries) Resolve(path string) (real, root string, err error) {
	if !filepath.IsAbs(path) {
		return "", "", ErrOutside
	}
	real, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", ErrUnreadable
	}
	real = filepath.Clean(real)
	if ownFolder(real) {
		return "", "", ErrOutside
	}
	// The deepest folder holding it, so a library inside another's folder
	// is the file's library whatever order they are listed in.
	for _, r := range l.roots {
		if under(real, r) && real != r && len(r) > len(root) {
			root = r
		}
	}
	if root == "" {
		return "", "", ErrOutside
	}
	return real, root, nil
}

// File is a library's file, open read-only.
type File struct {
	*os.File
	// Real is its real path; Root, its library folder (real path); Rel,
	// its path relative to Root. Root and Rel are the copy ID's input.
	// None is ever logged or kept.
	Real, Root, Rel string
	Info            fs.FileInfo
}

// Open resolves path (Resolve) and opens the real file read-only, without
// following a last link nor blocking on a FIFO: it must be a regular file,
// the same one the real path names. It's opened from its library folder
// (os.Root), never by its whole path again: a folder on the way swapped for
// a link out of the library after Resolve read it is refused, not followed.
func (l Libraries) Open(path string) (*File, error) {
	real, root, err := l.Resolve(path)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return nil, ErrOutside
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, ErrUnreadable
	}
	defer r.Close()
	st, err := r.Lstat(rel)
	if err != nil {
		return nil, ErrUnreadable
	}
	if !st.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	f, err := r.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, ErrUnreadable
	}
	fst, err := f.Stat()
	if err != nil || !fst.Mode().IsRegular() || !os.SameFile(st, fst) {
		f.Close()
		return nil, ErrNotRegular
	}
	return &File{File: f, Real: real, Root: root, Rel: filepath.ToSlash(rel), Info: fst}, nil
}

// chunk is how much of a file its fingerprint reads, at its start, middle
// and end.
const chunk = 256 << 10

// Fingerprint names a file by what's in it: its size and a hash of three
// pieces of it. The same file anywhere has the same; another encode, cut
// or upgrade, another.
func Fingerprint(f *File) (string, error) {
	size := f.Info.Size()
	h := sha256.New()
	binary.Write(h, binary.BigEndian, size)
	buf := make([]byte, chunk)
	for _, at := range []int64{0, size/2 - chunk/2, size - chunk} {
		if at < 0 {
			at = 0
		}
		n, err := f.ReadAt(buf, at)
		if err != nil && !errors.Is(err, io.EOF) {
			return "", ErrUnreadable
		}
		h.Write(buf[:n])
	}
	return strconv.FormatInt(size, 36) + "-" + hex.EncodeToString(h.Sum(nil))[:32], nil
}

// FingerprintForm is what a fingerprint looks like.
var FingerprintForm = regexp.MustCompile(`^[0-9a-z]{1,14}-[0-9a-f]{32}$`)
