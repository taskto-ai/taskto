package conversations

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

type claimedPart struct {
	column string
	other  func(member, workspace int64) string
}

var claimedParts = []claimedPart{
	{"id", func(int64, int64) string { return "NEW.id + 1000" }},
	{"workspace_id", func(_, workspace int64) string { return fmt.Sprint(workspace) }},
	{"owner_id", func(member, _ int64) string { return fmt.Sprint(member) }},
	{"agent_id", func(int64, int64) string { return "999" }},
	{"origin", func(int64, int64) string { return "'app-effect:other'" }},
	{"origin_kind", func(int64, int64) string { return "'routine'" }},
	{"origin_space_id", func(int64, int64) string { return "3" }},
	{"origin_app_id", func(int64, int64) string { return "6" }},
	{"origin_routine_id", func(int64, int64) string { return "7" }},
}

var claimedColumns = []string{"id", "workspace_id", "owner_id", "agent_id", "title", "origin", "origin_kind", "origin_space_id", "origin_app_id", "origin_routine_id"}

const claimedKey = "app-effect:70"

func (e *env) armReplacement(event string, part claimedPart, member, workspace int64) {
	e.t.Helper()
	values := make([]string, len(claimedColumns))
	for i, column := range claimedColumns {
		values[i] = "NEW." + column
		if column == part.column {
			values[i] = part.other(member, workspace)
		}
	}
	e.allowReusedConversationIDs()
	trigger := strings.NewReplacer(
		"{event}", event,
		"{key}", claimedKey,
		"{columns}", strings.Join(claimedColumns, ", "),
		"{values}", strings.Join(values, ", "),
	).Replace(`CREATE TRIGGER replace_claimed_row AFTER UPDATE OF {event} ON conversations
		WHEN NEW.origin = '{key}'
		BEGIN
			DELETE FROM conversations WHERE id = NEW.id;
			INSERT INTO conversations ({columns}) VALUES ({values});
		END`)
	if _, err := e.db.Exec(trigger); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) poke() {
	e.t.Helper()
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = cli_permissions WHERE origin = ?`, claimedKey); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) marksSet() int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM conversations WHERE usage_mark IS NOT NULL`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func claimedStart(owner *client, workspace int64) Start {
	return Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "app", Key: claimedKey, AppID: 5}}
}

func (e *env) otherWorkspace() int64 {
	e.t.Helper()
	res, err := e.db.Exec(`INSERT INTO workspaces (name) VALUES ('Elsewhere')`)
	if err != nil {
		e.t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func TestTheUsageCursorIsNotReadForARowThatIsNotTheClaimedOne(t *testing.T) {
	for _, part := range claimedParts {
		t.Run(part.column, func(t *testing.T) {
			e := newEnv(t, false)
			owner, workspace := e.setup()
			member := e.invite(owner, workspace, "member@example.com")
			e.armReplacement("cli_permissions", part, member.id, e.otherWorkspace())
			entries := 0
			e.rt.onEntries = func() { entries++ }
			armed := true
			e.svc.userLanguage = func(context.Context, int64) string {
				if armed {
					armed = false
					e.poke()
				}
				return ""
			}
			_, err := e.svc.Start(context.Background(), claimedStart(owner, workspace))
			if !errors.Is(err, errNotFound) {
				t.Fatalf("Start = %v, want errNotFound", err)
			}
			if entries != 0 {
				t.Fatalf("the runtime's entries were read %d times for a row that is not the claimed one", entries)
			}
			if n := e.marksSet(); n != 0 {
				t.Fatalf("%d usage marks were set", n)
			}
		})
	}
}

func TestTheUsageMarkIsNotWrittenToARowThatIsNotTheClaimedOne(t *testing.T) {
	for _, part := range claimedParts {
		t.Run(part.column, func(t *testing.T) {
			e := newEnv(t, false)
			owner, workspace := e.setup()
			member := e.invite(owner, workspace, "member@example.com")
			e.armReplacement("cli_permissions", part, member.id, e.otherWorkspace())
			armed := true
			e.rt.onEntries = func() {
				if armed {
					armed = false
					e.poke()
				}
			}
			_, err := e.svc.Start(context.Background(), claimedStart(owner, workspace))
			if !errors.Is(err, errNotFound) {
				t.Fatalf("Start = %v, want errNotFound", err)
			}
			if n := e.marksSet(); n != 0 {
				t.Fatalf("the usage mark was written to a row that is not the claimed one (%d set)", n)
			}
			if submitted := len(e.rt.inputs[100]) + len(e.rt.inputs[101]) + len(e.rt.inputs[999]); submitted != 0 {
				t.Fatalf("a turn was submitted: %v", e.rt.inputs)
			}
		})
	}
}

func TestNoTurnIsSubmittedWhenTheRowChangedAfterTheUsageMarkWasSet(t *testing.T) {
	for _, part := range claimedParts {
		t.Run(part.column, func(t *testing.T) {
			e := newEnv(t, false)
			owner, workspace := e.setup()
			member := e.invite(owner, workspace, "member@example.com")
			e.armReplacement("usage_mark", part, member.id, e.otherWorkspace())
			_, err := e.svc.Start(context.Background(), claimedStart(owner, workspace))
			if !errors.Is(err, errNotFound) {
				t.Fatalf("Start = %v, want errNotFound", err)
			}
			if submitted := len(e.rt.inputs); submitted != 0 {
				t.Fatalf("a turn was submitted for a row that is not the claimed one: %v", e.rt.inputs)
			}
		})
	}
}
