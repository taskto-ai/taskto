package conversations

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestTheMarkIsCommittedFullySynchronousBeforeItIsReported(t *testing.T) {
	hooks := &db.Hooks{}
	var mu sync.Mutex
	var seen []string
	hooks.Observe(func(query string) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, strings.Join(strings.Fields(query), " "))
	})
	sqlDB, err := db.OpenHooked(t.Context(), filepath.Join(t.TempDir(), db.FileName), hooks)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'owner@example.test', 'Owner', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (10, 1, 1, 90)`,
	} {
		if _, err := sqlDB.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	seen = nil
	mu.Unlock()

	marked, err := MarkOwnerOnly(t.Context(), sqlDB, Principal{Conversation: 10, Workspace: 1, User: 1})
	if err != nil || !marked {
		t.Fatalf("marking = %v, %v", marked, err)
	}
	mu.Lock()
	defer mu.Unlock()
	full := slices.Index(seen, "PRAGMA synchronous = FULL")
	update := slices.IndexFunc(seen, func(q string) bool { return strings.HasPrefix(q, "UPDATE conversations SET owner_only_content = 1") })
	normal := slices.Index(seen, "PRAGMA synchronous = NORMAL")
	if full < 0 || update < full || normal < update {
		t.Fatalf("statements = %q, want FULL, then the mark, then NORMAL", seen)
	}
}

func TestConnectorAnswersArePrivateButStatusMessagesStayShareable(t *testing.T) {
	for _, name := range []string{"team_1_SYNC", "team_answer_1_SYNC"} {
		want := name == "team_answer_1_SYNC"
		if privateToolResult("toolResult", name, false) != want || IsOwnerOnlyTool(name) != want || slotHidesOutput(map[string]any{"name": name}) != want {
			t.Fatal(name)
		}
		_, err := copyMessage([]byte(`{"kind":"pi.tool-result","model":[{"role":"toolResult","toolName":"` + name + `","content":[]}]}`))
		if errors.Is(err, errCopyPrivate) != want {
			t.Fatalf("copy %s: %v", name, err)
		}
	}
}
