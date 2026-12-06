package marks

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"testing"
	"time"

	"github.com/C0PT3R/reelmark"
)

// A unit's steps are summed for its log line, each by how it was done,
// in the order they first came.
func TestUnitStats(t *testing.T) {
	var s unitStats
	for _, m := range []reelmark.Measure{
		{Step: reelmark.StepProbe, Took: time.Second},
		{Step: reelmark.StepHead, Took: 3 * time.Second},
		{Step: reelmark.StepHead, Cached: true},
		{Step: reelmark.StepStart, GPU: true, Took: 2 * time.Second},
		{Step: reelmark.StepStart, Err: errors.New("no"), Took: time.Second},
	} {
		s.add(m)
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", s.attrs()...)
	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	head, _ := got["head"].(map[string]any)
	start, _ := got["start"].(map[string]any)
	if head["n"] != 2.0 || head["cached"] != 1.0 || head["seconds"] != 3.0 ||
		start["gpu"] != 1.0 || start["failed"] != 1.0 || start["seconds"] != 3.0 || got["probe"] == nil {
		t.Errorf("%s", buf.String())
	}
	if len(s.order) != 3 || s.order[0] != reelmark.StepProbe || s.order[2] != reelmark.StepStart {
		t.Errorf("order %v", s.order)
	}
}

// Signals are counted for the unit's targets only, with credits that
// none found counted apart; a file that couldn't be read counts nothing.
func TestSignals(t *testing.T) {
	results := []reelmark.Result{
		{Path: "a", Segments: []reelmark.Segment{{Kind: reelmark.Intro, Signal: reelmark.FromChromaprint}, {Kind: reelmark.Outro, Signal: reelmark.FromDark}}},
		{Path: "b", Segments: []reelmark.Segment{{Kind: reelmark.Intro, Signal: reelmark.FromChapter}}},
		{Path: "c", Segments: []reelmark.Segment{{Kind: reelmark.Outro, Signal: reelmark.FromChapter}}},
		{Path: "d", Err: errors.New("unreadable")},
	}
	fps := map[string]string{"a": "fa", "b": "fb", "c": "fc", "d": "fd"}
	targets := map[string]bool{"fa": true, "fb": true, "fd": true}
	want := map[string]int{"intro/chromaprint": 1, "outro/dark": 1, "intro/chapter": 1, "outro/none": 1}
	if got := signals(results, targets, fps); !maps.Equal(got, want) {
		t.Errorf("%v", got)
	}
}
