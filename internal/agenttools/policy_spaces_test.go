package agenttools

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/apierr"
)

func spaceTools(t *testing.T) []string {
	t.Helper()
	var names []string
	for _, d := range Definitions() {
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(d.InputSchema, &schema); err != nil {
			t.Fatal(err)
		}
		if _, ok := schema.Properties["space_id"]; ok && d.Name != "open_conversation" {
			names = append(names, d.Name)
		}
	}
	return names
}

func spaceArgs(t *testing.T, name string, space int64) map[string]any {
	t.Helper()
	var def Definition
	for _, d := range Definitions() {
		if d.Name == name {
			def = d
		}
	}
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type any `json:"type"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(def.InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"space_id": space}
	for _, field := range schema.Required {
		if field == "space_id" {
			continue
		}
		switch kind := schema.Properties[field].Type; kind {
		case "integer", "number":
			args[field] = 1
		case "boolean":
			args[field] = false
		case "array":
			args[field] = []any{}
		case "object":
			args[field] = map[string]any{}
		default:
			args[field] = "x"
		}
	}
	if _, ok := args["path"]; ok {
		args["path"] = "a.md"
	}
	return args
}

func (w *world) writes() int64 {
	w.t.Helper()
	return w.insert(`SELECT (SELECT count(*) FROM boards) + (SELECT count(*) FROM cards) + (SELECT count(*) FROM apps) + (SELECT count(*) FROM record_collections)`)
}

func (w *world) otherShared() int64 {
	w.t.Helper()
	id := w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Open') RETURNING id`, w.one)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor'), (?, ?, 'viewer')`, id, w.alice, id, w.bob)
	return id
}

func TestEveryToolThatTakesASpaceIsRefusedOnADeniedSpace(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	open := w.otherShared()
	policytest.PutDeniedSpaces(t, w.db, svc, w.one, w.alice, w.shared)
	tools := spaceTools(t)
	if len(tools) < 30 {
		t.Fatalf("only %d tools take a space: %v", len(tools), tools)
	}
	before := w.writes()
	for _, name := range tools {
		code, out := w.call(w.aliceConv, name, spaceArgs(t, name, w.shared))
		if code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentSpaceDenied) {
			t.Errorf("%s on a denied space = %d %v", name, code, out)
		}
		if _, leaked := out["params"]; leaked {
			t.Errorf("%s names something in its refusal: %v", name, out)
		}
	}
	if got := w.writes(); got != before {
		t.Fatalf("refused calls wrote %d rows", got-before)
	}
	for _, name := range tools {
		if code, out := w.call(w.aliceConv, name, spaceArgs(t, name, open)); out["code"] == string(apierr.CodeAgentSpaceDenied) {
			t.Errorf("%s on a space that is not denied = %d %v", name, code, out)
		}
	}
	if got := policytest.Denials(t, w.db, w.alice, agentpolicy.ReasonSpace); got != int64(len(tools)) {
		t.Fatalf("%d refusals counted, want %d", got, len(tools))
	}
	if got := policytest.Denials(t, w.db, w.alice, agentpolicy.ReasonToolClass); got != 0 {
		t.Fatalf("a space refusal counted %d class denials", got)
	}
}

func TestADuplicateIntoADeniedSpaceIsRefused(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	open := w.otherShared()
	policytest.PutDeniedSpaces(t, w.db, svc, w.one, w.alice, w.shared)
	args := map[string]any{"space_id": open, "app_id": 1, "name": "Copy", "destination_space_id": w.shared}
	if code, out := w.call(w.aliceConv, "duplicate_app", args); code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentSpaceDenied) {
		t.Fatalf("a duplicate into a denied space = %d %v", code, out)
	}
}

func TestADeniedSpaceStillAnswersAToolThatWorksOnAnOpenOne(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	open := w.otherShared()
	policytest.PutDeniedSpaces(t, w.db, svc, w.one, w.alice, w.shared)
	w.ok(w.aliceConv, "list_docs", map[string]any{"space_id": open})
	w.ok(w.aliceConv, "create_board", map[string]any{"space_id": open, "name": "Open"})
	w.ok(w.aliceConv, "list_docs", map[string]any{"space_id": w.alicePrivate})
}

func TestTheDeniedSpacesAreReadAtEachCall(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	args := map[string]any{"space_id": w.shared}
	w.ok(w.aliceConv, "list_boards", args)
	policytest.PutDeniedSpaces(t, w.db, svc, w.one, w.alice, w.shared)
	if code, out := w.call(w.aliceConv, "list_boards", args); code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentSpaceDenied) {
		t.Fatalf("after the policy = %d %v", code, out)
	}
	policytest.PutDeniedSpaces(t, w.db, svc, w.one, w.alice)
	w.ok(w.aliceConv, "list_boards", args)
}

func TestAnUnreadableMemberOfADeniedSpaceStillGetsNotFound(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	hidden := w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Hidden') RETURNING id`, w.one)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, hidden, w.alice)
	policytest.PutDeniedSpaces(t, w.db, svc, w.one, w.alice, hidden, w.shared)
	for _, name := range []string{"list_docs", "list_boards", "list_apps", "list_members", "search_docs"} {
		args := spaceArgs(t, name, hidden)
		if name == "search_docs" {
			args["query"] = "x"
		}
		w.status(http.StatusNotFound, w.bobConv, name, args)
	}
	if got := policytest.AllDenials(t, w.db); got != 0 {
		t.Fatalf("a space the caller can't read counted %d denials", got)
	}
	if code, out := w.call(w.bobConv, "list_boards", map[string]any{"space_id": w.shared}); code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentSpaceDenied) {
		t.Fatalf("a member who reads the denied space = %d %v", code, out)
	}
}

func TestThePolicyOfOneWorkspaceNeverDeniesASpaceOfAnother(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	spaceTwo := w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Two') RETURNING id`, w.two)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, spaceTwo, w.alice)
	policytest.PutDeniedSpaces(t, w.db, svc, w.one, w.alice, w.shared)
	w.ok(w.aliceConv2, "list_boards", map[string]any{"space_id": spaceTwo})
	w.status(http.StatusNotFound, w.aliceConv2, "list_boards", map[string]any{"space_id": w.shared})
	policytest.PutDeniedSpaces(t, w.db, svc, w.one, w.alice)
	policytest.PutDeniedSpaces(t, w.db, svc, w.two, w.alice, spaceTwo)
	w.ok(w.aliceConv, "list_boards", map[string]any{"space_id": w.shared})
	if code, out := w.call(w.aliceConv2, "list_boards", map[string]any{"space_id": spaceTwo}); code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentSpaceDenied) {
		t.Fatalf("the space of the workspace whose policy denies it = %d %v", code, out)
	}
}

func TestASpaceThatLaterHasARemovedSpacesIDIsNotDenied(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	doomed := w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Doomed') RETURNING id`, w.one)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, doomed, w.alice)
	policytest.PutDeniedSpaces(t, w.db, svc, w.one, w.alice, doomed)
	if code, _ := w.call(w.aliceConv, "list_boards", map[string]any{"space_id": doomed}); code != http.StatusForbidden {
		t.Fatalf("before the space was removed = %d", code)
	}
	w.exec(`DELETE FROM spaces WHERE id = ?`, doomed)
	w.exec(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, ?, 'shared', 'Reborn')`, doomed, w.one)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, doomed, w.alice)
	w.ok(w.aliceConv, "list_boards", map[string]any{"space_id": doomed})
}

func TestAPrivateSpaceIsNeverDeniedEvenByAStoredRow(t *testing.T) {
	w := newWorld(t)
	w.policy()
	var generation int64
	if err := w.db.QueryRow(`SELECT generation FROM spaces WHERE id = ?`, w.alicePrivate).Scan(&generation); err != nil {
		t.Fatal(err)
	}
	row, err := json.Marshal([]agentpolicy.SpaceRef{{ID: w.alicePrivate, Generation: generation}})
	if err != nil {
		t.Fatal(err)
	}
	w.exec(`INSERT INTO agent_policies (workspace_id, version, denied_spaces, updated_at) VALUES (?, 1, ?, '2026-12-19T10:00:00.000Z')`, w.one, string(row))
	w.ok(w.aliceConv, "list_docs", map[string]any{"space_id": w.alicePrivate})
	w.ok(w.aliceConv, "list_boards", map[string]any{"space_id": w.alicePrivate})
}

func TestASpacePolicyThatCannotBeReadRefusesAndAServiceWithNoneToo(t *testing.T) {
	w := newWorld(t)
	args := map[string]any{"space_id": w.shared}
	w.tools.o.Policy = policytest.Failing{}
	w.status(http.StatusInternalServerError, w.aliceConv, "list_boards", args)
	w.tools.o.Policy = nil
	w.status(http.StatusInternalServerError, w.aliceConv, "list_boards", args)
	err := w.tools.admitSpace(context.Background(), Caller{Workspace: w.one, User: w.alice}, w.shared)
	if err == nil {
		t.Fatal("a service with no policy admitted a space")
	}
}

func TestAChildsScopedToolIsRefusedOnADeniedSpace(t *testing.T) {
	w := newWorld(t)
	token := w.childToken()
	write := map[string]any{"space_id": w.shared, "path": "Drafts/a.md", "content": "Draft"}
	if code, out := w.callWith(token, "write_doc", write); code != http.StatusOK {
		t.Fatalf("before the policy: %d %v", code, out)
	}
	policytest.PutDeniedSpaces(t, w.db, w.policy(), w.one, w.alice, w.shared)
	if code, out := w.callWith(token, "write_doc", write); code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentSpaceDenied) {
		t.Fatalf("a child's write in a denied space: %d %v", code, out)
	}
	if code, out := w.callWith(token, "write_doc", map[string]any{"space_id": w.alicePrivate, "path": "Drafts/a.md", "content": "Draft"}); code != http.StatusNotFound {
		t.Fatalf("outside the child's space: %d %v", code, out)
	}
}

func TestAComputersKeptOffCheckAsksNoPolicy(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	policytest.PutDeniedSpaces(t, w.db, svc, w.one, w.alice, w.shared)
	if err := w.tools.KeptOffComputers(context.Background(), Caller{Workspace: w.one, User: w.alice}, w.shared); err != nil {
		t.Fatal(err)
	}
	if got := policytest.AllDenials(t, w.db); got != 0 {
		t.Fatalf("the pre-check counted %d denials", got)
	}
}

func TestOpeningAChildOnADeniedSpaceIsRefusedAfterAccess(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	hidden := w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Hidden') RETURNING id`, w.one)
	policytest.PutDeniedSpaces(t, w.db, svc, w.one, w.alice, w.shared, hidden)
	c := &call{Caller: Caller{Workspace: w.one, User: w.alice}}
	err := w.tools.admitOpenedSpace(context.Background(), c, json.RawMessage(`{"space_id":`+itoa(w.shared)+`}`))
	refusedCoded(t, err, http.StatusForbidden, apierr.CodeAgentSpaceDenied)
	if err := w.tools.admitOpenedSpace(context.Background(), c, json.RawMessage(`{"space_id":`+itoa(hidden)+`}`)); err != nil {
		t.Fatalf("a space the caller can't read = %v", err)
	}
	if err := w.tools.admitOpenedSpace(context.Background(), c, json.RawMessage(`{}`)); err != nil {
		t.Fatalf("no space = %v", err)
	}
	if got := policytest.Denials(t, w.db, w.alice, agentpolicy.ReasonSpace); got != 1 {
		t.Fatalf("%d refusals counted, want 1", got)
	}
}
