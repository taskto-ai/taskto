package mcpserver

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/auth"
)

func TestConversationGrantIsCheckedAgainAtDispatch(t *testing.T) {
	f := newFixture(t)
	if _, err := f.db.Exec(`UPDATE access_tokens SET read_conversations=1, scope_revision='before' WHERE user_id=?`, f.userA); err != nil {
		t.Fatal(err)
	}
	accounts := auth.New(f.db, auth.Options{})
	var caller agenttools.Caller
	h := authenticated(accounts, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var err error
		caller, err = contextCaller(r.Context(), "", nil)
		if err != nil {
			t.Fatal(err)
		}
	}))
	req := httptest.NewRequest(http.MethodPost, Path, nil)
	req.Header.Set("Authorization", "Bearer "+tokenA)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if caller.ConversationRead == nil {
		t.Fatal("missing grant")
	}
	if _, err := f.db.Exec(`UPDATE access_tokens SET read_conversations=0, scope_revision='after' WHERE user_id=?`, f.userA); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"list_conversations", "read_conversation", "search_conversations"} {
		_, err := f.tools.Call(t.Context(), caller, name, nil)
		var refused *agenttools.Refusal
		if !errors.As(err, &refused) || refused.Status != http.StatusForbidden {
			t.Fatalf("stale %s = %v, want refusal before dispatch", name, err)
		}
	}
}
