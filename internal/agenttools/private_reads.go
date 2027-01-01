package agenttools

import (
	"context"
	"slices"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/conversations"
)

type privateRule int

const (
	privateUndecided privateRule = iota
	readsSpace
	writesSpace
	findsInSpaces
	returnsNothingRead
	followsChats
	ownerOnlyText
	notSpaceText
)

var privateRules = map[string]privateRule{
	"list_docs":               readsSpace,
	"read_doc":                readsSpace,
	"doc_history":             readsSpace,
	"list_boards":             readsSpace,
	"list_cards":              readsSpace,
	"show_card":               readsSpace,
	"list_apps":               readsSpace,
	"list_integrations":       readsSpace,
	"show_app":                readsSpace,
	"list_app_rows":           readsSpace,
	"query_app_rows":          readsSpace,
	"list_app_effects":        readsSpace,
	"list_app_releases":       readsSpace,
	"show_app_roles":          readsSpace,
	"list_app_actions":        readsSpace,
	"list_record_collections": readsSpace,
	"list_records":            readsSpace,
	"get_record":              readsSpace,

	"update_card":          writesSpace,
	"move_card":            writesSpace,
	"set_blocked":          writesSpace,
	"archive_card":         writesSpace,
	"restore_card":         writesSpace,
	"update_board":         writesSpace,
	"create_app":           writesSpace,
	"update_app":           writesSpace,
	"install_gallery_app":  writesSpace,
	"install_app_template": writesSpace,
	"duplicate_app":        writesSpace,
	"publish_app":          writesSpace,
	"run_app_action":       writesSpace,
	"create_record":        writesSpace,
	"update_record":        writesSpace,

	"search_docs":    findsInSpaces,
	"search_cards":   findsInSpaces,
	"search_records": findsInSpaces,

	"list_members":              returnsNothingRead,
	"write_doc":                 returnsNothingRead,
	"move_doc":                  returnsNothingRead,
	"delete_doc":                returnsNothingRead,
	"restore_doc":               returnsNothingRead,
	"create_board":              returnsNothingRead,
	"create_card":               returnsNothingRead,
	"comment_card":              returnsNothingRead,
	"declare_record_collection": returnsNothingRead,
	"delete_record":             returnsNothingRead,
	"open_in_app":               returnsNothingRead,
	"open_conversation":         returnsNothingRead,

	"search_conversations":    followsChats,
	"read_child_conversation": followsChats,
	"wait_conversations":      followsChats,

	"search_files":         ownerOnlyText,
	"read_file":            ownerOnlyText,
	"search_mail":          ownerOnlyText,
	"read_mail":            ownerOnlyText,
	"list_calendar_events": ownerOnlyText,
	"browser_tabs":         ownerOnlyText,
	"browser_open":         ownerOnlyText,
	"browser_navigate":     ownerOnlyText,
	"browser_snapshot":     ownerOnlyText,
	"browser_click":        ownerOnlyText,
	"browser_type":         ownerOnlyText,
	"browser_press":        ownerOnlyText,
	"browser_help":         ownerOnlyText,

	"browser_close":             notSpaceText,
	"request_secret":            notSpaceText,
	"remind_me":                 notSpaceText,
	"propose_memory":            notSpaceText,
	"list_spaces":               notSpaceText,
	"list_skills":               notSpaceText,
	"read_skill":                notSpaceText,
	"app_catalog":               notSpaceText,
	"list_gallery_apps":         notSpaceText,
	"list_app_templates":        notSpaceText,
	"list_routines":             notSpaceText,
	"propose_routine":           notSpaceText,
	"update_routine":            notSpaceText,
	"pause_routine":             notSpaceText,
	"routine_notify":            notSpaceText,
	"list_file_sources":         notSpaceText,
	"list_computer_folders":     notSpaceText,
	"list_computer_files":       notSpaceText,
	"read_computer_file":        notSpaceText,
	"write_computer_file":       notSpaceText,
	"start_job":                 notSpaceText,
	"list_jobs":                 notSpaceText,
	"read_job":                  notSpaceText,
	"stop_job":                  notSpaceText,
	"wait_for_job":              notSpaceText,
	"stop_conversation":         notSpaceText,
	"send_conversation":         notSpaceText,
	"answer_question":           notSpaceText,
	"rename_conversation":       notSpaceText,
	"adopt_conversation":        notSpaceText,
	"conclude_conversation":     notSpaceText,
	"ask_question":              notSpaceText,
	"app_guide":                 notSpaceText,
	"list_app_screens":          notSpaceText,
	"run_app_command":           notSpaceText,
	"show_settings":             notSpaceText,
	"update_my_settings":        notSpaceText,
	"update_workspace_settings": notSpaceText,
}

var childChatTools = []string{"open_conversation", "stop_conversation", "send_conversation", "answer_question",
	"rename_conversation", "adopt_conversation", "conclude_conversation"}

func HistoryReads(tool string) conversations.ToolReads {
	if slices.Contains(childChatTools, tool) {
		return conversations.ToolReadsChats
	}
	switch privateRules[tool] {
	case readsSpace, writesSpace:
		return conversations.ToolReadsNamedSpace
	case findsInSpaces:
		return conversations.ToolReadsFoundSpaces
	case followsChats:
		return conversations.ToolReadsChats
	case returnsNothingRead, ownerOnlyText, notSpaceText:
		return conversations.ToolReadsNoSpace
	}
	return conversations.ToolReadsUnknown
}

func (s *Service) entered(ctx context.Context, c *call, sp access.Space) error {
	if sp.Kind != access.Private {
		return nil
	}
	switch privateRules[c.tool] {
	case findsInSpaces, returnsNothingRead:
		return nil
	case privateUndecided, writesSpace:
		return s.notePrivateRead(ctx, c)
	}
	c.gotPrivate = true
	return nil
}

func (c *call) found(spaces []access.Space, space int64) {
	c.gotPrivate = c.gotPrivate || slices.ContainsFunc(spaces, func(sp access.Space) bool {
		return sp.ID == space && sp.Kind == access.Private
	})
}

func (s *Service) notePrivateRead(ctx context.Context, c *call) error {
	if c.Conversation == 0 {
		return nil
	}
	return conversations.NotePrivateRead(ctx, s.o.DB, c.Conversation)
}
