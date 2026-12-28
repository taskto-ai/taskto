package conversations

type stepRule int

const (
	stepWithheld stepRule = iota
	stepInSharedSpaces
	stepOpen
	stepReply
)

type detailRule int

const (
	detailWithheld detailRule = iota
	detailOfSpaces
	detailOfReply
)

var (
	toolSpaceKeys = []string{"space_id", "destination_space_id"}
	cliSpaceKeys  = []string{"space"}
)

var cliDetailFields = map[string]detailRule{
	"apps":         detailOfSpaces,
	"changes":      detailOfSpaces,
	"help":         detailOfReply,
	"continued":    detailWithheld,
	"files":        detailWithheld,
	"limited":      detailWithheld,
	"reason":       detailWithheld,
	"tools":        detailWithheld,
	"toolsPartial": detailWithheld,
	"transcript":   detailWithheld,
	"turn":         detailWithheld,
	"usage":        detailWithheld,
}

var stepRules = map[string]stepRule{
	cliTool:      stepReply,
	"pause_safe": stepReply,
	"pause_once": stepReply,

	"list_spaces":               stepWithheld,
	"list_skills":               stepWithheld,
	"read_skill":                stepWithheld,
	"search_conversations":      stepWithheld,
	"list_app_effects":          stepWithheld,
	"wait_conversations":        stepWithheld,
	"read_child_conversation":   stepWithheld,
	"stop_conversation":         stepWithheld,
	"send_conversation":         stepWithheld,
	"answer_question":           stepWithheld,
	"rename_conversation":       stepWithheld,
	"adopt_conversation":        stepWithheld,
	"conclude_conversation":     stepWithheld,
	"open_conversation":         stepInSharedSpaces,
	"list_members":              stepInSharedSpaces,
	"search_docs":               stepInSharedSpaces,
	"search_cards":              stepInSharedSpaces,
	"search_records":            stepInSharedSpaces,
	"list_docs":                 stepInSharedSpaces,
	"read_doc":                  stepInSharedSpaces,
	"write_doc":                 stepInSharedSpaces,
	"move_doc":                  stepInSharedSpaces,
	"delete_doc":                stepInSharedSpaces,
	"doc_history":               stepInSharedSpaces,
	"restore_doc":               stepInSharedSpaces,
	"list_boards":               stepInSharedSpaces,
	"list_cards":                stepInSharedSpaces,
	"show_card":                 stepInSharedSpaces,
	"create_card":               stepInSharedSpaces,
	"update_card":               stepInSharedSpaces,
	"move_card":                 stepInSharedSpaces,
	"comment_card":              stepInSharedSpaces,
	"set_blocked":               stepInSharedSpaces,
	"create_board":              stepInSharedSpaces,
	"update_board":              stepInSharedSpaces,
	"archive_card":              stepInSharedSpaces,
	"restore_card":              stepInSharedSpaces,
	"list_apps":                 stepInSharedSpaces,
	"list_integrations":         stepInSharedSpaces,
	"show_app":                  stepInSharedSpaces,
	"list_app_rows":             stepInSharedSpaces,
	"query_app_rows":            stepInSharedSpaces,
	"create_app":                stepInSharedSpaces,
	"update_app":                stepInSharedSpaces,
	"install_gallery_app":       stepInSharedSpaces,
	"install_app_template":      stepInSharedSpaces,
	"duplicate_app":             stepInSharedSpaces,
	"list_app_releases":         stepInSharedSpaces,
	"show_app_roles":            stepInSharedSpaces,
	"list_app_actions":          stepInSharedSpaces,
	"run_app_action":            stepInSharedSpaces,
	"publish_app":               stepInSharedSpaces,
	"list_record_collections":   stepInSharedSpaces,
	"declare_record_collection": stepInSharedSpaces,
	"list_records":              stepInSharedSpaces,
	"get_record":                stepInSharedSpaces,
	"create_record":             stepInSharedSpaces,
	"update_record":             stepInSharedSpaces,
	"delete_record":             stepInSharedSpaces,
	"open_in_app":               stepInSharedSpaces,

	"request_secret":            stepOpen,
	"app_catalog":               stepOpen,
	"list_gallery_apps":         stepOpen,
	"list_app_templates":        stepOpen,
	"browser_tabs":              stepOpen,
	"browser_open":              stepOpen,
	"browser_navigate":          stepOpen,
	"browser_snapshot":          stepOpen,
	"browser_click":             stepOpen,
	"browser_type":              stepOpen,
	"browser_press":             stepOpen,
	"browser_close":             stepOpen,
	"browser_help":              stepOpen,
	"list_routines":             stepOpen,
	"propose_routine":           stepOpen,
	"update_routine":            stepOpen,
	"pause_routine":             stepOpen,
	"routine_notify":            stepOpen,
	"list_file_sources":         stepOpen,
	"search_files":              stepOpen,
	"read_file":                 stepOpen,
	"list_computer_folders":     stepOpen,
	"list_computer_files":       stepOpen,
	"read_computer_file":        stepOpen,
	"write_computer_file":       stepOpen,
	"ask_question":              stepOpen,
	"start_job":                 stepOpen,
	"list_jobs":                 stepOpen,
	"read_job":                  stepOpen,
	"stop_job":                  stepOpen,
	"wait_for_job":              stepOpen,
	"app_guide":                 stepOpen,
	"list_app_screens":          stepOpen,
	"run_app_command":           stepOpen,
	"show_settings":             stepOpen,
	"update_my_settings":        stepOpen,
	"update_workspace_settings": stepOpen,
}
