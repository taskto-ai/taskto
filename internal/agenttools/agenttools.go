package agenttools

import (
	"bytes"
	"context"
	"crypto/hmac"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentactivity"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/gallery"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/integrations"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/loadstats"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/ratelimit"
	"taskto.ai/taskto/internal/recordstore"
	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/search"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/skills"
	"taskto.ai/taskto/internal/toolapproval"
	"taskto.ai/taskto/internal/vault"
)

const AgentName = "taskto.ai agent"

const (
	MaxResult = 64 << 10
	maxBody   = 1 << 20
)

type Options struct {
	CLIWorkerMode     string
	IntegrationEgress egress.Policy
	Policy            agentpolicy.Gate
	Approvals         *toolapproval.Store
	Activity          *agentactivity.Service

	Gallery      *gallery.Service
	DB           *sql.DB
	Key          *serverkey.Key
	Access       *access.Checker
	Boards       *boards.Service
	Apps         *apps.Service
	Knowledge    *knowledge.Store
	Search       *search.Index
	Integrations *integrations.Store
	FileService  FileTools
	Accounts     AccountTools
	Skills       *skills.Store
	Routines     *routines.Service
	Browser      BrowserTools
	Jobs         JobTools
	Computers    ComputerFiles
	Gate         *conversations.Gate
	RecordStore  *recordstore.Service
}

type FileTools interface {
	FileSources(context.Context, int64, int64) ([]integrations.FileSource, error)
	SearchFiles(context.Context, int64, int64, int64, string, string) (integrations.FileList, error)
	ReadFile(context.Context, int64, int64, int64, string) (string, error)
}

type scopedFileTools interface {
	SearchFilesScope(context.Context, int64, int64, int64, string, string, string) (integrations.FileList, error)
}

type sourcedFileTools interface {
	SearchFilesSourced(context.Context, int64, int64, int64, string, string, string) (integrations.SourcedFileList, error)
	ReadFileSourced(context.Context, int64, int64, int64, string) (integrations.FileRead, error)
}

type BrowserTools interface {
	Call(ctx context.Context, workspace, user, conversation int64, name string, args json.RawMessage) (any, error)
}

type Service struct {
	Connectors    *vault.Connectors
	Requests      vault.Requests
	o             Options
	tools         map[string]tool
	models        atomic.Pointer[ModelReader]
	conversations atomic.Pointer[conversations.Service]
	activity      *agentactivity.Service
	approvals     approvalStore
	skillCalls    *ratelimit.Limiter
	answers       *ratelimit.Limiter
	accountCalls  *ratelimit.Limiter
	waitingCalls  *ratelimit.Limiter
	loadCalls     *ratelimit.Limiter
	load          atomic.Pointer[loadstats.Stats]
	control       atomic.Pointer[AppControl]
}

func (s *Service) SetConversations(service *conversations.Service) {
	service.SetToolReads(HistoryReads)
	s.conversations.Store(service)
}

type tool func(ctx context.Context, c *call, args json.RawMessage) (any, error)

//go:generate cp tools.json ../../agent/src/taskto-tools.json

//go:embed tools.json
var definitionsJSON []byte

type Definition struct {
	Name             string          `json:"name"`
	Description      string          `json:"description"`
	ReadOnly         bool            `json:"read_only"`
	Class            Class           `json:"class"`
	Grant            Grant           `json:"grant,omitempty"`
	InputSchema      json.RawMessage `json:"input_schema"`
	ConversationOnly bool            `json:"conversation_only,omitempty"`
	NoMCP            bool            `json:"no_mcp,omitempty"`
	NoToken          bool            `json:"no_token,omitempty"`
	NoApproval       bool            `json:"no_approval,omitempty"`
	ComputerOnly     bool            `json:"computer_only,omitempty"`
	NoComputer       bool            `json:"no_computer,omitempty"`
}

type approvalKey struct{}

func WithApproval(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, approvalKey{}, id)
}

func ApprovalOf(ctx context.Context) string {
	id, _ := ctx.Value(approvalKey{}).(string)
	return id
}

func (d Definition) Offered(withBrowser, tokens bool) bool {
	return !d.NoMCP && !d.ComputerOnly && (withBrowser || !d.ConversationOnly) && (!tokens || !d.NoToken)
}

func (d Definition) OnComputers() bool {
	return !d.NoMCP && !d.ConversationOnly && !d.NoToken && !d.NoComputer
}

func ComputerTool(name string) (Definition, bool) {
	for _, d := range Definitions() {
		if d.Name == name {
			return d, d.OnComputers()
		}
	}
	return Definition{}, false
}

var parsedDefinitions = sync.OnceValue(func() []Definition {
	var defs []Definition
	if err := json.Unmarshal(definitionsJSON, &defs); err != nil {
		panic("agenttools: tools.json: " + err.Error())
	}
	return defs
})

func Definitions() []Definition { return slices.Clone(parsedDefinitions()) }

func New(o Options) *Service {
	s := &Service{o: o, Connectors: vault.NewConnectors(o.DB, o.Key, o.IntegrationEgress, o.CLIWorkerMode),
		skillCalls: ratelimit.New(assistantSkillCalls, time.Minute, time.Now), answers: ratelimit.New(assistantAnswers, time.Minute, time.Now),
		accountCalls: ratelimit.New(assistantAccountCalls, time.Minute, time.Now),
		waitingCalls: ratelimit.New(assistantWaitingCalls, time.Minute, time.Now),
		loadCalls:    ratelimit.New(assistantLoadCalls, time.Minute, time.Now)}
	if o.Approvals != nil {
		s.approvals = o.Approvals
	}
	if s.activity = o.Activity; s.activity == nil && o.DB != nil {
		s.activity = agentactivity.New(o.DB)
	}
	s.tools = map[string]tool{
		"ask_question":            s.childTool("ask"),
		"conclude_conversation":   s.childTool("conclude"),
		"adopt_conversation":      s.childTool("adopt"),
		"rename_conversation":     s.childTool("rename"),
		"answer_question":         s.childTool("answer"),
		"send_conversation":       s.childTool("send"),
		"stop_conversation":       s.childTool("stop"),
		"read_child_conversation": s.childTool("read"),
		"wait_conversations":      s.childTool("wait"),
		"open_conversation":       s.childTool("open"),

		"request_secret":       s.requestSecret,
		"remind_me":            s.remindMe,
		"propose_memory":       s.proposeMemory,
		"list_spaces":          s.listSpaces,
		"list_members":         s.listMembers,
		"list_skills":          s.listSkills,
		"list_routines":        s.listRoutines,
		"propose_routine":      s.proposeRoutine,
		"update_routine":       s.updateRoutine,
		"pause_routine":        s.pauseRoutine,
		"routine_notify":       s.routineNotify,
		"read_skill":           s.readSkill,
		"search_docs":          s.searchDocs,
		"search_cards":         s.searchCards,
		"search_records":       s.searchRecords,
		"search_conversations": s.searchConversations,
		"list_docs":            s.listDocs,
		"read_doc":             s.readDoc,
		"write_doc":            s.writeDoc,
		"move_doc":             s.moveDoc,
		"delete_doc":           s.deleteDoc,
		"doc_history":          s.docHistory,
		"restore_doc":          s.restoreDoc,
		"list_boards":          s.listBoards,
		"list_cards":           s.listCards,
		"show_card":            s.showCard,
		"create_card":          s.createCard,
		"update_card":          s.updateCard,
		"move_card":            s.moveCard,
		"comment_card":         s.commentCard,
		"set_blocked":          s.setBlocked,
		"create_board":         s.createBoard,
		"update_board":         s.updateBoard,
		"archive_card":         s.archiveCard,
		"restore_card":         s.restoreCard,
		"app_catalog":          s.appCatalog,
		"list_apps":            s.listApps,
		"list_integrations":    s.listIntegrations,
		"list_file_sources":    s.listFileSources,
		"search_files":         s.searchFiles,
		"read_file":            s.readFile,
		"search_mail":          s.searchMail,
		"read_mail":            s.readMail,
		"list_calendar_events": s.listCalendarEvents,

		"list_computer_folders": s.computerFolderTool,
		"list_computer_files":   s.listComputerFiles,
		"read_computer_file":    s.readComputerFile,
		"write_computer_file":   s.writeComputerFile,

		"show_app":         s.showApp,
		"list_app_rows":    s.listAppRows,
		"query_app_rows":   s.queryAppRows,
		"create_app":       s.createApp,
		"update_app":       s.updateApp,
		"list_app_actions": s.listAppActions,
		"run_app_action":   s.runAppAction,

		"list_gallery_apps":    s.listGalleryApps,
		"install_gallery_app":  s.installGalleryApp,
		"list_app_templates":   s.listAppTemplates,
		"install_app_template": s.installAppTemplate,
		"duplicate_app":        s.duplicateApp,
		"list_app_effects":     s.listAppEffects,
		"list_app_releases":    s.listAppReleases,
		"publish_app":          s.publishApp,
		"show_app_roles":       s.showAppRoles,

		"list_record_collections":   s.listRecordCollections,
		"declare_record_collection": s.declareRecordCollection,
		"list_records":              s.listRecords,
		"get_record":                s.getRecord,
		"create_record":             s.createRecord,
		"update_record":             s.updateRecord,
		"delete_record":             s.deleteRecord,

		"app_guide":                 s.appGuide,
		"list_app_screens":          s.listAppScreens,
		"open_in_app":               s.openInApp,
		"run_app_command":           s.runAppCommand,
		"show_settings":             s.showSettings,
		"update_my_settings":        s.updateMySettings,
		"update_workspace_settings": s.updateWorkspaceSettings,
	}
	for _, name := range browserTools {
		s.tools[name] = s.browserTool(name)
	}
	for name, readOnly := range jobTools {
		s.tools[name] = s.jobTool(name, readOnly)
	}
	for _, d := range Definitions() {
		if s.tools[d.Name] == nil {
			panic("agenttools: tools.json defines " + d.Name + ", which has no implementation")
		}
		if !d.Class.Valid() {
			panic("agenttools: tools.json defines " + d.Name + " with no valid class")
		}
		if d.Grant != "" && !d.Grant.Valid() {
			panic("agenttools: tools.json defines " + d.Name + " with the unknown grant " + string(d.Grant))
		}
	}
	return s
}

const capabilityPurpose = "taskto agent tools: conversation"

const capabilityPrefix = "ttc1."

func (s *Service) Capability(conversation, agentConversation int64) string {
	id := strconv.FormatInt(conversation, 10)
	return capabilityPrefix + id + "." + base64.RawURLEncoding.EncodeToString(s.mac(conversation, agentConversation))
}

func (s *Service) mac(conversation, agentConversation int64) []byte {
	return s.o.Key.MAC(capabilityPurpose, fmt.Appendf(nil, "%d/%d", conversation, agentConversation))
}

func parseCapability(capability string) (int64, []byte, bool) {
	rest, ok := strings.CutPrefix(capability, capabilityPrefix)
	if !ok {
		return 0, nil, false
	}
	id, sum, ok := strings.Cut(rest, ".")
	if !ok {
		return 0, nil, false
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
		return 0, nil, false
	}
	mac, err := base64.RawURLEncoding.DecodeString(sum)
	return n, mac, err == nil
}

type Caller struct {
	Assistant        *Assistant
	Workspace        int64
	User             int64
	Token            string
	Conversation     int64
	Last             Rechecker
	ConversationRead Rechecker
	OnComputer       bool
	ComputerModel    bool
	Computer         int64
	CLI              bool
	FileToolsOff     bool
	AppControl       bool
	Chat             bool
	CLITurn          bool
	Approved         bool
	TurnAsked        []Class
	RunInputs        []int64
	Unattended       bool
}

type Rechecker interface {
	Recheck(ctx context.Context) error
}

func (c *call) last(ctx context.Context) error {
	if c.Last == nil {
		return nil
	}
	return c.Last.Recheck(ctx)
}

type call struct {
	Caller
	tool       string
	gotPrivate bool
}

var errNotFound = errors.New("not found")

type errInvalid string

func (e errInvalid) Error() string { return string(e) }

func invalidf(format string, args ...any) error { return errInvalid(fmt.Sprintf(format, args...)) }

func (s *Service) space(ctx context.Context, c *call, spaceID int64) (access.Space, error) {
	sp, err := s.reach(ctx, c, spaceID)
	if err != nil {
		return access.Space{}, err
	}
	if err := s.admitSpace(ctx, c.Caller, sp.ID); err != nil {
		return access.Space{}, err
	}
	if err := s.entered(ctx, c, sp); err != nil {
		return access.Space{}, err
	}
	return sp, nil
}

func (s *Service) reach(ctx context.Context, c *call, spaceID int64) (access.Space, error) {
	sp, err := s.o.Access.Check(ctx, c.User, spaceID)
	if errors.Is(err, access.ErrNotFound) || (err == nil && sp.WorkspaceID != c.Workspace) {
		return access.Space{}, errNotFound
	}
	if v, ok := c.Last.(childCheck); ok && sp.Generation != v.scope.Generation {
		return access.Space{}, errNotFound
	}
	return sp, err
}

func (s *Service) KeptOffComputers(ctx context.Context, c Caller, spaceID int64) error {
	_, err := s.reach(access.ForComputerTurn(ctx), &call{Caller: c}, spaceID)
	if errors.Is(err, access.ErrKeptOffComputers) {
		return s.refusal(ctx, "", err)
	}
	return nil
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, approvalsPrefix) {
		s.serveApproval(w, r)
		return
	}
	name, ok := strings.CutPrefix(r.URL.Path, "/tools/")
	t := s.tools[name]
	if !ok || t == nil {
		writeError(w, http.StatusNotFound, "unknown tool")
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "tools are called with POST")
		return
	}
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && (strings.HasPrefix(token, childPrefix) || strings.HasPrefix(token, assistantTurnPrefix)) {
		call := s.scopedTool
		if strings.HasPrefix(token, assistantTurnPrefix) {
			call = s.assistantTurnTool
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			writeError(w, http.StatusRequestEntityTooLarge, "arguments too large")
			return
		}
		out, err := call(r.Context(), token, name, body)
		if err != nil {
			s.fail(w, r, name, err)
			return
		}
		s.writeContent(w, r, name, out)
		return
	}
	if id, _, ok := parseCapability(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")); ok {
		holdCtx, stop := context.WithTimeout(r.Context(), holdWait)
		release, err := s.o.Gate.Use(holdCtx, id)
		stop()
		if err != nil {
			writeRefusal(w, &Refusal{Status: http.StatusServiceUnavailable, Message: "the conversation is changing who can use it: try again shortly"})
			return
		}
		defer release()
		r = r.WithContext(context.WithValue(r.Context(), sharingHeld{}, id))
	}
	p, err := s.Authorize(r)
	var refusal *Refusal
	if errors.As(err, &refusal) {
		writeRefusal(w, refusal)
		return
	}
	if err != nil {
		s.fail(w, r, name, err)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the arguments are over %d KiB", maxBody>>10))
		return
	}
	out, err := s.CallContent(r.Context(), Caller{Workspace: p.Workspace, User: p.User, Conversation: p.Conversation, Chat: true, ComputerModel: providers.IsComputer(r.Header.Get(ModelProviderHeader)), RunInputs: runInputs(r.Header.Get(RunInputsHeader))}, name, body)
	if err != nil {
		s.fail(w, r, name, err)
		return
	}
	s.writeContent(w, r, name, out)
}

func (s *Service) writeContent(w http.ResponseWriter, r *http.Request, name string, out Content) {
	if out.Image != nil {
		reply, err := json.Marshal(out.Reply())
		if err != nil {
			s.fail(w, r, name, err)
			return
		}
		w.Header().Set("Content-Type", ImageReplyType)
		_, _ = w.Write(reply)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(out.JSON)
}

const (
	RunInputsHeader     = "X-Taskto-Run-Inputs"
	ModelProviderHeader = "X-Taskto-Provider"
	maxRunInputs        = 16
)

func runInputs(header string) []int64 {
	var ids []int64
	for part := range strings.SplitSeq(header, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || id <= 0 || len(ids) == maxRunInputs {
			return nil
		}
		ids = append(ids, id)
	}
	return ids
}

func (s *Service) Authorize(r *http.Request) (conversations.Principal, error) {
	const noCapability = "no valid capability for this conversation: send it a new message"
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, mac, ok := parseCapability(token)
	if !bearer || !ok {
		return conversations.Principal{}, &Refusal{Status: http.StatusUnauthorized, Message: noCapability}
	}
	p, err := conversations.PrincipalOf(r.Context(), s.o.DB, id)
	if errors.Is(err, conversations.ErrShared) {
		return conversations.Principal{}, &Refusal{Status: http.StatusForbidden, Code: apierr.CodeConversationSharedTools, Message: err.Error()}
	}
	if errors.Is(err, conversations.ErrInactive) {
		return conversations.Principal{}, &Refusal{Status: http.StatusForbidden, Message: err.Error()}
	}
	if err != nil {
		return conversations.Principal{}, err
	}
	if !hmac.Equal(mac, s.mac(p.Conversation, p.AgentConversation)) {
		return conversations.Principal{}, &Refusal{Status: http.StatusUnauthorized, Message: noCapability}
	}
	return p, nil
}

const (
	MaxArgs  = maxBody
	holdWait = 20 * time.Second
)

func (s *Service) Call(ctx context.Context, c Caller, name string, args json.RawMessage) (json.RawMessage, error) {
	content, err := s.CallContent(ctx, c, name, args)
	return content.JSON, err
}

func (s *Service) CallContent(ctx context.Context, c Caller, name string, args json.RawMessage) (Content, error) {
	if c.FileToolsOff && IsFileTool(name) {
		return Content{}, fileToolsOffRefusal
	}
	if c.Unattended && !UnattendedMayUse(name) {
		return Content{}, unattendedToolRefusal
	}
	class, needsApproval, err := s.admitTool(ctx, c, name)
	if err == nil {
		err = s.admitFromAccountChat(ctx, c, name)
	}
	if err != nil {
		return Content{}, s.refusal(ctx, name, err)
	}
	if !needsApproval {
		if err := s.admitAccountCall(ctx, c, name); err != nil {
			return Content{}, s.refusal(ctx, name, err)
		}
		return s.dispatch(ctx, c, name, args)
	}
	granted, err := s.askOwner(ctx, &c, name, class, args)
	if err != nil {
		return Content{}, s.refusal(ctx, name, err)
	}
	return s.dispatchGranted(ctx, c, name, args, granted)
}

func (s *Service) dispatch(ctx context.Context, c Caller, name string, args json.RawMessage) (Content, error) {
	return s.dispatchGranted(ctx, c, name, args, nil)
}

func (s *Service) dispatchGranted(ctx context.Context, c Caller, name string, args json.RawMessage, granted Rechecker) (Content, error) {
	ctx, uses := integrations.DeferFileCounts(ctx)
	content, err := s.dispatchChecked(ctx, c, name, args, granted)
	if err != nil {
		return Content{}, err
	}
	uses.Commit()
	return content, nil
}

func (s *Service) dispatchChecked(ctx context.Context, c Caller, name string, args json.RawMessage, granted Rechecker) (Content, error) {
	if policy := ownerOnlyPolicyOf(name, args); policy != nil && c.Conversation != 0 && c.Assistant == nil {
		return s.callOwnerOnly(ctx, c, name, args, policy, granted)
	}
	content, err := s.callContent(ctx, c, name, args)
	if err != nil {
		return Content{}, err
	}
	if err := recheck(ctx, granted); err != nil {
		return Content{}, s.refusal(ctx, name, err)
	}
	return content, nil
}

var fileToolsOffRefusal = &Refusal{Status: http.StatusForbidden, Code: apierr.CodeTokenFileToolsOff,
	Message: "this access token can't use the cloud file tools: its owner turned them off in Settings → Access tokens"}

var unattendedToolRefusal = &Refusal{Status: http.StatusForbidden, Code: apierr.CodeAgentToolDenied,
	Message: "a coding agent that works without its owner can't use the owner's browser or the workspace's connectors", Params: apierr.Params{"class": string(ClassBrowser)}}

func UnattendedMayUse(name string) bool {
	class, known := ClassOf(SurfaceAgent, name)
	return known && class != ClassBrowser && !strings.HasPrefix(name, ConnectorPrefix)
}

func IsFileTool(name string) bool {
	return name == "list_file_sources" || conversations.IsFileSourceTool(name)
}

func recheck(ctx context.Context, granted Rechecker) error {
	if granted == nil {
		return nil
	}
	return granted.Recheck(ctx)
}

func (s *Service) callContent(ctx context.Context, c Caller, name string, args json.RawMessage) (Content, error) {
	t := s.tools[name]
	var grant Rechecker
	if c.Token != "" && c.Conversation == 0 && !c.OnComputer && c.ConversationRead != nil {
		switch name {
		case "list_conversations":
			t, grant = s.listConversations, c.ConversationRead
		case "read_conversation":
			t, grant = s.readConversation, c.ConversationRead
		case "search_conversations":
			t, grant = s.findConversations, c.ConversationRead
		}
	}
	if a := c.Assistant; a != nil {
		if a.User != c.User || a.Token.WorkspaceID != c.Workspace || !a.Allows(name) {
			return Content{}, &Refusal{Status: http.StatusForbidden, Message: "assistant scope refused"}
		}
		if err := s.limitAssistant(a, name); err != nil {
			return Content{}, err
		}
		grant, c.Last = a, a
		switch name {
		case "list_routines", "propose_routine", "update_routine", "pause_routine":
			if s.o.Routines == nil {
				return Content{}, &Refusal{Status: http.StatusServiceUnavailable, Message: "routines unavailable"}
			}
		case "activate_routine", "run_routine", "delete_routine":
			t = s.requestRoutineAction(name)
		case "open_conversation", "open_conversations", "conversation_request", "send_message", "stop_conversation", "wait_conversation", "wait_conversations", "rename_conversation", "conclude_conversation", "read_question", "answer_question", "list_cli_accounts", "switch_cli_account":
			t = s.assistantAction(name)
		case "list_shared_conversations":
			t = s.listSharedConversations
		case "read_shared_conversation":
			t = s.readSharedConversation
		case "list_waiting_prompts":
			t = s.listWaitingPrompts
		case "read_server_load":
			t = s.readServerLoad
		}
	}
	if t == nil {
		return Content{}, &Refusal{Status: http.StatusNotFound, Message: "unknown tool"}
	}
	if c.OnComputer || c.ComputerModel {
		ctx = access.ForComputerTurn(ctx)
	}
	k := &call{Caller: c, tool: name}
	if err := k.last(ctx); err != nil {
		return Content{}, s.refusal(ctx, name, err)
	}
	if grant != nil {
		if err := grant.Recheck(ctx); err != nil {
			return Content{}, s.refusal(ctx, name, err)
		}
	}
	s.countCall(ctx, c, name)
	res, err := t(ctx, k, args)
	if err == nil && grant != nil {
		err = grant.Recheck(ctx)
	}
	if err != nil {
		return Content{}, s.refusal(ctx, name, err)
	}
	if k.gotPrivate {
		if err := s.notePrivateRead(ctx, k); err != nil {
			return Content{}, s.refusal(ctx, name, err)
		}
	}
	if img, ok := res.(*Image); ok {
		return Content{JSON: img.Meta, Image: img}, nil
	}
	out, err := encode(res)
	if err != nil {
		return Content{}, s.refusal(ctx, name, err)
	}
	if len(out) > MaxResult {
		return Content{}, &Refusal{Status: http.StatusRequestEntityTooLarge, Message: fmt.Sprintf("the result is over %d KiB: ask for less", MaxResult>>10)}
	}
	return Content{JSON: out}, nil
}

func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

type Refusal struct {
	Status  int
	Message string
	Code    apierr.Code
	Params  apierr.Params
}

func (r *Refusal) Error() string { return r.Message }

func (s *Service) refusal(ctx context.Context, name string, err error) error {
	var invalid errInvalid
	var refused *Refusal
	var coded *apierr.Error
	switch {
	case errors.As(err, &refused):
		return refused
	case errors.As(err, &invalid), errors.Is(err, boards.ErrInvalid), errors.Is(err, knowledge.ErrInvalid), errors.Is(err, search.ErrInvalid),
		errors.Is(err, apps.ErrInvalid):
		return &Refusal{Status: http.StatusBadRequest, Message: err.Error()}
	case errors.Is(err, errNotFound), errors.Is(err, boards.ErrNotFound), errors.Is(err, access.ErrNotFound), errors.Is(err, apps.ErrNotFound):
		return &Refusal{Status: http.StatusNotFound, Message: errNotFound.Error()}
	case errors.Is(err, knowledge.ErrNotFound):
		return &Refusal{Status: http.StatusNotFound, Message: err.Error()}
	case errors.Is(err, boards.ErrReadOnly), errors.Is(err, boards.ErrBoardArchived), errors.Is(err, knowledge.ErrReadOnly), errors.Is(err, apps.ErrReadOnly),
		errors.Is(err, apps.ErrForbidden):
		return &Refusal{Status: http.StatusForbidden, Message: err.Error()}
	case errors.Is(err, boards.ErrStale), errors.Is(err, knowledge.ErrConflict), errors.Is(err, apps.ErrStale), errors.Is(err, apps.ErrFull),
		errors.Is(err, apps.ErrOffline), errors.Is(err, apps.ErrNotPublished), errors.Is(err, apps.ErrOperationReused),
		errors.Is(err, apps.ErrMigration), errors.Is(err, apps.ErrNothingToPublish):
		return &Refusal{Status: http.StatusConflict, Message: err.Error()}
	case errors.Is(err, apps.ErrReleaseOutdated):
		return &Refusal{Status: http.StatusConflict, Message: "the app's live release is not expected_release: nothing was done; call list_app_actions again and decide again"}
	case errors.Is(err, apps.ErrConflict):
		return &Refusal{Status: http.StatusConflict, Message: err.Error() + ": read the record again (query_app_rows) and decide again"}
	case apps.IsRateLimited(err):
		seconds, _ := apps.RetryAfter(err)
		unit := "seconds"
		if seconds == 1 {
			unit = "second"
		}
		return &Refusal{Status: http.StatusTooManyRequests, Message: fmt.Sprintf("too many actions run with access tokens just now: try again in %d %s", seconds, unit)}
	case instanceFull(err) != nil:
		coded = instanceFull(err).API()
		return &Refusal{Status: coded.Status, Message: coded.Msg, Code: coded.Code, Params: coded.Params}
	case errors.As(err, &coded):
		return &Refusal{Status: coded.Status, Message: coded.Msg, Code: coded.Code, Params: coded.Params}
	case errors.Is(err, knowledge.ErrTooLarge), errors.Is(err, knowledge.ErrRepoFull):
		return &Refusal{Status: http.StatusRequestEntityTooLarge, Message: err.Error()}
	case errors.Is(err, quota.ErrExceeded):
		return &Refusal{Status: http.StatusInsufficientStorage, Message: err.Error()}
	case errors.Is(err, quota.ErrUnavailable):
		return &Refusal{Status: http.StatusServiceUnavailable, Message: "the storage in use can't be measured right now; try again in a moment"}
	case errors.Is(err, knowledge.ErrNotKept):
		return &Refusal{Status: http.StatusGone, Message: err.Error()}
	default:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.ErrorContext(ctx, "agent tools: call failed", "tool", name, "err", err)
		return &Refusal{Status: http.StatusInternalServerError, Message: "internal error"}
	}
}

func instanceFull(err error) *instancelimits.FullError {
	full, _ := instancelimits.AsFull(err)
	return full
}

func (s *Service) fail(w http.ResponseWriter, r *http.Request, name string, err error) {
	var refused *Refusal
	if !errors.As(err, &refused) {
		err = s.refusal(r.Context(), name, err)
		if !errors.As(err, &refused) {
			return
		}
	}
	writeRefusal(w, refused)
}

func writeRefusal(w http.ResponseWriter, r *Refusal) {
	if r.Code == "" {
		writeError(w, r.Status, r.Message)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(r.Status)
	body := map[string]any{"error": r.Message, "code": r.Code}
	if len(r.Params) > 0 {
		body["params"] = r.Params
	}
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func decode(raw json.RawMessage, v any) error {
	if len(strings.TrimSpace(string(raw))) == 0 {
		raw = json.RawMessage("{}")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return invalidf("invalid arguments: %v", err)
	}
	if dec.More() {
		return errInvalid("invalid arguments: one JSON object expected")
	}
	return nil
}

func fitting(total int, build func(n int) any) (int, any, error) {
	return fittingWithin(MaxResult, total, build)
}

func fittingWithin(limit, total int, build func(n int) any) (int, any, error) {
	size := func(n int) (int, error) {
		b, err := json.Marshal(build(n))
		return len(b), err
	}
	lo, hi := 0, total
	if n, err := size(hi); err != nil || n <= limit {
		return hi, build(hi), err
	}
	for lo < hi-1 {
		mid := (lo + hi) / 2
		n, err := size(mid)
		if err != nil {
			return 0, nil, err
		}
		if n <= limit {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo, build(lo), nil
}

func cut(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n], true
}

func (s *Service) requestSecret(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var prompt vault.Prompt
	if c.Token != "" || c.OnComputer || c.Conversation <= 0 || decode(args, &prompt) != nil || !s.Requests.Ask(ctx, s.o.DB, c.Workspace, c.User, c.Conversation, prompt) {
		return nil, errInvalid("key not saved")
	}
	return vault.Saved{Name: prompt.Name}, nil
}

func (s *Service) remindMe(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	svc := s.conversations.Load()
	var req conversations.Reminder
	if svc == nil || c.Conversation <= 0 || c.Token != "" || c.OnComputer || c.Assistant != nil || decode(args, &req) != nil {
		return nil, errInvalid("reminder unavailable")
	}
	if err := c.last(ctx); err != nil {
		return nil, err
	}
	result, err := svc.RemindOwner(ctx, c.Workspace, c.User, c.Conversation, req.At)
	if err != nil {
		return nil, errInvalid("could not schedule a reminder here, check the future date and UTC offset")
	}
	return result, nil
}
