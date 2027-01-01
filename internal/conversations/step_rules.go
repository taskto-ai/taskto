package conversations

type stepRule int

const (
	stepWithheld stepRule = iota
	stepInReadableSpaces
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
	"fresh":        detailWithheld,
	"reopened":     detailWithheld,
	"files":        detailWithheld,
	"limited":      detailWithheld,
	"outcome":      detailWithheld,
	"reason":       detailWithheld,
	"tools":        detailWithheld,
	"toolsPartial": detailWithheld,
	"handedOver":   detailWithheld,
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
	"open_conversation":         stepInReadableSpaces,
	"list_members":              stepInReadableSpaces,
	"search_docs":               stepInReadableSpaces,
	"search_cards":              stepInReadableSpaces,
	"search_records":            stepInReadableSpaces,
	"list_docs":                 stepInReadableSpaces,
	"read_doc":                  stepInReadableSpaces,
	"write_doc":                 stepInReadableSpaces,
	"move_doc":                  stepInReadableSpaces,
	"delete_doc":                stepInReadableSpaces,
	"doc_history":               stepInReadableSpaces,
	"restore_doc":               stepInReadableSpaces,
	"list_boards":               stepInReadableSpaces,
	"list_cards":                stepInReadableSpaces,
	"show_card":                 stepInReadableSpaces,
	"create_card":               stepInReadableSpaces,
	"update_card":               stepInReadableSpaces,
	"move_card":                 stepInReadableSpaces,
	"comment_card":              stepInReadableSpaces,
	"set_blocked":               stepInReadableSpaces,
	"create_board":              stepInReadableSpaces,
	"update_board":              stepInReadableSpaces,
	"archive_card":              stepInReadableSpaces,
	"restore_card":              stepInReadableSpaces,
	"list_apps":                 stepInReadableSpaces,
	"list_integrations":         stepInReadableSpaces,
	"show_app":                  stepInReadableSpaces,
	"list_app_rows":             stepInReadableSpaces,
	"query_app_rows":            stepInReadableSpaces,
	"create_app":                stepInReadableSpaces,
	"update_app":                stepInReadableSpaces,
	"install_gallery_app":       stepInReadableSpaces,
	"install_app_template":      stepInReadableSpaces,
	"duplicate_app":             stepInReadableSpaces,
	"list_app_releases":         stepInReadableSpaces,
	"show_app_roles":            stepInReadableSpaces,
	"list_app_actions":          stepInReadableSpaces,
	"run_app_action":            stepInReadableSpaces,
	"publish_app":               stepInReadableSpaces,
	"list_record_collections":   stepInReadableSpaces,
	"declare_record_collection": stepInReadableSpaces,
	"list_records":              stepInReadableSpaces,
	"get_record":                stepInReadableSpaces,
	"create_record":             stepInReadableSpaces,
	"update_record":             stepInReadableSpaces,
	"delete_record":             stepInReadableSpaces,
	"open_in_app":               stepInReadableSpaces,

	"remind_me":                 stepWithheld,
	"search_mail":               stepWithheld,
	"read_mail":                 stepWithheld,
	"list_calendar_events":      stepWithheld,
	"request_secret":            stepOpen,
	"propose_memory":            stepWithheld,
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
