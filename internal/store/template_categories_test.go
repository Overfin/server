package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// A template saved with a category deleted meanwhile keeps only those that
// exist; a template with an account on it, deleted, is "in use".
func TestTemplateCategoriesAndUse(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	kept, gone := &Category{Names: map[string]string{"en": "Kept"}}, &Category{Names: map[string]string{"en": "Gone"}}
	for _, c := range []*Category{kept, gone} {
		if err := s.SaveCategory(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteCategory(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	tpl, err := s.CreateTemplate(ctx, Template{Name: "Kids", MaxStreams: 2, MaxProfiles: 3, Categories: []string{kept.ID, gone.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTemplate(ctx, tpl.ID, Template{Name: "Kids", MaxStreams: 2, MaxProfiles: 3, Categories: []string{gone.ID}}); err != nil {
		t.Fatal(err)
	}
	all, _ := s.Templates(ctx)
	for _, x := range all {
		if x.ID == tpl.ID && (x.Categories == nil || len(x.Categories) != 0) {
			t.Errorf("a deleted category kept, or the limit lifted: %v", x.Categories)
		}
	}
	if err := s.UpdateTemplate(ctx, tpl.ID, Template{Name: "Kids", MaxStreams: 2, MaxProfiles: 3, Categories: []string{kept.ID, gone.ID}}); err != nil {
		t.Fatal(err)
	}
	all, _ = s.Templates(ctx)
	for _, x := range all {
		if x.ID == tpl.ID && !slices.Equal(x.Categories, []string{kept.ID}) {
			t.Errorf("categories: %v", x.Categories)
		}
	}
	acct, _, err := s.CreateAccount(ctx, "subject-1", owner("1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetAccountTemplate(ctx, acct.ID, tpl.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTemplate(ctx, tpl.ID); !errors.Is(err, ErrTemplateInUse) {
		t.Errorf("in use: %v", err)
	}
	if err := s.DeleteTemplate(ctx, "tpl_none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
}
