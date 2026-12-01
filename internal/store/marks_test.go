package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go/wire"
)

// Marks are on by default; a file's marks replace those its versions had
// (Intro Skipper's); a failed read keeps them; a version that arrives
// with a marked file gets its marks.
func TestFileMarks(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	if on, err := s.Marks(ctx); err != nil || !on {
		t.Fatalf("default: %v %v", on, err)
	}
	if err := s.SetMarks(ctx, false); err != nil {
		t.Fatal(err)
	}
	if on, _ := s.Marks(ctx); on {
		t.Error("still on")
	}
	if err := s.PutCatalog(ctx, []CatalogItem{{ID: id(1), Kind: "episode", Name: "E", SortName: "e"},
		{ID: id(2), Kind: "episode", Name: "E", SortName: "e"}}, 1); err != nil {
		t.Fatal(err)
	}
	v1 := Version{ItemID: id(1), SourceID: id(1)}
	// Intro Skipper's, kept from before.
	if err := s.PutVersionMarks(ctx, `[{"kind":"intro","startMs":0,"endMs":1000}]`, []Version{v1}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarksFailed(ctx, "fp", "b", time.Now()); err != nil {
		t.Fatal(err)
	}
	if segs, _ := s.CopySegments(ctx, id(1), id(1)); len(segs) != 1 || segs[0].EndMs != 1000 {
		t.Errorf("a failed read changed the marks: %v", segs)
	}
	marks := []wire.CopySegment{{Kind: "intro", StartMs: 5000, EndMs: 60_000}, {Kind: "outro", StartMs: 1_200_000, EndMs: 1_300_000}}
	if err := s.PutFileMarks(ctx, "fp", "b", marks, []Version{v1, {ItemID: id(9), SourceID: id(9)}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if segs, _ := s.CopySegments(ctx, id(1), id(1)); len(segs) != 2 || segs[0].StartMs != 5000 {
		t.Errorf("marks: %v", segs)
	}
	kept, err := s.FileMarks(ctx)
	if err != nil || kept["fp"].Basis != "b" || kept["fp"].Failed {
		t.Fatalf("kept: %+v %v", kept, err)
	}
	// None found: the version has none left.
	if err := s.PutFileMarks(ctx, "fp", "b2", nil, []Version{v1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if segs, _ := s.CopySegments(ctx, id(1), id(1)); segs != nil {
		t.Errorf("none found, still: %v", segs)
	}
	// Another version of a marked file.
	if err := s.PutVersionMarks(ctx, kept["fp"].Segments, []Version{{ItemID: id(2), SourceID: id(2)}}); err != nil {
		t.Fatal(err)
	}
	if segs, _ := s.CopySegments(ctx, id(2), id(2)); len(segs) != 2 {
		t.Errorf("twin: %v", segs)
	}
	all, err := s.AllCopySegments(ctx)
	if err != nil || len(all) != 1 {
		t.Errorf("all: %v %v", all, err)
	}
}
