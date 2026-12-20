package conversations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestEntriesPageListsAreNeverNil(t *testing.T) {
	for _, raw := range []string{`{"entries":[]}`, `{"entries":[],"before":4}`, `{"entries":[{"id":1}]}`} {
		out, err := withTurns([]byte(raw), nil)
		if err != nil {
			t.Fatal(err)
		}
		var page EntriesPage
		if err := json.Unmarshal(out, &page); err != nil {
			t.Fatal(err)
		}
		nonnull.Require(t, page)
	}
}

func TestQuestionListIsNeverNil(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	list := decode[QuestionList](t, owner.expect(http.StatusOK, http.MethodGet, path(ws, fmt.Sprintf("/%d/cli-permissions", conv.ID)), nil))
	nonnull.Require(t, list)
}
