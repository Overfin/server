// Package streak keeps a background pass from blaming its files for the
// machine's faults. A file whose previews or marks fail waits a week
// before it's tried again; but a short fault of the machine (a full disk
// for a few minutes, a network share dropping, ffmpeg missing) fails every
// file the pass reaches meanwhile, and looks like a bad file. So a file's
// first failure is only suspected, recorded at its second, in a later
// pass, where suspects are tried last; and a pass stops at Limit first
// failures in a row.
package streak

import "sync"

// Limit is how many first failures in a row stop a pass.
const Limit = 3

// Suspects are the files that failed once, by key, kept from one pass to
// the next (in memory: a restart tries them as any other).
type Suspects struct {
	mu sync.Mutex
	m  map[string]bool
}

// Has says whether a file failed once already.
func (s *Suspects) Has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[key]
}

func (s *Suspects) set(key string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !on {
		delete(s.m, key)
		return
	}
	if s.m == nil {
		s.m = map[string]bool{}
	}
	s.m[key] = true
}

// Pass is one pass's run of failures.
type Pass struct {
	Suspects *Suspects
	run      int
}

// Failed notes a file's failure. record: it's the file's second (it was
// a suspect), to be recorded now; it doesn't count in the run. Else the
// file is suspected, and stop says the pass stops: Limit in a row.
func (p *Pass) Failed(key string) (record, stop bool) {
	if p.Suspects.Has(key) {
		p.Suspects.set(key, false)
		return true, false
	}
	p.Suspects.set(key, true)
	p.run++
	return false, p.run >= Limit
}

// Went notes a file that went through: no longer a suspect, the run ended.
func (p *Pass) Went(key string) {
	p.Suspects.set(key, false)
	p.run = 0
}
