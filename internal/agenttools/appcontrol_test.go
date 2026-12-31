package agenttools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/appguide"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/uploadscan"
)

type sentToWindows struct {
	workspace, user int64
	kind, value     string
}

type fakeWindows struct {
	open int
	sent []sentToWindows
}

func (f *fakeWindows) Open(workspace, user int64, path string) (int, error) {
	f.sent = append(f.sent, sentToWindows{workspace, user, "open", path})
	return f.open, nil
}

func (f *fakeWindows) Run(workspace, user int64, command string) (int, error) {
	f.sent = append(f.sent, sentToWindows{workspace, user, "command", command})
	return f.open, nil
}

func (f *fakeWindows) Changed(workspace, user int64) (int, error) {
	f.sent = append(f.sent, sentToWindows{workspace, user, "settings", ""})
	return f.open, nil
}

func (w *world) control() *fakeWindows {
	w.t.Helper()
	windows := &fakeWindows{open: 1}
	w.tools.SetAppControl(AppControl{Accounts: auth.New(w.db, auth.Options{}), Chats: w.chats(), UploadScan: uploadscan.New(w.db), Windows: windows, PublicURL: "https://taskto.example.com"})
	return windows
}

func (w *world) refused(c Caller, name string, args any) *Refusal {
	w.t.Helper()
	raw, err := encode(args)
	if err != nil {
		w.t.Fatal(err)
	}
	_, err = w.tools.CallContent(context.Background(), c, name, raw)
	var refusal *Refusal
	if !errors.As(err, &refusal) {
		w.t.Fatalf("%s %v = %v, want a refusal", name, args, err)
	}
	return refusal
}

func (w *world) audited(action string) int64 {
	w.t.Helper()
	return w.insert(`SELECT count(*) FROM audit_events WHERE action = ?`, action)
}

func TestTheGuideListsFindsAndReadsItsTopics(t *testing.T) {
	w := newWorld(t)
	all := w.ok(w.bobConv, "app_guide", map[string]any{})["topics"].([]any)
	if len(all) != len(appguide.Topics()) {
		t.Fatalf("%d topics listed", len(all))
	}
	first := all[0].(map[string]any)
	if first["id"] != "overview" || first["summary"] == "" || first["body"] != nil {
		t.Fatalf("the first topic of the list = %v", first)
	}
	found := w.ok(w.bobConv, "app_guide", map[string]any{"query": "routine paused"})["topics"].([]any)
	if len(found) == 0 || len(found) == len(all) {
		t.Fatalf("a query finds %d of %d topics", len(found), len(all))
	}
	topic := w.ok(w.bobConv, "app_guide", map[string]any{"topic": "boards"})
	if !strings.Contains(topic["body"].(string), "personal board") || len(topic["tools"].([]any)) == 0 {
		t.Fatalf("the boards topic = %v", topic)
	}
	w.status(http.StatusBadRequest, w.bobConv, "app_guide", map[string]any{"topic": "nothing"})
	w.status(http.StatusBadRequest, w.bobConv, "app_guide", map[string]any{"topic": "boards", "query": "card"})
}

func TestEveryToolAGuideTopicNamesExists(t *testing.T) {
	defined := map[string]bool{}
	for _, d := range Definitions() {
		defined[d.Name] = true
	}
	for _, topic := range appguide.Topics() {
		for _, name := range topic.Tools {
			if !defined[name] {
				t.Errorf("the topic %s names the tool %s, which tools.json doesn't define", topic.ID, name)
			}
		}
		for _, d := range Definitions() {
			if strings.Contains(topic.Body, "`"+d.Name+"`") && !slices.Contains(topic.Tools, d.Name) {
				t.Errorf("the topic %s mentions %s in its text and not in its tools", topic.ID, d.Name)
			}
		}
	}
}

func TestTheControlToolsAreTheOnesKeptOffComputersAndTokensWithoutTheSwitch(t *testing.T) {
	for _, d := range Definitions() {
		if (IsAppControlTool(d.Name) || conversations.IsAccountTool(d.Name)) != d.NoComputer {
			t.Errorf("%s: a control tool %v, kept off computers %v", d.Name, IsAppControlTool(d.Name), d.NoComputer)
		}
		if IsAppControlTool(d.Name) && (d.ReadOnly || d.Class != ClassWrite || d.OnComputers()) {
			t.Errorf("%s: read only %v, class %s, on computers %v", d.Name, d.ReadOnly, d.Class, d.OnComputers())
		}
	}
}

func screenIDs(reply map[string]any) []string {
	var ids []string
	for _, s := range reply["screens"].([]any) {
		ids = append(ids, s.(map[string]any)["id"].(string))
	}
	return ids
}

func TestScreensAreListedByTheCallersRole(t *testing.T) {
	w := newWorld(t)
	w.control()
	admin := screenIDs(w.ok(w.aliceConv, "list_app_screens", map[string]any{}))
	member := screenIDs(w.ok(w.bobConv, "list_app_screens", map[string]any{}))
	if !slices.Contains(admin, "admin/members") || slices.Contains(member, "admin/members") {
		t.Fatalf("admin screens: the admin has %v, the member %v", slices.Contains(admin, "admin/members"), slices.Contains(member, "admin/members"))
	}
	for _, ids := range [][]string{admin, member} {
		if !slices.Contains(ids, "boards") || !slices.Contains(ids, "settings/tokens") || slices.Contains(ids, "server/status") {
			t.Fatalf("screens = %v", ids)
		}
	}
	w.exec(`UPDATE workspaces SET is_setup = 1 WHERE id = ?`, w.one)
	if operator := screenIDs(w.ok(w.aliceConv, "list_app_screens", map[string]any{"area": "server"})); !slices.Contains(operator, "server/status") {
		t.Fatalf("the operator's server screens = %v", operator)
	}
	if got := screenIDs(w.ok(w.bobConv, "list_app_screens", map[string]any{"area": "server"})); len(got) != 0 {
		t.Fatalf("a member's server screens = %v", got)
	}
	reply := w.ok(w.bobConv, "list_app_screens", map[string]any{"area": "main"})
	if first := reply["screens"].([]any)[0].(map[string]any); first["path"] != fmt.Sprintf("/w/%d/home", w.one) {
		t.Fatalf("the first main screen = %v", first)
	}
	if len(reply["commands"].([]any)) != len(appguide.Commands()) {
		t.Fatalf("commands = %v", reply["commands"])
	}
	w.status(http.StatusBadRequest, w.bobConv, "list_app_screens", map[string]any{"area": "elsewhere"})
}

func TestOpenInAppOpensWhatTheCallerCanReadAsATab(t *testing.T) {
	w := newWorld(t)
	windows := w.control()
	w.seed(w.shared, w.one, "plan.md", []byte("the plan"))
	w.seed(w.alicePrivate, w.one, "diary.md", []byte("mine"))
	card := w.ok(w.aliceConv, "create_card", map[string]any{"space_id": w.alicePrivate, "board_id": w.alicePersonal, "title": "Ship it"})

	prefix := fmt.Sprintf("/w/%d/", w.one)
	for name, c := range map[string]struct {
		args map[string]any
		path string
	}{
		"screen":       {map[string]any{"screen": "settings/tokens"}, prefix + "settings/tokens"},
		"document":     {map[string]any{"document": map[string]any{"space_id": w.shared, "path": "plan.md"}}, fmt.Sprintf("%sknowledge/%d:plan.md", prefix, w.shared)},
		"board":        {map[string]any{"board": map[string]any{"space_id": w.alicePrivate, "board_id": w.alicePersonal}}, fmt.Sprintf("%sboards/%d:%d", prefix, w.alicePrivate, w.alicePersonal)},
		"card":         {map[string]any{"board": map[string]any{"space_id": w.alicePrivate, "board_id": w.alicePersonal, "card_id": card["id"]}}, fmt.Sprintf("%sboards/%d:%d:%d", prefix, w.alicePrivate, w.alicePersonal, id(card["id"]))},
		"conversation": {map[string]any{"conversation_id": w.aliceConv}, fmt.Sprintf("%sconversations/%d", prefix, w.aliceConv)},
	} {
		windows.sent = nil
		reply := w.ok(w.aliceConv, "open_in_app", c.args)
		if reply["path"] != c.path || reply["url"] != "https://taskto.example.com"+c.path || reply["windows"] != float64(1) {
			t.Errorf("%s: reply %v, want the path %s", name, reply, c.path)
		}
		if len(windows.sent) != 1 || windows.sent[0] != (sentToWindows{w.one, w.alice, "open", c.path}) {
			t.Errorf("%s: sent %v", name, windows.sent)
		}
	}

	windows.sent = nil
	for name, args := range map[string]map[string]any{
		"another person's private document": {"document": map[string]any{"space_id": w.alicePrivate, "path": "diary.md"}},
		"another person's board":            {"board": map[string]any{"space_id": w.alicePrivate, "board_id": w.alicePersonal}},
		"another person's conversation":     {"conversation_id": w.aliceConv},
		"a document that isn't there":       {"document": map[string]any{"space_id": w.shared, "path": "missing.md"}},
	} {
		if code, out := w.call(w.bobConv, "open_in_app", args); code != http.StatusNotFound {
			t.Errorf("%s: %d %v, want not found", name, code, out)
		}
	}
	if code, out := w.call(w.aliceConv, "open_in_app", map[string]any{"document": map[string]any{"space_id": w.alicePrivate2, "path": "x.md"}}); code != http.StatusNotFound {
		t.Errorf("a space of another workspace: %d %v", code, out)
	}
	for name, args := range map[string]map[string]any{
		"an admin screen for a member": {"screen": "admin/members"},
		"an unknown screen":            {"screen": "nowhere"},
		"no target":                    {},
		"two targets":                  {"screen": "boards", "conversation_id": w.bobConv},
	} {
		if code, out := w.call(w.bobConv, "open_in_app", args); code != http.StatusBadRequest {
			t.Errorf("%s: %d %v, want a bad request", name, code, out)
		}
	}
	if len(windows.sent) != 0 {
		t.Fatalf("a refused open reached the windows: %v", windows.sent)
	}

	windows.open = 0
	if reply := w.ok(w.bobConv, "open_in_app", map[string]any{"screen": "boards"}); reply["windows"] != float64(0) || !strings.Contains(reply["note"].(string), "no window") {
		t.Fatalf("with no window open: %v", reply)
	}
}

func TestRunAppCommandSendsThePalettesAction(t *testing.T) {
	w := newWorld(t)
	windows := w.control()
	reply := w.ok(w.bobConv, "run_app_command", map[string]any{"command": "theme_dark"})
	if reply["command"] != "theme_dark" || reply["windows"] != float64(1) {
		t.Fatalf("reply = %v", reply)
	}
	if len(windows.sent) != 1 || windows.sent[0] != (sentToWindows{w.one, w.bob, "command", "themeDark"}) {
		t.Fatalf("sent %v", windows.sent)
	}
	w.status(http.StatusBadRequest, w.bobConv, "run_app_command", map[string]any{"command": "delete_everything"})
	if len(windows.sent) != 1 {
		t.Fatalf("an unknown command reached the windows: %v", windows.sent)
	}
}

func TestControlToolsRunOnlyWhereTheOwnerIsOrWithTheTokensSwitch(t *testing.T) {
	w := newWorld(t)
	windows := w.control()
	routine, _ := w.routineRun(w.one, w.alice)
	calls := map[string]map[string]any{
		"open_in_app":               {"screen": "boards"},
		"run_app_command":           {"command": "theme_dark"},
		"update_my_settings":        {"locale": "pt-BR"},
		"update_workspace_settings": {"name": "Renamed", "current_name": "One"},
	}
	if len(calls) != len(appControlTools) {
		t.Fatalf("%d control tools, %d tried", len(appControlTools), len(calls))
	}
	audits := w.insert(`SELECT count(*) FROM audit_events`)
	for name, args := range calls {
		for who, c := range map[string]Caller{
			"a routine's run":             {Workspace: w.one, User: w.alice, Conversation: routine, Chat: true},
			"another person's chat":       {Workspace: w.one, User: w.alice, Conversation: w.bobConv, Chat: true},
			"a conversation with no chat": {Workspace: w.one, User: w.alice, Conversation: w.aliceConv},
			"a paired computer's turn":    {Workspace: w.one, User: w.alice, Conversation: w.aliceConv, Chat: true, OnComputer: true},
			"a connected assistant":       {Workspace: w.one, User: w.alice, Token: "assistant", Assistant: &Assistant{}},
		} {
			if refusal := w.refused(c, name, args); refusal.Status != http.StatusForbidden {
				t.Errorf("%s from %s: %d %s (%s)", name, who, refusal.Status, refusal.Message, refusal.Code)
			}
		}
		token := Caller{Workspace: w.one, User: w.alice, Token: "laptop"}
		if refusal := w.refused(token, name, args); refusal.Code != apierr.CodeTokenAppControlOff {
			t.Errorf("%s with a token that lacks the switch: %d %s", name, refusal.Status, refusal.Code)
		}
	}
	if len(windows.sent) != 0 || w.insert(`SELECT count(*) FROM audit_events`) != audits {
		t.Fatalf("a refused call sent %v or was audited", windows.sent)
	}
	if got := w.insert(`SELECT count(*) FROM workspaces WHERE id = ? AND name = 'One'`, w.one) + w.insert(`SELECT count(*) FROM users WHERE id = ? AND locale = ''`, w.alice); got != 2 {
		t.Fatal("a refused call changed a setting")
	}

	token := Caller{Workspace: w.one, User: w.alice, Token: "laptop", AppControl: true}
	for name, args := range calls {
		raw, _ := encode(args)
		if _, err := w.tools.CallContent(context.Background(), token, name, raw); err != nil {
			t.Errorf("%s with the token's switch on: %v", name, err)
		}
	}
	if len(windows.sent) != len(calls) {
		t.Fatalf("the token's calls sent %v", windows.sent)
	}
}

func TestOwnSettingsAreReadAndChanged(t *testing.T) {
	w := newWorld(t)
	windows := w.control()
	shown := w.ok(w.bobConv, "show_settings", map[string]any{})
	if mine := shown["mine"].(map[string]any); mine["locale"] != "" || mine["time_zone"] != "" {
		t.Fatalf("mine = %v", mine)
	}
	if workspace := shown["workspace"].(map[string]any); workspace["name"] != "One" || workspace["public_links"] != "off" || workspace["upload_secret_scan"] != "off" || shown["may_change_workspace"] != false {
		t.Fatalf("settings = %v", shown)
	}
	if w.ok(w.aliceConv, "show_settings", map[string]any{})["may_change_workspace"] != true {
		t.Fatal("an admin may change the workspace's settings")
	}
	changed := w.ok(w.bobConv, "update_my_settings", map[string]any{"locale": "pt-BR", "time_zone": "America/Sao_Paulo"})["mine"].(map[string]any)
	if changed["locale"] != "pt-BR" || changed["time_zone"] != "America/Sao_Paulo" {
		t.Fatalf("changed = %v", changed)
	}
	if w.insert(`SELECT count(*) FROM users WHERE id = ? AND locale = ''`, w.alice) != 1 {
		t.Fatal("another person's language changed")
	}
	if len(windows.sent) != 1 || windows.sent[0] != (sentToWindows{w.one, w.bob, "settings", ""}) {
		t.Fatalf("the person's open windows were told %v", windows.sent)
	}
	only := w.ok(w.bobConv, "update_my_settings", map[string]any{"locale": ""})["mine"].(map[string]any)
	if only["locale"] != "" || only["time_zone"] != "America/Sao_Paulo" {
		t.Fatalf("after clearing the language alone: %v", only)
	}
	if out := w.status(http.StatusBadRequest, w.bobConv, "update_my_settings", map[string]any{"locale": "not a tag"}); out["code"] != string(apierr.CodeLocaleInvalid) {
		t.Fatalf("a bad language = %v", out)
	}
	if out := w.status(http.StatusBadRequest, w.bobConv, "update_my_settings", map[string]any{"time_zone": "Mars/Olympus"}); out["code"] != string(apierr.CodeTimeZoneInvalid) {
		t.Fatalf("a bad time zone = %v", out)
	}
	w.status(http.StatusBadRequest, w.bobConv, "update_my_settings", map[string]any{})
	if len(windows.sent) != 2 {
		t.Fatalf("a refused change told the windows: %v", windows.sent)
	}
}

func TestOnlyAnAdminChangesTheWorkspacesSettingsAndItIsAudited(t *testing.T) {
	w := newWorld(t)
	windows := w.control()
	all := map[string]any{"name": "Acme", "current_name": "One", "locale": "pt-BR", "public_links": "on", "upload_secret_scan": "block"}
	audits := w.insert(`SELECT count(*) FROM audit_events`)
	if out := w.status(http.StatusForbidden, w.bobConv, "update_workspace_settings", all); out["code"] != string(apierr.CodeAdminOnly) {
		t.Fatalf("a member = %v", out)
	}
	if out := w.status(http.StatusBadRequest, w.aliceConv, "update_workspace_settings", map[string]any{"name": "Acme", "current_name": "One", "upload_secret_scan": "sometimes"}); out["code"] != string(apierr.CodeUploadScanInvalid) {
		t.Fatalf("a bad scan mode = %v", out)
	}
	w.status(http.StatusBadRequest, w.aliceConv, "update_workspace_settings", map[string]any{"public_links": "maybe"})
	w.status(http.StatusBadRequest, w.aliceConv, "update_workspace_settings", map[string]any{})
	w.status(http.StatusBadRequest, w.aliceConv, "update_workspace_settings", map[string]any{"name": "Acme"})
	w.status(http.StatusBadRequest, w.aliceConv, "update_workspace_settings", map[string]any{"current_name": "One", "locale": "pt-BR"})
	stale := map[string]any{"name": "Acme", "current_name": "Before", "locale": "pt-BR", "public_links": "on", "upload_secret_scan": "block"}
	if out := w.status(http.StatusConflict, w.aliceConv, "update_workspace_settings", stale); out["code"] != string(apierr.CodeWorkspaceNameChanged) || out["params"].(map[string]any)["current"] != "One" {
		t.Fatalf("a rename from a name the workspace no longer has = %v", out)
	}
	unchanged := `SELECT count(*) FROM workspaces WHERE id = ? AND name = 'One' AND locale = '' AND public_links = 'off' AND upload_secret_scan = 'off'`
	if w.insert(`SELECT count(*) FROM audit_events`) != audits || w.insert(unchanged, w.one) != 1 || len(windows.sent) != 0 {
		t.Fatalf("a refused change was applied, audited or told to the windows: %v", windows.sent)
	}

	workspace := w.ok(w.aliceConv, "update_workspace_settings", all)["workspace"].(map[string]any)
	for key, want := range all {
		if key != "current_name" && workspace[key] != want {
			t.Errorf("%s = %v, want %v", key, workspace[key], want)
		}
	}
	if len(windows.sent) != 1 || windows.sent[0] != (sentToWindows{w.one, w.alice, "settings", ""}) {
		t.Fatalf("the admin's open windows were told %v", windows.sent)
	}
	scan := w.ok(w.aliceConv, "update_workspace_settings", map[string]any{"upload_secret_scan": "warn"})["workspace"].(map[string]any)
	if scan["upload_secret_scan"] != "warn" || scan["name"] != "Acme" || scan["public_links"] != "on" {
		t.Fatalf("after the scan alone: %v", scan)
	}
	if w.audited("workspace_updated") != 1 || w.audited("upload_scan_changed") != 2 {
		t.Fatalf("after the scan alone: workspace_updated %d, upload_scan_changed %d", w.audited("workspace_updated"), w.audited("upload_scan_changed"))
	}
	if w.insert(`SELECT count(*) FROM audit_events WHERE workspace_id = ? AND actor_id = ?`, w.one, w.alice) != 3 {
		t.Fatal("the changes aren't recorded as the admin's, in the workspace")
	}
	if w.insert(`SELECT count(*) FROM workspaces WHERE id = ? AND name = 'Two' AND public_links = 'off'`, w.two) != 1 {
		t.Fatal("another workspace changed")
	}
	carol := Caller{Workspace: w.one, User: w.carol, Token: "laptop", AppControl: true}
	if refusal := w.refused(carol, "update_workspace_settings", all); refusal.Status != http.StatusNotFound {
		t.Fatalf("someone who is no member of the workspace: %d %s", refusal.Status, refusal.Message)
	}
}
