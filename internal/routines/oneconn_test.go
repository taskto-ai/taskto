package routines

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/db/dbtest"
)

func TestARoutinesModelIsCheckedOnAPoolOfOneConnection(t *testing.T) {
	w := newRunWorld(t)
	w.limitGroup(w.ann, "acme/inst")
	in := input("Limited")
	in.Model = Model{Provider: "acme", ModelID: "inst"}
	r, err := w.svc.Create(context.Background(), w.ws, w.ann, in)
	if err != nil {
		t.Fatal(err)
	}
	dbtest.OnOneConnection(t, w.db, func() {
		denied := Model{Provider: "acme", ModelID: "other"}
		_, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Model: &denied})
		wantDenial(t, err)
		allowed := Model{Provider: "acme", ModelID: "inst"}
		if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Model: &allowed}); err != nil {
			t.Error(err)
		}
	})
}
