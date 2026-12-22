package starterpacks

import (
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestAPackIsPreviewedAndAppliedAgainOnAPoolOfOneConnection(t *testing.T) {
	w := newWorld(t)
	w.store().SetSpaceCheck(access.SpaceRowCheck(w.db))
	w.crashAfterTheClaim()
	dbtest.OnOneConnection(t, w.db, func() {
		for _, want := range []State{StateAdopted, StateApplied} {
			r, err := w.run(w.ann, w.ws, withGlossary...)
			if err != nil {
				t.Error(err)
				return
			}
			if got := r.state(t, "team:glossary").State; got != want {
				t.Errorf("the glossary is %q, want %q", got, want)
			}
		}
	})
}
