package conversations

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
)

func TestPermissionActionsUseTheRequestAndCurrentNames(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	e.addTeamSpace(ws, owner.id)
	e.exec("INSERT INTO boards (id,space_id,kind,name) VALUES (41,3,'team','Willow kickoff')")
	e.exec("INSERT INTO cards (id,board_id,title,col,rank) VALUES (52,41,'Send the agenda','todo','a')")
	e.exec("INSERT INTO cards (id,board_id,title,col,rank,archived_from) VALUES (53,41,'Draft','archived','b','review')")
	e.exec("INSERT INTO apps (id,space_id,name,definition) VALUES (61,3,'Expenses','{}')")
	q := &fakeQuestions{user: owner.id, conv: conv.ID}
	e.svc.SetCLIQuestions(q)
	url := path(ws, fmt.Sprintf("/%d/cli-permissions", conv.ID))
	check := func(tool, input string, want PermissionAction) {
		t.Helper()
		q.q = cliworker.PermissionRequest{ID: "id", CLI: cliworker.Claude, Kind: cliworker.ActionOther, Tool: "mcp__taskto__" + tool, Input: input}
		got := decode[QuestionList](t, owner.expect(http.StatusOK, http.MethodGet, url, nil)).Requests[0]
		if got.Tool != q.q.Tool || got.Input != input || got.Action == nil || *got.Action != want {
			t.Errorf("%s: action %+v, want %+v, input %q", tool, got.Action, want, got.Input)
		}
	}
	check("create_card", `{"space_id":3,"board_id":41,"title":"Send the agenda","column":"todo","description":"Read only","board_name":"Fake"}`,
		PermissionAction{Kind: "create_card", Name: "Send the agenda", Column: "todo", Board: "Willow kickoff"})
	check("create_card", `{"space_id":3,"board_id":41,"title":"Other"}`,
		PermissionAction{Kind: "create_card", Name: "Other", Column: "backlog", Board: "Willow kickoff"})
	check("move_card", `{"space_id":3,"board_id":41,"card_id":52,"title":"Fake","column":"done"}`,
		PermissionAction{Kind: "move_card", Name: "Send the agenda", Column: "done", Board: "Willow kickoff"})
	check("restore_card", `{"space_id":3,"board_id":41,"card_id":53}`,
		PermissionAction{Kind: "restore_card", Name: "Draft", Column: "review", Board: "Willow kickoff"})
	check("update_board", `{"space_id":3,"board_id":41,"name":"Next","archived":true}`,
		PermissionAction{Kind: "archive_board", Name: "Willow kickoff", To: "Next", Space: "Team"})
	check("run_app_action", `{"space_id":3,"app_id":61,"action":"refund","name":"Fake","context":{"action":"read"}}`,
		PermissionAction{Kind: "run_app_action", Name: "Expenses", Operation: "refund", Space: "Team"})
	check("move_doc", `{"space_id":3,"from":"a/b.md","to":"c/d.md","message":"Read only"}`,
		PermissionAction{Kind: "move_doc", Name: "a/b.md", To: "c/d.md", Space: "Team"})
	e.exec("UPDATE boards SET name='New name' WHERE id=41")
	check("update_card", `{"space_id":3,"board_id":41,"card_id":52,"title":"Tomorrow"}`,
		PermissionAction{Kind: "update_card", Name: "Send the agenda", To: "Tomorrow", Board: "New name"})
	e.exec("DELETE FROM space_members WHERE space_id=3")
	check("comment_card", `{"space_id":3,"board_id":41,"card_id":52,"title":"Fake"}`, PermissionAction{Kind: "comment_card"})
}

func TestPermissionTemplateNamesUseTheRequestedLocaleUnlessNamed(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.svc.SetTemplateName(func(_ context.Context, tx *sql.Tx, id, locale string, gallery bool) string {
		if tx == nil || id != "reminders" {
			t.Fatalf("unexpected lookup for %q", id)
		}
		if gallery && locale == "" {
			return "Gallery reminders"
		}
		if !gallery && locale == "pt-BR" {
			return "Lembretes"
		}
		if !gallery && locale == "" {
			return "Reminders"
		}
		return ""
	})
	for _, tc := range []struct{ tool, args, want string }{
		{"install_app_template", `"template_id":"reminders"`, "Reminders"},
		{"install_app_template", `"template_id":"reminders","locale":"pt-BR"`, "Lembretes"},
		{"install_app_template", `"template_id":"reminders","locale":"pt-BR","name":"   "`, "Lembretes"},
		{"install_app_template", `"template_id":"reminders","locale":"pt-BR","name":"Agenda"`, "Agenda"},
		{"install_app_template", `"template_id":"reminders","locale":"xx"`, ""},
		{"install_gallery_app", `"gallery_id":"reminders"`, "Gallery reminders"},
		{"install_gallery_app", `"gallery_id":"reminders","name":"My list"`, "My list"},
		{"install_gallery_app", `"gallery_id":"reminders","locale":"pt-BR"`, ""},
	} {
		q := cliworker.PermissionRequest{Tool: "mcp__taskto__" + tc.tool, Input: `{"space_id":1,` + tc.args + `}`}
		got := e.svc.permissionAction(t.Context(), ws, owner.id, q)
		if got == nil || got.Kind != tc.tool || got.Name != tc.want || !got.Personal {
			t.Errorf("%s %s: got %+v, want name %q", tc.tool, tc.args, got, tc.want)
		}
	}
}

func TestPermissionNamesStayInTheOwnersWorkspaceAndVisibleTargets(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "other@example.com")
	e.addTeamSpace(ws, member.id, owner.id)
	e.exec("INSERT INTO boards (id,space_id,kind,name) VALUES (41,3,'team','Hidden'), (42,3,'team','Other')")
	e.exec("INSERT INTO cards (id,board_id,title,col,rank) VALUES (52,41,'Private','todo','a')")
	e.exec("INSERT INTO apps (id,space_id,name,definition) VALUES (61,3,'Restricted','{}')")
	e.exec("INSERT INTO app_roles (app_id,user_id,role) VALUES (61,?,'builder')", owner.id)
	check := func(workspace int64, tool, input string) {
		t.Helper()
		q := cliworker.PermissionRequest{Tool: "mcp__taskto__" + tool, Input: input}
		got := e.svc.permissionAction(t.Context(), workspace, member.id, q)
		if got == nil || *got != (PermissionAction{Kind: tool}) {
			t.Errorf("%s %s: %+v", tool, input, got)
		}
	}
	check(ws, "publish_app", `{"space_id":3,"app_id":61,"name":"Made up"}`)
	check(ws, "archive_card", `{"space_id":3,"board_id":42,"card_id":52}`)
	check(ws, "archive_card", `{"space_id":2,"board_id":41,"card_id":52}`)
	check(ws, "archive_card", `{"space_id":3,"board_id":41,"card_id":99}`)
	check(ws, "update_board", `{"space_id":1,"board_id":1}`)
	check(e.workspace(member), "update_board", `{"space_id":3,"board_id":41}`)
	e.exec("DELETE FROM space_members WHERE space_id=3 AND user_id=?", member.id)
	check(ws, "update_board", `{"space_id":3,"board_id":41}`)
}

func TestPermissionActionVariantsAndFallback(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	for _, tc := range []struct{ tool, args, kind string }{
		{"write_doc", `"path":"notes.md"`, "create_doc"},
		{"write_doc", `"base_version":"v"`, "write_doc"},
		{"delete_doc", `"path":"notes.md"`, "delete_doc"},
		{"restore_doc", `"path":"notes.md"`, "restore_doc"},
		{"set_blocked", `"reason":null`, "unblock_card"},
		{"set_blocked", `"reason":null,"blocked_by":[1]`, "set_blocked"},
		{"update_app", `"archived":true`, "archive_app"},
		{"update_app", `"archived":false`, "restore_app"},
		{"update_board", `"archived":false`, "restore_board"},
		{"create_board", `"name":"Next"`, "create_board"},
		{"create_app", `"name":"Next"`, "create_app"},
		{"duplicate_app", `"app_id":8`, "duplicate_app"},
		{"install_gallery_app", `"name":"Next"`, "install_gallery_app"},
		{"install_app_template", `"name":"Next"`, "install_app_template"},
		{"list_cards", `"board_id":1`, ""},
		{"delete_doc", `"space_id":2`, ""},
		{"delete_doc", `"PATH":"a","path":"b"`, ""},
		{"delete_doc", `"path":"a"} {"description":"b"`, ""},
		{"delete_doc", `"path":"a"…`, ""},
	} {
		q := cliworker.PermissionRequest{Tool: "mcp__taskto__" + tc.tool, Input: `{"space_id":1,` + tc.args + `}`}
		got := e.svc.permissionAction(t.Context(), ws, owner.id, q)
		if got == nil && tc.kind != "" || got != nil && got.Kind != tc.kind {
			t.Errorf("%s %s: %+v, want %q", tc.tool, tc.args, got, tc.kind)
		}
	}
}
