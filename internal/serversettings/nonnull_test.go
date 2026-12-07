package serversettings

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestServerSettingsListsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	list, err := w.service(host(t, nil, nil)).Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, list)
	empty, err := New(w.db, w.key, host(t, nil, nil), Options{Descriptors: []Descriptor{}})
	if err != nil {
		t.Fatal(err)
	}
	none, err := empty.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, none)
	preview, err := w.production(host(t, nil, nil)).Impact(context.Background(), w.op, []Change{Set("workspace_creation", "off")})
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, preview)
	emptyBatch, err := w.production(host(t, nil, nil)).Impact(context.Background(), w.op, nil)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, emptyBatch)
}
