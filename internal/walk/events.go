package walk

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// events are Linux's file events (inotify) for the libraries' folders:
// one watch per folder (they aren't recursive), the folders whose content
// changed since last asked, and whether the kernel dropped events (too
// many at once): then everything is walked again.
type events struct {
	fd int

	mu       sync.Mutex
	byWatch  map[int]string // watch descriptor → folder
	byFolder map[string]int
	changed  map[string]bool
	overflow bool
}

const watchMask = unix.IN_CREATE | unix.IN_DELETE | unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_CLOSE_WRITE |
	unix.IN_ATTRIB | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_ONLYDIR

func newEvents() (*events, error) {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil, err
	}
	return &events{fd: fd, byWatch: map[int]string{}, byFolder: map[string]int{}, changed: map[string]bool{}}, nil
}

// watch adds a watch for each folder not watched yet.
func (e *events) watch(dirs []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, d := range dirs {
		if _, ok := e.byFolder[d]; ok {
			continue
		}
		wd, err := unix.InotifyAddWatch(e.fd, d, watchMask)
		if err != nil {
			continue // gone meanwhile, or the watches' limit: the walks still see it
		}
		// The same folder under another name (renamed): one watch per
		// folder, so the old name is no longer watched.
		if old, ok := e.byWatch[wd]; ok && old != d {
			delete(e.byFolder, old)
		}
		e.byWatch[wd] = d
		e.byFolder[d] = wd
	}
}

// forget removes the watches of dir and of the folders in it; e.mu is
// held.
func (e *events) forget(dir string) {
	for d, wd := range e.byFolder {
		if d == dir || strings.HasPrefix(d, dir+string(filepath.Separator)) {
			_, _ = unix.InotifyRmWatch(e.fd, uint32(wd))
			delete(e.byFolder, d)
			delete(e.byWatch, wd)
		}
	}
}

// dirty are the folders whose content changed since last asked.
func (e *events) dirty() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.changed))
	for d := range e.changed {
		out = append(out, d)
	}
	e.changed = map[string]bool{}
	return out
}

// overflowed says, once, that the kernel dropped events.
func (e *events) overflowed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	o := e.overflow
	e.overflow = false
	return o
}

// read reads the events until ctx ends (or the descriptor is closed),
// asking every second whether ctx ended,
// noting the folders they're in, and calls wake after each batch.
func (e *events) read(ctx context.Context, wake func()) {
	buf := make([]byte, 64<<10)
	for ctx.Err() == nil {
		e.mu.Lock()
		fd := e.fd
		e.mu.Unlock()
		if fd < 0 {
			return
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		if ready, err := unix.Poll(fds, 1000); err != nil && err != unix.EINTR {
			return
		} else if ready <= 0 {
			continue
		}
		n, err := unix.Read(fd, buf)
		if err == unix.EAGAIN || err == unix.EINTR {
			continue
		}
		if err != nil || n <= 0 {
			return
		}
		e.mu.Lock()
		for off := 0; off+unix.SizeofInotifyEvent <= n; {
			ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[off]))
			name := ""
			if ev.Len > 0 {
				raw := buf[off+unix.SizeofInotifyEvent : off+unix.SizeofInotifyEvent+int(ev.Len)]
				for i, c := range raw {
					if c == 0 {
						raw = raw[:i]
						break
					}
				}
				name = string(raw)
			}
			off += unix.SizeofInotifyEvent + int(ev.Len)
			if ev.Mask&unix.IN_Q_OVERFLOW != 0 {
				e.overflow = true
				continue
			}
			dir, ok := e.byWatch[int(ev.Wd)]
			if !ok {
				continue
			}
			if ev.Mask&unix.IN_IGNORED != 0 {
				delete(e.byWatch, int(ev.Wd))
				delete(e.byFolder, dir)
				continue
			}
			if ev.Mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF) != 0 {
				// The folder itself went: its parent says what's left.
				e.changed[filepath.Dir(dir)] = true
				if _, err := os.Lstat(dir); ev.Mask&unix.IN_MOVE_SELF != 0 && err != nil {
					// Moved, its watches and those of the folders in it
					// would go on under their old names: a new folder
					// there would never be watched. They go; where it
					// went, if in a library, is watched as a new folder.
					// (Its watch already named for where it went, by
					// watch: it stays.)
					e.forget(dir)
				}
				continue
			}
			e.changed[dir] = true
			_ = name
		}
		e.mu.Unlock()
		wake()
	}
}

func (e *events) close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fd >= 0 {
		unix.Close(e.fd)
		e.fd = -1
	}
}
