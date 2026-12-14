package store

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
)

// A template is written whole, its categories with it, and one name goes
// to one template however many ask for it at once.
func TestTemplateWrittenWhole(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	cat := &Category{Names: map[string]string{"en": "A"}}
	if err := s.SaveCategory(ctx, cat); err != nil {
		t.Fatal(err)
	}
	kids, err := s.CreateTemplate(ctx, Template{Name: "Kids", MaxStreams: 2, MaxProfiles: 3, Categories: []string{cat.ID}})
	if err != nil {
		t.Fatal(err)
	}
	all, _ := s.Templates(ctx)
	for _, tm := range all {
		if tm.ID == kids.ID && !slices.Equal(tm.Categories, []string{cat.ID}) {
			t.Errorf("created: %+v", tm)
		}
	}
	if err := s.UpdateTemplate(ctx, kids.ID, Template{Name: "Kids", MaxStreams: 2, MaxProfiles: 3}); err != nil {
		t.Fatal(err)
	}
	all, _ = s.Templates(ctx)
	for _, tm := range all {
		if tm.ID == kids.ID && tm.Categories != nil {
			t.Errorf("limit taken off: %+v", tm)
		}
	}
	if err := s.UpdateTemplate(ctx, "tmpl_nope", Template{Name: "Other", MaxStreams: 1, MaxProfiles: 1}); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown template: %v", err)
	}
	if err := s.UpdateTemplate(ctx, kids.ID, Template{Name: "Default", MaxStreams: 1, MaxProfiles: 1}); !errors.Is(err, ErrTemplateNameTaken) {
		t.Errorf("another's name: %v", err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 20)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = s.CreateTemplate(ctx, Template{Name: "Same", MaxStreams: 1, MaxProfiles: 1})
		}()
	}
	wg.Wait()
	made := 0
	for _, err := range errs {
		switch {
		case err == nil:
			made++
		case !errors.Is(err, ErrTemplateNameTaken):
			t.Errorf("at once: %v", err)
		}
	}
	if made != 1 {
		t.Errorf("one name, %d templates", made)
	}
}
