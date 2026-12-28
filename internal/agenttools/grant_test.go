package agenttools

import (
	"maps"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/auth"
)

var grantedTools = map[Grant][]string{
	GrantWriteDocs: {"write_doc", "move_doc", "delete_doc", "restore_doc"},
	GrantBoards: {"list_members", "search_cards", "list_boards", "list_cards", "show_card", "create_card", "update_card",
		"move_card", "comment_card", "set_blocked", "create_board", "update_board", "archive_card", "restore_card"},
	GrantApps: {"search_records", "app_catalog", "list_apps", "list_integrations", "show_app", "list_app_rows", "query_app_rows",
		"create_app", "update_app", "list_gallery_apps", "install_gallery_app", "list_app_templates", "install_app_template",
		"duplicate_app", "list_app_effects", "list_app_releases", "show_app_roles", "list_app_actions", "run_app_action", "publish_app"},
}

func holding(grants ...Grant) *Assistant {
	return &Assistant{AssistantClient: auth.AssistantClient{Token: auth.Token{Assistant: &auth.AssistantGrant{Open: "blocked",
		WriteDocs: slices.Contains(grants, GrantWriteDocs), Boards: slices.Contains(grants, GrantBoards), Apps: slices.Contains(grants, GrantApps)}}}}
}

func allowedNames(a *Assistant) []string {
	names := map[string]bool{}
	for _, d := range Definitions() {
		names[d.Name] = true
	}
	maps.Copy(names, map[string]bool{"not_a_tool": true, "team_7_open_issue": true, "cli_turn": true})
	for _, table := range []map[string]Class{AssistantToolClasses(), ConversationReadClasses()} {
		for name := range table {
			names[name] = true
		}
	}
	var out []string
	for name := range names {
		if a.Allows(name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func TestEachGrantAllowsItsOwnToolsAndNoOthers(t *testing.T) {
	if got := allowedNames(holding()); !slices.Equal(got, []string{"list_spaces"}) {
		t.Fatalf("an assistant with nothing granted may call %v", got)
	}
	every := []string{"list_spaces"}
	for _, grant := range Grants() {
		want := append([]string{"list_spaces"}, grantedTools[grant]...)
		every = append(every, grantedTools[grant]...)
		slices.Sort(want)
		if got := allowedNames(holding(grant)); !slices.Equal(got, want) {
			t.Errorf("%s allows %v, want %v", grant, got, want)
		}
	}
	slices.Sort(every)
	if got := allowedNames(holding(Grants()...)); !slices.Equal(got, every) {
		t.Errorf("every grant together allows %v, want %v", got, every)
	}
}

func TestAToolAddedWithNoGrantIsRefusedToAnAssistant(t *testing.T) {
	before := parsedDefinitions
	t.Cleanup(func() { parsedDefinitions = before })
	defs := append(Definitions(),
		Definition{Name: "later_read", Class: ClassRead, ReadOnly: true},
		Definition{Name: "later_write", Class: ClassWrite},
		Definition{Name: "later_unknown", Class: ClassWrite, Grant: "everything"},
		Definition{Name: "later_board", Class: ClassWrite, Grant: GrantBoards})
	parsedDefinitions = func() []Definition { return defs }
	all := holding(Grants()...)
	for _, name := range []string{"later_read", "later_write", "later_unknown"} {
		if all.Allows(name) {
			t.Errorf("%s was given to no choice and is allowed", name)
		}
	}
	if !all.Allows("later_board") || holding(GrantWriteDocs, GrantApps).Allows("later_board") {
		t.Error("a new tool doesn't follow the grant it names")
	}
}

func TestAGrantNeverReachesTheConversationsAnAssistantOpens(t *testing.T) {
	g := holding(Grants()...).Token.Assistant
	if got := assistantTurnNames(g); len(got) != 0 {
		t.Fatalf("the turns of an assistant that may change things get %v", got)
	}
	g.Files, g.TurnFiles, g.Skills, g.Questions = true, true, true, true
	for _, name := range assistantTurnNames(g) {
		if d, ok := definitionOf(name); !ok || d.Grant != "" {
			t.Errorf("a turn gets %s, which belongs to %q", name, d.Grant)
		}
	}
}
