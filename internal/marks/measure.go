package marks

import (
	"log/slog"
	"time"

	"github.com/C0PT3R/reelmark"
)

// unitStats sums what reelmark measured in one unit's run, step by step,
// for the log: how each step was done (from the cache, on the GPU, on the
// processor) and how long it took.
type unitStats struct {
	steps map[reelmark.Step]*stepStats
	order []reelmark.Step
}

type stepStats struct {
	n, cached, gpu, failed int
	took                   time.Duration
}

func (s *unitStats) add(m reelmark.Measure) {
	if s.steps == nil {
		s.steps = map[reelmark.Step]*stepStats{}
	}
	st := s.steps[m.Step]
	if st == nil {
		st = &stepStats{}
		s.steps[m.Step] = st
		s.order = append(s.order, m.Step)
	}
	st.n++
	st.took += m.Took
	switch {
	case m.Err != nil:
		st.failed++
	case m.Cached:
		st.cached++
	case m.GPU:
		st.gpu++
	}
}

// attrs are the steps as log attributes: one group each, in the order
// they first came.
func (s *unitStats) attrs() []any {
	var out []any
	for _, name := range s.order {
		st := s.steps[name]
		out = append(out, slog.Group(string(name), "n", st.n, "cached", st.cached, "gpu", st.gpu, "failed", st.failed,
			"seconds", seconds(st.took)))
	}
	return out
}

// signals counts a unit's targets' segments by kind and signal
// ("outro/chromaprint"), and the targets read without credits
// ("outro/none"): which signal settles what.
func signals(results []reelmark.Result, targets map[string]bool, fps map[string]string) map[string]int {
	out := map[string]int{}
	for _, r := range results {
		if r.Err != nil || !targets[fps[r.Path]] {
			continue
		}
		credits := false
		for _, s := range r.Segments {
			out[string(s.Kind)+"/"+string(s.Signal)]++
			credits = credits || s.Kind == reelmark.Outro
		}
		if !credits {
			out["outro/none"]++
		}
	}
	return out
}

func seconds(d time.Duration) float64 {
	return float64(d.Round(10*time.Millisecond)) / float64(time.Second)
}
