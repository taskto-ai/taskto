package search

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestAQueryThatHoldsACredentialIsRefusedAndNeverEmbedded(t *testing.T) {
	w := newWorld(t)
	w.setModel()
	w.consent(w.owner, w.team)
	w.put(w.owner, w.team, "fleet.md", "# Fleet\n\nOur automobile maintenance schedule.\n")
	w.find(w.team, "car")
	w.e.embedAll()

	key := strings.Join([]string{"sk", "-proj-", "Ab3dE5gH7jK9mN1pQ3sT5vW7yZ9bC1dE3fG5hJ7k"}, "")
	before := w.e.embed.calls.Load()
	expectCode(t, w.search(w.bob, nil, key), http.StatusBadRequest, "credential_in_query", nil)
	expectCode(t, w.search(w.bob, &w.team, "see "+key), http.StatusBadRequest, "credential_in_query", nil)
	conversations := fmt.Sprintf("/api/workspaces/%d/search/conversations?q=%s", w.ws, url.QueryEscape(key))
	expectCode(t, w.bob.do(http.MethodGet, conversations, nil), http.StatusBadRequest, "credential_in_query", nil)
	if w.e.embed.calls.Load() != before {
		t.Fatal("a query holding a credential reached the embeddings endpoint")
	}
	if res := w.find(w.team, "car"); res.Mode != ModeHybrid || len(res.Results) == 0 {
		t.Fatalf("an ordinary query: %+v", res)
	}
}
