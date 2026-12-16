package skills

import (
	"context"
	"testing"
)

func TestRecommendedPacksHaveTheSameValidNames(t *testing.T) {
	if len(packs["en"]) == 0 || len(packs["pt-BR"]) == 0 {
		t.Fatal("missing translations")
	}
	for locale, pack := range packs {
		seen := map[string]bool{}
		for _, item := range pack {
			in, ok := recommendation(locale, item.Name)
			if !ok || seen[item.Name] || ValidateInput(in) != nil {
				t.Fatalf("invalid %s recommendation %s", locale, item.Name)
			}
			if _, ok := recommendation("en", item.Name); !ok {
				t.Fatalf("missing English for %s", item.Name)
			}
			seen[item.Name] = true
		}
		if len(seen) != len(packs["en"]) {
			t.Fatalf("incomplete pack for %s", locale)
		}
	}
}

func TestRecommendedSkillTracksReleasesUntilCustomized(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	owner := w.owner(ScopeUser, w.bob, 0)
	in, _ := recommendation("en", "taskto-weekly-update")
	check := func(user int64, want int) []Skill {
		t.Helper()
		list, err := w.store.ForUser(ctx, w.ws, user)
		if err != nil || len(list) != want {
			t.Fatalf("skills for %d = %v, %v", user, list, err)
		}
		return list
	}
	check(w.bob, 0)
	made, err := w.store.Create(ctx, owner, w.bob, in)
	if err != nil {
		t.Fatal(err)
	}
	check(w.carol, 0)
	w.exec("UPDATE skills SET title='Old title', description='Old description', body='Old instructions' WHERE id=?", made.ID)
	got := check(w.bob, 1)[0]
	if got.Body != in.Body || got.Title != in.Title || got.Description != in.Description {
		t.Fatalf("agent read old release: %v", got)
	}
	list, err := w.store.List(ctx, owner, w.bob)
	if err != nil || len(list) != 1 || list[0] != got {
		t.Fatalf("settings and export differ from agent: %v %v", list, err)
	}
	enabled := false
	disabled, err := w.store.Update(ctx, owner, w.bob, made.ID, Patch{Enabled: &enabled})
	if err != nil || disabled.Origin != in.Origin || disabled.Enabled {
		t.Fatalf("disable detached the recommendation: %v %v", disabled, err)
	}
	check(w.bob, 0)
	title := "My weekly report"
	enabled = true
	edited, err := w.store.Update(ctx, owner, w.bob, made.ID, Patch{Title: &title, Enabled: &enabled})
	if err != nil || edited.Title != title || edited.Body != in.Body || edited.Description != in.Description || edited.Origin != "" {
		t.Fatalf("edit lost current instructions: %v %v", edited, err)
	}
	if current := check(w.bob, 1)[0]; current != edited {
		t.Fatalf("local edit replaced: %v", current)
	}
}

func TestRetiredRecommendationStaysOutOfAgentTools(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	in, _ := recommendation("en", "taskto-weekly-update")
	in.Origin = "recommended:en:retired"
	o := w.owner(ScopeUser, w.bob, 0)
	if _, err := w.store.Create(ctx, o, w.bob, in); err != nil {
		t.Fatal(err)
	}
	list, err := w.store.ForUser(ctx, w.ws, w.bob)
	if err != nil || len(list) != 0 {
		t.Fatalf("retired recommendation still active: %v %v", list, err)
	}
}
