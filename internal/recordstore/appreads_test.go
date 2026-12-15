package recordstore

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/recordaccess"
)

func TestTheAppsCountsAreOfTheirOwnLiveRecordsInTheSpace(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.appCollection(w.openApp, emptyApp)
	w.appCollection(w.rolesApp, emptyApp)
	w.appCollection(w.otherApp, emptyApp)
	if err := w.appWrite(w.openApp, nil, func(a AppRecords) error {
		if _, err := a.Create(ctx, `{"n":1}`, AppWrite{By: w.alice}); err != nil {
			return err
		}
		if _, err := a.Create(ctx, `{"n":2}`, AppWrite{By: w.bob}); err != nil {
			return err
		}
		gone, err := a.Create(ctx, `{"n":3}`, AppWrite{By: w.alice})
		if err != nil {
			return err
		}
		return a.Delete(ctx, gone, 2, AppWrite{By: w.alice})
	}); err != nil {
		t.Fatal(err)
	}
	w.createApp(w.otherApp, `{"n":4}`)
	plain := w.at(w.shared, 0)
	w.collection(w.alice, plain, "notes", decl(access.ScopeAll, map[string]Field{"n": {Type: Integer}}))
	w.add(w.alice, plain, "notes", map[string]any{"n": 5})
	beside := w.at(w.shared, w.openApp)
	w.collection(w.admin, beside, "notes", decl(access.ScopeAll, map[string]Field{"n": {Type: Integer}}))
	w.add(w.alice, beside, "notes", map[string]any{"n": 6})
	for name, c := range map[string]struct {
		d    recordaccess.Decision
		want int
	}{
		"all":  {recordaccess.Decision{UserID: w.alice, Scope: access.ScopeAll}, 2},
		"own":  {recordaccess.Decision{UserID: w.alice, Scope: access.ScopeOwn}, 1},
		"none": {recordaccess.Decision{UserID: w.alice, Scope: access.ScopeNone}, 0},
	} {
		if n, err := CountApp(ctx, w.db, w.openApp, c.d); err != nil || n != c.want {
			t.Errorf("%s: %d, %v; want %d", name, n, err, c.want)
		}
	}
	counts, err := AppCounts(ctx, w.db, w.shared, w.alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 1 || counts[w.openApp] != (AppCount{All: 2, Own: 1}) {
		t.Fatalf("the space's counts: %+v", counts)
	}
}
