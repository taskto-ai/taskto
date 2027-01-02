package conversations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/credscan"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/ratelimit"
)

func (s *Service) Routes(mux *http.ServeMux, a *auth.Service) {
	s.assistantAccounts.Store(a)
	s.language = a.Language
	s.userLanguage = func(ctx context.Context, user int64) string {
		locale, err := a.UserLocale(ctx, user)
		if err != nil {
			slog.WarnContext(ctx, "conversations: reading the user's language for a server-started turn", "user", user, "err", err)
			return ""
		}
		return locale
	}
	s.userToday = a.Today
	s.watchSession = a.WatchSession
	s.assistantCLIs.ready(a)
	member := func(h http.HandlerFunc) http.Handler { return a.RequireMember(h) }
	const base = "/api/workspaces/{workspace}/conversations"

	mux.Handle("POST /api/workspaces/{workspace}/assistant-requests/{request}", member(s.assistantDecision(a)))
	mux.Handle("GET /api/workspaces/{workspace}/chat-preferences", member(s.handleChatPreferences))
	mux.Handle("PUT /api/workspaces/{workspace}/chat-preferences", member(s.saveChatPreferences(a)))
	mux.Handle("GET "+base, member(s.handleList))
	mux.Handle("GET "+base+"/trash", member(s.handleTrashList))
	mux.Handle("POST "+base+"/{conversation}/trash", member(s.handleTrash))
	mux.Handle("POST "+base+"/{conversation}/restore", member(s.handleRestore))
	mux.Handle("GET "+base+"/recent", member(s.handleRecent))
	mux.Handle("POST "+base+"/search-shared", member(s.sharedSearch(a)))
	mux.Handle("POST "+base, member(s.handleCreate))
	mux.Handle("GET "+base+"/{conversation}", member(s.handleGet))
	mux.Handle("PATCH "+base+"/{conversation}", member(s.handleUpdate))
	mux.Handle("POST "+base+"/{conversation}/messages", member(s.handleSend))
	const suggestions = base + "/{conversation}/suggestions"
	mux.Handle("GET "+suggestions, member(s.suggestions))
	mux.Handle("POST "+suggestions, member(s.suggestions))
	mux.Handle("DELETE "+suggestions+"/{suggestion}", member(s.decideSuggestion(a)))
	mux.Handle("POST "+suggestions+"/{suggestion}/send", member(s.decideSuggestion(a)))
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		mux.Handle(method+" "+base+"/{conversation}/reminder", member(s.handleReminder))
	}
	mux.Handle("PUT "+base+"/{conversation}/account-tools", member(s.handleAccountTools))
	mux.Handle("PUT "+base+"/{conversation}/completion", member(s.handleCompletion))
	mux.Handle("POST "+base+"/{conversation}/copy", member(s.handleCopy))
	mux.Handle("POST "+base+"/{conversation}/notes", member(s.handleNote))
	mux.Handle("POST "+base+"/{conversation}/children/answer", member(s.handleChildQuestion("answer")))
	mux.Handle("POST "+base+"/{conversation}/children/stop", member(s.handleChildQuestion("stop")))
	mux.Handle("POST "+base+"/{conversation}/children/withdraw-account", member(s.withdrawChildAccount(a)))
	mux.Handle("GET "+base+"/child-accounts", member(s.handleChildAccounts))
	mux.Handle("GET "+base+"/{conversation}/children", member(s.handleChildren))
	mux.Handle("GET "+base+"/{conversation}/file-reads", member(s.handleFileReads))
	mux.Handle("GET "+base+"/{conversation}/messages", member(s.handleMessages))
	mux.Handle("GET "+base+"/{conversation}/submissions/{submission}/reply", member(s.handleSubmissionReply))
	mux.Handle("GET "+base+"/{conversation}/model", member(s.handleModel))
	mux.Handle("PUT "+base+"/{conversation}/model", member(s.handleSetModel))
	mux.Handle("GET "+base+"/{conversation}/continue-models", member(s.handleContinueModels))
	mux.Handle("GET "+base+"/{conversation}/limit-wait", member(s.handleLimitWait))
	mux.Handle("DELETE "+base+"/{conversation}/limit-wait", member(s.handleLimitWait))
	mux.Handle("POST "+base+"/{conversation}/continue", member(s.handleContinue))
	mux.Handle("POST "+base+"/{conversation}/stop", member(s.handleStop))
	mux.Handle("GET "+base+"/{conversation}/entries", member(s.handleEntries))
	mux.Handle("GET "+base+"/{conversation}/events", member(s.handleEvents))
	mux.Handle("POST "+base+"/{conversation}/foreground", member(s.handleForeground))
	mux.Handle("GET "+base+"/{conversation}/cli-permissions", member(s.handleQuestions))
	mux.Handle("POST "+base+"/{conversation}/cli-permissions/{id}", member(s.handleAnswer))
	mux.Handle("GET "+base+"/{conversation}/members", member(s.handleMembers))
	mux.Handle("GET "+base+"/{conversation}/share-availability", member(s.handleShareAvailability))
	mux.Handle("POST "+base+"/{conversation}/held-parts", member(s.handleHeldParts))
	mux.Handle("PUT "+base+"/{conversation}/members/{user}", member(s.handleShare))
	mux.Handle("DELETE "+base+"/{conversation}/members/{user}", member(s.handleUnshare))
}

const (
	maxBody         = 64 << 10
	maxTitleLen     = 200
	maxRequestIDLen = 128
	maxRefLen       = 256
	pageEntries     = 50
	maxPageEntries  = 100
	abortTimeout    = 30 * time.Second
)

func caller(r *http.Request) (user, workspace int64) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	return u.ID, m.WorkspaceID
}

func (s *Service) conversationInPath(w http.ResponseWriter, r *http.Request) (Conversation, bool) {
	id, err := strconv.ParseInt(r.PathValue("conversation"), 10, 64)
	if err != nil {
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
		return Conversation{}, false
	}
	user, workspace := caller(r)
	c, err := s.reach(r.Context(), workspace, user, id)
	if errors.Is(err, errNotFound) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
		return Conversation{}, false
	}
	if err != nil {
		serverError(w, r, err)
		return Conversation{}, false
	}
	return c, true
}

func (s *Service) ownedInPath(w http.ResponseWriter, r *http.Request) (Conversation, bool) {
	c, ok := s.conversationInPath(w, r)
	if ok && c.Role != RoleOwner {
		apierr.Write(w, http.StatusForbidden, apierr.CodeConversationReadOnly, "this conversation is shared with you to read: only its owner can change it")
		return Conversation{}, false
	}
	return c, ok
}

func (s *Service) writable(w http.ResponseWriter, r *http.Request) (Conversation, bool) {
	c, ok := s.ownedInPath(w, r)
	if ok && c.ArchivedAt != nil {
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationArchived, "the conversation is archived: unarchive it first")
		return Conversation{}, false
	}
	return c, ok
}

func (s *Service) postableInPath(w http.ResponseWriter, r *http.Request) (Conversation, bool) {
	c, ok := s.conversationInPath(w, r)
	if ok && c.Role != RoleOwner && c.Role != RoleParticipant {
		apierr.Write(w, http.StatusForbidden, apierr.CodeConversationReadOnly, "this conversation is shared with you to read: only its owner and the people it lets post can write in it")
		return Conversation{}, false
	}
	return c, ok
}

func (s *Service) postable(w http.ResponseWriter, r *http.Request) (Conversation, bool) {
	c, ok := s.postableInPath(w, r)
	if ok && c.ArchivedAt != nil {
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationArchived, "the conversation is archived: unarchive it first")
		return Conversation{}, false
	}
	return c, ok
}

func (s *Service) stillPostable(w http.ResponseWriter, r *http.Request) bool {
	_, ok := s.postable(w, r)
	return ok
}

func (s *Service) stillReadable(w http.ResponseWriter, r *http.Request, c Conversation) bool {
	switch err := s.stillSame(r.Context(), c); {
	case errors.Is(err, errNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
		return false
	case err != nil:
		serverError(w, r, err)
		return false
	}
	return true
}

func (s *Service) stillWritable(w http.ResponseWriter, r *http.Request) bool {
	_, ok := s.writable(w, r)
	return ok
}

func (s *Service) runtime(w http.ResponseWriter, r *http.Request) (Runtime, bool) {
	if s.agent == nil {
		apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeAgentOff, "the agent runtime is off: start the server with -agent")
		return nil, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.readyWait)
	defer cancel()
	rt, err := s.agent(ctx)
	if err != nil {
		if r.Context().Err() == nil {
			slog.WarnContext(r.Context(), "conversations: the agent runtime did not become ready", "path", r.URL.Path, "err", err)
			unavailable(w)
		}
		return nil, false
	}
	return rt, true
}

func unavailable(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeAgentNotReady, "the agent runtime isn't ready: try again shortly")
}

func notReady(w http.ResponseWriter, r *http.Request, why string, err error, ids ...any) {
	if r.Context().Err() == nil {
		slog.WarnContext(r.Context(), "conversations: "+why, append(ids, "path", r.URL.Path, "err", err)...)
	}
	unavailable(w)
}

func conversationError(w http.ResponseWriter, r *http.Request, c Conversation, err error) {
	var se *agentrt.StatusError
	if errors.As(err, &se) && se.Code == http.StatusNotFound && r.Context().Err() == nil {
		slog.ErrorContext(r.Context(), "conversations: the agent runtime doesn't have a recorded conversation; see taskto conversations check",
			"conversation", c.ID, "agent_conversation", c.agentID, "workspace", c.WorkspaceID)
		apierr.Write(w, http.StatusGone, apierr.CodeConversationLost, "the agent runtime no longer has this conversation's content")
		return
	}
	if refusal := unreadableRefusal(err); refusal != nil && r.Context().Err() == nil {
		slog.ErrorContext(r.Context(), "conversations: a conversation's history can't be read", "conversation", c.ID, "err", err)
		apierr.WriteError(w, refusal)
		return
	}
	agentError(w, r, err)
}

func agentError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	var se *agentrt.StatusError
	switch {
	case errors.As(err, &se) && (se.Code == http.StatusBadRequest || se.Code == http.StatusConflict):
		code, known := agentRefusals[se.Reason]
		if !known {
			code = apierr.CodeBadRequest
		}
		apierr.Write(w, se.Code, code, se.Message)
	case errors.As(err, &se) && se.Code == http.StatusServiceUnavailable:
		slog.WarnContext(r.Context(), "conversations: the agent runtime refused a request for now", "path", r.URL.Path, "reason", se.Reason, "err", err)
		unavailable(w)
	case errors.As(err, &se):
		serverError(w, r, err)
	default:
		slog.WarnContext(r.Context(), "conversations: agent runtime unreachable", "path", r.URL.Path, "err", err)
		unavailable(w)
	}
}

var agentRefusals = map[string]apierr.Code{
	"unknown_model": apierr.CodeModelUnknown,
	"no_model":      apierr.CodeConversationNoModel,
	"busy":          apierr.CodeConversationBusy,
	"moved":         apierr.CodeConversationMoved,
	"model_changed": apierr.CodeConversationBusy,
	"queued":        apierr.CodeConversationQueued,
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	archived := false
	switch r.URL.Query().Get("archived") {
	case "", "false":
	case "true":
		archived = true
	default:
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `archived must be "true" or "false"`)
		return
	}
	shared := false
	switch r.URL.Query().Get("shared") {
	case "", "false":
	case "true":
		shared = true
	default:
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `shared must be "true" or "false"`)
		return
	}
	user, workspace := caller(r)
	list, err := s.list(r.Context(), workspace, user, archived, shared)
	if err != nil {
		serverError(w, r, err)
		return
	}
	items, err := s.listItems(r.Context(), workspace, user, list, archived, shared)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]ConversationListItem{"conversations": items})
}

type RecentConversations struct {
	Conversations []Conversation `json:"conversations" apitypes:"nonnull"`
}

func (s *Service) handleRecent(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	rows, err := s.Recent(r.Context(), workspace, user, 3)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, RecentConversations{Conversations: rows})
}

type AccountSelector interface {
	CanSelect(context.Context, Principal, string, string, string) (bool, error)
	AdmitTurn(context.Context, Principal, string, string, string) error
	CheckTurn(context.Context, Principal, string, string, string) error
	LastAccount(context.Context, Principal, string) string
}

func (s *Service) SetAccountSelector(accounts AccountSelector) { s.accounts = accounts }

type modelRef struct {
	Account     string `json:"account,omitempty"`
	LastAccount string `json:"last_account,omitempty"`
	Provider    string `json:"provider"`
	ModelID     string `json:"model_id"`

	AcceptComputer bool `json:"accept_computer,omitempty"`
}

func (s *Service) userModel(w http.ResponseWriter, r *http.Request, m modelRef) (agentrt.ModelRef, bool) {
	if m.Provider == "" || m.ModelID == "" || len(m.Provider) > maxRefLen || len(m.ModelID) > maxRefLen {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "model must be {provider, model_id}")
		return agentrt.ModelRef{}, false
	}
	user, workspace := caller(r)
	if err := s.usableModel(r.Context(), user, workspace, m.Provider, m.ModelID); err != nil {
		writeModelRefusal(w, r, err)
		return agentrt.ModelRef{}, false
	}
	if m.Account != "" {
		var allowed bool
		var err error
		if s.accounts != nil && len(m.Account) <= 64 {
			allowed, err = s.accounts.CanSelect(r.Context(), Principal{Workspace: workspace, User: user}, m.Provider, m.ModelID, m.Account)
		}
		if err != nil {
			writeModelRefusal(w, r, err)
			return agentrt.ModelRef{}, false
		}
		if !allowed {
			apierr.Write(w, http.StatusConflict, apierr.CodeModelUnavailable, "that account is unavailable")
			return agentrt.ModelRef{}, false
		}
	}
	chosen := agentrt.ModelRef{Provider: m.Provider, ModelID: m.ModelID, Account: m.Account}
	if err := s.admitTurnModel(r.Context(), Principal{Workspace: workspace, User: user}, chosen); err != nil {
		writeModelRefusal(w, r, err)
		return agentrt.ModelRef{}, false
	}
	return chosen, true
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	if c, ok := s.conversationInPath(w, r); ok {
		var err error
		c.Agent, err = s.AgentForOwner(r.Context(), c.viewer, c)
		if err != nil {
			serverError(w, r, err)
			return
		}
		detail := s.detail(r.Context(), c)
		if s.stillReadable(w, r, c) {
			writeJSON(w, http.StatusOK, detail)
		}
	}
}

func validEffort(v string) bool {
	return v == "low" || v == "medium" || v == "high" || v == "default"
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request) {
	c, ok := s.ownedInPath(w, r)
	if !ok {
		return
	}
	var req struct {
		Title          *string `json:"title"`
		Archived       *bool   `json:"archived"`
		CLIPermissions *string `json:"cli_permissions"`
		Effort         *string `json:"effort"`
	}
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	if req.Title == nil && req.Archived == nil && req.CLIPermissions == nil && req.Effort == nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "nothing to change: send title, archived, cli_permissions or effort")
		return
	}
	if e := req.Effort; e != nil && !validEffort(*e) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `effort must be "low", "medium", "high" or "default"`)
		return
	}
	if p := req.CLIPermissions; p != nil && *p != "ask" && *p != "allow_all" {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `cli_permissions must be "ask" or "allow_all"`)
		return
	}
	if req.Title != nil {
		title, ok := validTitle(w, *req.Title)
		if !ok {
			return
		}
		req.Title = &title
	}
	user, workspace := caller(r)
	if p := req.CLIPermissions; p != nil && *p == "allow_all" && !s.allowAllAdmitted(w, r, workspace) {
		return
	}
	if p := req.CLIPermissions; p != nil && *p == "allow_all" && (s.childBusy(w, r, c) || s.refuseAssistantAllowAll(w, r, c.ID)) {
		return
	}
	if req.Title != nil {
		release, ok := s.useSharing(w, r, c.ID)
		if !ok {
			return
		}
		defer release()
		if !s.admitCitation(w, r, c, workspace, user, *req.Title) {
			return
		}
	}
	if req.Archived != nil && *req.Archived {
		unlock, ok := s.lock(r.Context(), c.ID)
		if !ok {
			return
		}
		defer unlock()
	}
	c, err := s.update(r.Context(), workspace, user, c.ID, req.Title, req.Archived, req.CLIPermissions, req.Effort)
	if errors.Is(err, errAccountToolsAsk) {
		apierr.WriteError(w, errAccountToolsAsk)
		return
	}
	if errors.Is(err, errNotFound) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
		return
	}
	if errors.Is(err, ErrRoutineAsksOnly) {
		apierr.WriteError(w, ErrRoutineAsksOnly)
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Service) allowAllAdmitted(w http.ResponseWriter, r *http.Request, workspace int64) bool {
	if s.policy == nil {
		serverError(w, r, agentpolicy.ErrNoPolicy)
		return false
	}
	d, err := s.policy.Admit(r.Context(), agentpolicy.Request{Workspace: workspace, Kind: agentpolicy.KindAllowAll})
	if err != nil {
		serverError(w, r, err)
		return false
	}
	if !d.Allowed {
		user, _ := caller(r)
		agentpolicy.Refused(r.Context(), s.policy, workspace, user, d.Reason)
		apierr.Write(w, http.StatusForbidden, apierr.CodeAgentAllowAllDenied, "this workspace's agent policy doesn't let anyone allow everything in a conversation")
		return false
	}
	return true
}

var whenBusy = map[string]string{"": "", "follow_up": "followUp", "steer": "steer"}

type sendCreatedKey struct{}

type sendCreated struct{ created bool }

func (s *Service) SendOwned(w http.ResponseWriter, r *http.Request, conversation int64, content, requestID string) bool {
	r.SetPathValue("conversation", strconv.FormatInt(conversation, 10))
	c, ok := s.conversationInPath(w, r)
	if !ok {
		return false
	}
	if c.Role != RoleOwner {
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
		return false
	}
	body, err := json.Marshal(struct {
		Content   string `json:"content"`
		RequestID string `json:"request_id,omitempty"`
	}{Content: content, RequestID: requestID})
	if err != nil {
		serverError(w, r, err)
		return false
	}
	outcome := &sendCreated{}
	r = r.WithContext(context.WithValue(r.Context(), sendCreatedKey{}, outcome))
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.handleSend(w, r)
	return outcome.created
}

type messageRequest struct {
	Content       string    `json:"content"`
	WhenBusy      string    `json:"when_busy"`
	Delegate      bool      `json:"delegate"`
	RequestID     string    `json:"request_id"`
	BrowserLocale string    `json:"browser_locale"`
	Attachments   []FileRef `json:"attachments"`
	Private       bool      `json:"private"`
	CodingAccount string    `json:"coding_account"`
	Plain         bool      `json:"plain"`
}

func (s *Service) handleSend(w http.ResponseWriter, r *http.Request) {
	c, ok := s.postable(w, r)
	if !ok || s.childBusy(w, r, c) {
		return
	}
	var req messageRequest
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	if probe := probeFrom(r.Context()); probe != nil && probe.plain {
		req.Plain = true
	}
	s.sendMessage(w, r, c, req, nil)
}

func (s *Service) sendMessage(w http.ResponseWriter, r *http.Request, c Conversation, req messageRequest, suggestion *suggestedSend) {
	if suggestion != nil && s.childBusy(w, r, c) {
		return
	}
	if !auth.ValidLocale(req.BrowserLocale) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `browser_locale must be a BCP 47 tag such as "pt-BR", or ""`)
		return
	}
	text := strings.TrimSpace(req.Content)
	afterAgent := strings.TrimPrefix(text, leadingAgent.FindString(text))
	if strings.HasPrefix(strings.TrimSpace(afterAgent), "//") {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "use the notes endpoint for a note")
		return
	}
	if text == "" && len(req.Attachments) == 0 {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "content must not be empty")
		return
	}
	if credscan.Likely(req.Content) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeCredentialInMessage, "the message holds what looks like a credential: save it as a personal key instead")
		return
	}
	busy, known := whenBusy[req.WhenBusy]
	if !known {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `when_busy must be "follow_up" or "steer"`)
		return
	}
	if len(req.RequestID) > maxRequestIDLen || !printableASCII(req.RequestID) || reservedRequestID(req.RequestID) && probeFrom(r.Context()) == nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "request_id must be up to 128 printable ASCII characters")
		return
	}
	requestID := req.RequestID
	mentionText := req.Content
	if suggestion != nil {
		requestID = fmt.Sprintf("suggestion:%d", suggestion.ID)
	}
	if suggestion != nil || req.Plain {
		mentionText = ""
	}
	if req.Plain && (req.Delegate || req.CodingAccount != "") {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "a plain message can't delegate or choose a coding account")
		return
	}
	choice, ok := s.accountChoice(w, r, req)
	if !ok {
		return
	}
	if req.Delegate {
		if requestID == "" || len(requestID) > maxRequestIDLen-len(delegateRequestPrefix) {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "a delegated message needs a request_id of up to 119 printable ASCII characters")
			return
		}
		requestID = delegateRequestPrefix + requestID
		busy = "reject"
	}
	user, workspace := caller(r)
	if _, ok := agentMention(req.Content); ok && c.Role == RoleParticipant {
		apierr.Write(w, http.StatusForbidden, apierr.CodeConversationReadOnly, "only the conversation's owner can switch its model")
		return
	}
	var switchTo *agentrt.ModelRef
	var reply SendReply
	if mention, ok := agentMention(mentionText); ok {
		model, ok := s.userModel(w, r, mention)
		if !ok {
			return
		}
		switchTo = &model
		reply.Model = &mention
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	if switchTo == nil {
		s.awaitModel(r.Context(), c.ID)
	}
	if c.Role == RoleOwner {
		if err := s.settleTools(r.Context(), rt, c); err != nil {
			conversationError(w, r, c, err)
			return
		}
	}
	releaseSharing, ok := s.useSharing(w, r, c.ID)
	if !ok {
		return
	}
	defer releaseSharing()
	if c, ok = s.postable(w, r); !ok {
		return
	}
	var reservation ratelimit.Reservation
	maybeSent := false
	if c.Role == RoleParticipant {
		var ok bool
		var wait time.Duration
		if reservation, ok, wait = s.postLimiter.Reserve(fmt.Sprintf("%d:%d:%d", c.ID, c.agentID, user)); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			apierr.Write(w, http.StatusTooManyRequests, apierr.CodeConversationRateLimited, "too many messages in this conversation: try again later")
			return
		}
		defer func() {
			if !maybeSent {
				reservation.Give()
			}
		}()
	}
	others, err := s.hasOtherPeople(r.Context(), c.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if s.refuseFiles(w, r, c, user, others, req.Attachments) {
		return
	}
	cited := false
	if c.Role == RoleOwner {
		if cited, err = s.citesPrivateFiles(r.Context(), workspace, user, req.Content); err != nil {
			serverError(w, r, err)
			return
		}
	}
	if (cited || req.Private) && others {
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationFilesShared, "a personal file can't be cited in a conversation that other people can read")
		return
	}
	if err := s.markHasMessages(r.Context(), c.ID, c.agentID); err != nil {
		serverError(w, r, err)
		return
	}
	content := req.Content
	var data json.RawMessage
	var skipped []LinkSkip
	var getsOwnerOnly bool
	switch {
	case suggestion != nil:
		data, err = json.Marshal(inputData{V: 1, Author: user, SuggestedBy: suggestion.Author, Suggestion: suggestion.ID})
	case req.Plain:
		data, err = json.Marshal(inputData{V: 1, Author: user, Plain: true})
	default:
		content, data, skipped, getsOwnerOnly, err = s.messageWithLinks(r.Context(), workspace, user, c.ID, req.Content)
	}
	if errors.Is(err, errAccountLink) {
		apierr.WriteError(w, errAccountLink)
		return
	}
	if err != nil {
		apierr.Write(w, http.StatusInternalServerError, apierr.CodeInternal, "could not prepare conversation message")
		return
	}
	if content, data, err = withFiles(content, data, req.Attachments); err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeConversationFileInvalid, err.Error(), apierr.Params{"max": MaxFiles})
		return
	}
	if cited {
		if data, err = withCited(data); err != nil {
			apierr.Write(w, http.StatusInternalServerError, apierr.CodeInternal, "could not prepare conversation message")
			return
		}
	}
	if req.Private {
		if data, err = withPrivate(data); err != nil {
			apierr.Write(w, http.StatusInternalServerError, apierr.CodeInternal, "could not prepare conversation message")
			return
		}
	}
	reply.Skipped = skipped
	if switchTo != nil {
		done, err := s.holdModel(r.Context(), c.ID)
		if err != nil {
			return
		}
		defer done()
		if s.refuseSharedCLI(w, r, c.ID, switchTo.Provider) {
			return
		}
	}
	admitBy := time.Now().Add(s.admitLimit)
	ctx, cancel := context.WithDeadline(r.Context(), admitBy)
	defer cancel()
	state, err := rt.Model(ctx, c.agentID)
	if err != nil {
		conversationError(w, r, c, err)
		return
	}
	if !s.stillPostable(w, r) {
		return
	}
	before, model, revision := state.ModelRef, state.ModelRef, state.Revision
	if switchTo != nil {
		model = *switchTo
		if model.Account == "" && model.Provider == before.Provider {
			model.Account = before.Account
		}
		if s.refuseComputerMove(w, r, c, before.Provider, model.Provider, false) {
			return
		}
	}
	if err := s.admitTurnModel(ctx, principalOf(r, c), model); err != nil {
		admissionRefusal(ctx, w, r, err)
		return
	}
	if switchTo != nil {
		if revision, err = rt.SetModel(ctx, c.agentID, revision, model); err != nil {
			conversationError(w, r, c, err)
			return
		}
		slog.InfoContext(r.Context(), "conversation model changed by a mention", "conversation", c.ID, "provider", switchTo.Provider, "by", user)
	}
	if data, err = withProvider(data, model.Provider); err != nil {
		apierr.Write(w, http.StatusInternalServerError, apierr.CodeInternal, "could not prepare conversation message")
		return
	}
	in := agentrt.Input{
		Content: content, WhenBusy: busy, RequestID: requestID,
		Entry: &agentrt.InputEntry{Kind: "taskto.input", Data: data},
	}
	if others || suggestion != nil {
		author, _ := auth.UserFrom(r.Context())
		in.Speaker = author.Name
	}
	if s.language != nil {
		in.Language = s.language(r, req.BrowserLocale)
	}
	if s.userToday != nil {
		in.Today = s.userToday(ctx, user)
	}
	held, err := s.toolsHeld(ctx, c.ID)
	if err != nil {
		admissionError(ctx, w, r, err)
		return
	}
	if !held && s.capability != nil {
		in.Capability = s.capability(c.ID, c.agentID)
		if in.DeniedClasses, err = s.deniedToolClasses(ctx, c.WorkspaceID); err != nil {
			admissionError(ctx, w, r, err)
			return
		}
		if in.HiddenTools, err = s.memoryToolHidden(ctx, principalOf(r, c), model.Provider); err != nil {
			admissionError(ctx, w, r, err)
			return
		}
	}
	in.Images = s.attachedImages(ctx, principalOf(r, c), model, req.Attachments)
	in.ExpectRevision = &revision
	if err := s.ensureUsageMark(ctx, rt, c.ID, c.agentID); err != nil {
		conversationError(w, r, c, err)
		return
	}
	putBack := func() {
		if switchTo == nil {
			return
		}
		backCtx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), s.putBackLimit)
		defer stop()
		if _, back := rt.SetModel(backCtx, c.agentID, revision, before); back != nil {
			slog.WarnContext(r.Context(), "conversations: putting back the model after a mention's send failed", "conversation", c.ID, "err", back)
		}
	}
	if !others {
		if err := s.guideInput(forModel(ctx, model.Provider), principalOf(r, c), !held && s.capability != nil, &in); err != nil {
			putBack()
			admissionError(ctx, w, r, err)
			return
		}
	}
	if in.Effort, err = s.effortNow(ctx, c.ID); err != nil {
		putBack()
		admissionError(ctx, w, r, err)
		return
	}
	var fresh bool
	var proof string
	if req.Delegate {
		unlock, err := s.lockChildQueue(ctx, c.ID)
		if err != nil {
			putBack()
			admissionError(ctx, w, r, err)
			return
		}
		defer unlock()
		if !s.allowDelegation(ctx, rt, c, principalOf(r, c), model) {
			putBack()
			apierr.Write(w, http.StatusConflict, apierr.CodeBadRequest, "delegation requires a private conversation with a server model")
			return
		}
		if fresh, proof, err = s.reserveDelegation(ctx, principalOf(r, c), req.RequestID, choice); err != nil {
			putBack()
			if refuseChildAccount(w, err) {
				return
			}
			conversationError(w, r, c, err)
			return
		}
	}
	waits, err := s.armedLimitTurn(ctx, s.db, c)
	if err != nil {
		if req.Delegate && fresh {
			s.dropReservation(context.WithoutCancel(ctx), principalOf(r, c), req.RequestID)
		}
		putBack()
		admissionError(ctx, w, r, err)
		return
	}
	if probe := probeFrom(r.Context()); probe != nil && probe.guard != nil {
		if probe.err = probe.guard(ctx, SendTarget{Provider: model.Provider, Account: model.Account}); probe.err != nil {
			apierr.Write(w, http.StatusConflict, apierr.CodeBadRequest, "the message can no longer be sent")
			return
		}
	}
	reserved, err := s.reserveTurn(ctx, Principal{Workspace: c.WorkspaceID, User: c.Owner.ID}, model)
	if err != nil {
		if req.Delegate && fresh {
			s.dropReservation(context.WithoutCancel(ctx), principalOf(r, c), req.RequestID)
		}
		putBack()
		admissionRefusal(ctx, w, r, err)
		return
	}
	mayRun := false
	defer func() {
		if !mayRun {
			reserved.Release(ctx)
		}
	}()
	if err := s.watchRuns(ctx, s.db, c.ID); err != nil {
		if req.Delegate && fresh {
			s.dropReservation(context.WithoutCancel(ctx), principalOf(r, c), req.RequestID)
		}
		putBack()
		admissionError(ctx, w, r, err)
		return
	}
	if suggestion != nil && !suggestion.consume(w, r.WithContext(ctx), c) {
		putBack()
		return
	}
	if getsOwnerOnly || cited || req.Private || len(req.Attachments) > 0 {
		if marked, err := markPrivate(ctx, s.db, principalOf(r, c), true); err != nil || !marked {
			if req.Delegate && fresh {
				s.dropReservation(context.WithoutCancel(ctx), principalOf(r, c), req.RequestID)
			}
			putBack()
			if err != nil {
				admissionError(ctx, w, r, err)
				return
			}
			apierr.Write(w, http.StatusConflict, apierr.CodeConversationBusy, "the conversation changed while the message was prepared: send the message again")
			return
		}
	}
	notes, err := s.takeMemory(ctx, principalOf(r, c), model.Provider)
	if err != nil {
		if req.Delegate && fresh {
			s.dropReservation(context.WithoutCancel(ctx), principalOf(r, c), req.RequestID)
		}
		putBack()
		admissionError(ctx, w, r, err)
		return
	}
	in.Memory = &notes
	maybeSent = true
	var sub int64
	var recipients []int64
	var created bool
	if req.Delegate {
		sub, created, err = s.submitDelegated(ctx, rt, c.agentID, in, proof)
	} else {
		var sent agentrt.SubmitResult
		sent, recipients, err = s.submitMentions(ctx, rt, c.ID, c.agentID, user, mentionText, in)
		sub, created = sent.SubmissionID, sent.Created
	}
	mayRun = err == nil || !definitelyRefused(err)
	if err != nil {
		maybeSent = !definitelyRefused(err)
		if maybeSent {
			reserved.Unknown(ctx)
		}
		if req.Delegate && fresh && definitelyRefused(err) {
			s.dropReservation(context.WithoutCancel(ctx), principalOf(r, c), req.RequestID)
		}
		s.settleAdmission(err, admitBy)
		putBack()
		conversationError(w, r, c, err)
		return
	}
	if created {
		s.endLimitWait(r.Context(), c, waits)
	}
	s.afterManualAction(r.Context(), c)
	if req.Delegate {
		var recorded bool
		recorded, err = s.beginDelegation(context.WithoutCancel(ctx), principalOf(r, c), sub, req.RequestID, created)
		if err != nil {
			if errors.Is(err, ErrInactive) {
				if fresh {
					s.dropReservation(context.WithoutCancel(ctx), principalOf(r, c), req.RequestID)
				}
				apierr.Write(w, http.StatusConflict, apierr.CodeBadRequest, "this delegation is no longer available")
				return
			}
			serverError(w, r, err)
			return
		}
		created = recorded
	}
	if reply.NotNotified, err = s.notifyMentions(context.WithoutCancel(r.Context()), c, user, sub, recipients); err != nil {
		slog.WarnContext(r.Context(), "conversations: notifying mentions", "conversation", c.ID, "err", err)
	}
	if created {
		if err := s.touch(context.WithoutCancel(r.Context()), c.ID, c.agentID, true); err != nil {
			slog.WarnContext(r.Context(), "conversations: marking a conversation updated", "conversation", c.ID, "err", err)
		}
	}
	s.markWhenSettled(rt, Principal{Conversation: c.ID, AgentConversation: c.agentID, Workspace: c.WorkspaceID, User: c.Owner.ID}, model.Provider, sub, reserved)
	reply.SubmissionID = sub
	if outcome, ok := r.Context().Value(sendCreatedKey{}).(*sendCreated); ok {
		outcome.created = created
	}
	writeJSON(w, http.StatusAccepted, reply)
}

type SubmissionReply struct {
	SubmissionID int64    `json:"submission_id"`
	Model        modelRef `json:"model"`
}

type ContinueModels struct {
	Providers []providers.Choice `json:"providers"`
}

type Models func(ctx context.Context, p Principal, stop func(providers.Choice) bool) ([]providers.Choice, error)

func (s *Service) SetContinueModels(m Models) { s.models = m }

func (s *Service) SetModelFilter(f providers.Filter) { s.modelFilter = f }

func (s *Service) offeredModels(ctx context.Context, p Principal) ([]providers.Choice, error) {
	choices, err := s.runnableModels(ctx, p)
	if err != nil || s.modelFilter == nil {
		return choices, err
	}
	return s.modelFilter(ctx, p.Workspace, p.User, choices)
}

func (s *Service) SetSkillIndex(index func(ctx context.Context, workspace, user, conversation int64) string) {
	s.skillIndex = index
}

func (s *Service) runnableModels(ctx context.Context, p Principal) ([]providers.Choice, error) {
	if s.models == nil {
		return []providers.Choice{}, nil
	}
	return s.models(ctx, p, nil)
}

func offersFirst(c providers.Choice) bool { return providers.OffersFirst(c) }

func (s *Service) catalogDefault(ctx context.Context, workspace, user int64, among func(providers.Choice) bool) (*providers.DefaultModel, error) {
	found, err := s.readCatalogDefault(ctx, workspace, user, among)
	if denied, ok := agentpolicy.AsDenied(err); ok {
		agentpolicy.Refused(ctx, s.policy, workspace, user, denied.Reason)
	}
	return found, err
}

func (s *Service) readCatalogDefault(ctx context.Context, workspace, user int64, among func(providers.Choice) bool) (*providers.DefaultModel, error) {
	if s.models == nil {
		return nil, nil
	}
	choices, err := s.models(ctx, Principal{Workspace: workspace, User: user}, func(c providers.Choice) bool {
		return offersFirst(c) && (among == nil || among(c)) && s.settlesDefault(ctx, user, workspace, c)
	})
	if err != nil {
		return nil, err
	}
	if among != nil {
		choices = slices.DeleteFunc(slices.Clone(choices), func(c providers.Choice) bool { return !among(c) })
	}
	allowed, err := s.permittedChoices(ctx, user, workspace, choices)
	if err != nil {
		return nil, err
	}
	if providers.StartsOnFreeModels(allowed) {
		if refused := providers.RefusedOfWorkspace(choices, allowed); len(refused) > 0 {
			if _, err := s.permittedChoices(ctx, user, workspace, refused); err != nil {
				return nil, err
			}
		}
	}
	return providers.DefaultOf(allowed), nil
}

func (s *Service) settlesDefault(ctx context.Context, user, workspace int64, c providers.Choice) bool {
	_, err := s.permittedChoices(ctx, user, workspace, []providers.Choice{c})
	return !isPolicyDenied(err)
}

func (s *Service) defaultModel(ctx context.Context, workspace, user int64) (agentrt.ModelRef, error) {
	return startRef(s.catalogDefault(ctx, workspace, user, nil))
}

func (s *Service) assistantDefault(ctx context.Context, workspace, user int64) (agentrt.ModelRef, error) {
	model, err := startRef(s.catalogDefault(ctx, workspace, user, func(c providers.Choice) bool { return c.Scope != providers.ScopeCLI }))
	if err != nil || model.Provider != "" {
		return model, err
	}
	return s.defaultModel(ctx, workspace, user)
}

func startRef(m *providers.DefaultModel, err error) (agentrt.ModelRef, error) {
	if err != nil || m == nil {
		return agentrt.ModelRef{}, err
	}
	return agentrt.ModelRef{Provider: m.Provider, ModelID: m.ModelID}, nil
}

func principalOf(r *http.Request, c Conversation) Principal {
	user, _ := caller(r)
	return Principal{Conversation: c.ID, AgentConversation: c.agentID, Workspace: c.WorkspaceID, User: user}
}

func (s *Service) handleContinueModels(w http.ResponseWriter, r *http.Request) {
	c, ok := s.writable(w, r)
	if !ok {
		return
	}
	choices, err := s.offeredModels(r.Context(), principalOf(r, c))
	if err != nil {
		serverError(w, r, err)
		return
	}
	if s.stillReadable(w, r, c) {
		writeJSON(w, http.StatusOK, ContinueModels{Providers: choices})
	}
}

func (s *Service) runnable(w http.ResponseWriter, r *http.Request, p Principal, m agentrt.ModelRef) bool {
	choices, err := s.runnableModels(r.Context(), p)
	if err != nil {
		serverError(w, r, err)
		return false
	}
	for _, c := range choices {
		if c.Provider == m.Provider && c.Has(m.ModelID) {
			return true
		}
	}
	apierr.Write(w, http.StatusConflict, apierr.CodeModelUnavailable, "that model can't be used now: connect its account or choose another")
	return false
}

func (s *Service) handleContinue(w http.ResponseWriter, r *http.Request) {
	c, ok := s.writable(w, r)
	if !ok || s.childBusy(w, r, c) {
		return
	}
	var req struct {
		Model      modelRef `json:"model"`
		AfterEntry int64    `json:"after_entry"`
	}
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	if req.AfterEntry < 1 {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "after_entry must be the id of the conversation's last entry")
		return
	}
	model, ok := s.userModel(w, r, req.Model)
	if !ok {
		return
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	if err := s.settleTools(r.Context(), rt, c); err != nil {
		conversationError(w, r, c, err)
		return
	}
	if err := s.ensureUsageMark(r.Context(), rt, c.ID, c.agentID); err != nil {
		conversationError(w, r, c, err)
		return
	}
	p := principalOf(r, c)
	if model.Account == "" && !s.runnable(w, r, p, model) {
		return
	}
	release, ok := s.useSharing(w, r, c.ID)
	if !ok {
		return
	}
	defer release()
	waitCtx, stopWaiting := context.WithTimeout(r.Context(), s.modelWait)
	done, err := s.holdModel(waitCtx, c.ID)
	stopWaiting()
	if err != nil {
		if r.Context().Err() == nil {
			apierr.Write(w, http.StatusConflict, apierr.CodeConversationBusy, "the conversation's model is being changed: try again in a moment")
		}
		return
	}
	defer done()
	if s.refuseSharedCLI(w, r, c.ID, model.Provider) {
		return
	}
	admitBy := time.Now().Add(s.admitLimit)
	lockCtx, stopLocking := context.WithDeadline(r.Context(), admitBy)
	defer stopLocking()
	unlock, ok := s.lock(lockCtx, c.ID)
	if !ok {
		if r.Context().Err() == nil {
			slog.WarnContext(r.Context(), "conversations: the conversation was held until the time to admit a message ran out", "path", r.URL.Path, "err", lockCtx.Err())
			unavailable(w)
		}
		return
	}
	defer unlock()
	if !s.stillWritable(w, r) {
		return
	}
	ctx, cancel := context.WithDeadline(context.WithoutCancel(r.Context()), admitBy)
	defer cancel()
	defer context.AfterFunc(s.closing, cancel)()
	current, err := rt.Model(ctx, c.agentID)
	if err != nil {
		conversationError(w, r, c, err)
		return
	}
	if s.refuseComputerMove(w, r, c, current.Provider, model.Provider, req.Model.AcceptComputer) {
		return
	}
	held, err := s.reserveTurn(ctx, Principal{Workspace: c.WorkspaceID, User: c.Owner.ID}, model)
	if err != nil {
		admissionRefusal(ctx, w, r, err)
		return
	}
	mayRun := false
	defer func() {
		if !mayRun {
			held.Release(ctx)
		}
	}()
	waits, err := s.armedLimitTurn(r.Context(), s.db, c)
	if err != nil {
		serverError(w, r, err)
		return
	}
	a, err := s.beginAttempt(r.Context(), p, model, req.AfterEntry, current.Revision, admitBy, s.watchContinued(r.Context(), c.ID))
	if err != nil {
		serverError(w, r, err)
		return
	}
	a.reservation = held
	effort, err := s.effortNow(ctx, c.ID)
	if err != nil {
		admissionError(ctx, w, r, err)
		return
	}
	tools, err := s.continueTools(ctx, p, model.Provider)
	if err != nil {
		admissionError(ctx, w, r, err)
		return
	}
	sub, admitted, err := rt.Continue(ctx, c.agentID, a.id, current.Revision, model, req.AfterEntry, agentrt.WithEffort(effort), tools)
	if err != nil {
		cause := err
		if sub, err = s.continueOutcome(r.Context(), rt, a, cause); err != nil {
			mayRun = !definitelyRefused(cause)
			if mayRun {
				held.Unknown(ctx)
			}
			conversationError(w, r, c, err)
			return
		}
		admitted = model
	}
	mayRun = true
	if admitted != model {
		if moved, keepRunning := s.reserveAdmitted(ctx, Principal{Workspace: c.WorkspaceID, User: c.Owner.ID}, admitted); !keepRunning {
			a.reservation = moved
			held.Release(ctx)
		}
	}
	s.endLimitWait(r.Context(), c, waits)
	s.afterManualAction(r.Context(), c)
	s.admitAttempt(context.WithoutCancel(r.Context()), rt, a, sub)
	slog.InfoContext(r.Context(), "conversation continued", "conversation", c.ID, "provider", admitted.Provider, "by", p.User)
	writeJSON(w, http.StatusAccepted, SubmissionReply{SubmissionID: sub, Model: modelRef{Provider: admitted.Provider, ModelID: admitted.ModelID, Account: admitted.Account}})
}

func (s *Service) handleMessages(w http.ResponseWriter, r *http.Request) {
	c, ok := s.conversationInPath(w, r)
	if !ok {
		return
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	var msgs []agentrt.Message
	var err error
	if c.Role == RoleOwner {
		msgs, err = rt.Messages(r.Context(), c.agentID)
	} else {
		msgs, err = s.readerMessages(r.Context(), rt, c)
	}
	if err != nil {
		conversationError(w, r, c, err)
		return
	}
	if !s.stillReadable(w, r, c) {
		return
	}
	if msgs == nil {
		msgs = []agentrt.Message{}
	}
	writeJSON(w, http.StatusOK, map[string][]agentrt.Message{"messages": msgs})
}

func (s *Service) handleStop(w http.ResponseWriter, r *http.Request) {
	c, ok := s.postableInPath(w, r)
	if !ok {
		return
	}
	releaseSharing, ok := s.useSharing(w, r, c.ID)
	if !ok {
		return
	}
	defer releaseSharing()
	if c, ok = s.postableInPath(w, r); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), abortTimeout)
	defer cancel()
	if c.Role == RoleOwner {
		if err := s.stopChildren(ctx, principalOf(r, c)); err != nil {
			serverError(w, r, err)
			return
		}
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	if c, ok = s.postableInPath(w, r); !ok {
		return
	}
	if err := rt.Abort(ctx, c.agentID); err != nil {
		conversationError(w, r, c, err)
		return
	}
	user, _ := caller(r)
	slog.InfoContext(r.Context(), "conversation stopped", "conversation", c.ID, "by", user)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleEntries(w http.ResponseWriter, r *http.Request) {
	c, ok := s.conversationInPath(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	var before int64
	if v := q.Get("before"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "before must be a positive entry ID")
			return
		}
		before = n
	}
	limit := pageEntries
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxPageEntries {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, fmt.Sprintf("limit must be 1 to %d", maxPageEntries))
			return
		}
		limit = n
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	page, err := rt.Entries(r.Context(), c.agentID, before, limit)
	if err != nil {
		conversationError(w, r, c, err)
		return
	}
	turns := s.pageTurns(r.Context(), rt, c.agentID, page, before)
	if !s.stillReadable(w, r, c) {
		return
	}
	var hold int64
	if c.Role != RoleOwner {
		if hold, err = readerHold(r.Context(), s.db, c.ID); err != nil {
			serverError(w, r, err)
			return
		}
	}
	if c.Role == RoleOwner {
		page, err = redactForOwner(page)
	} else {
		page, err = redactForReader(page, hold, s.spacesReadBy(r.Context(), c.WorkspaceID, c.viewer))
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	if page, err = withTurns(page, turns); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Service) handleModel(w http.ResponseWriter, r *http.Request) {
	c, ok := s.conversationInPath(w, r)
	if !ok {
		return
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	m, err := rt.Model(r.Context(), c.agentID)
	if err != nil {
		conversationError(w, r, c, err)
		return
	}
	if !s.stillReadable(w, r, c) {
		return
	}
	out := modelRef{Provider: m.Provider, ModelID: m.ModelID}
	if c.Role == RoleOwner {
		out.Account = m.Account
		if s.accounts != nil {
			out.LastAccount = s.accounts.LastAccount(r.Context(), principalOf(r, c), m.Provider)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) handleSetModel(w http.ResponseWriter, r *http.Request) {
	c, ok := s.writable(w, r)
	if !ok || s.childBusy(w, r, c) {
		return
	}
	var req modelRef
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	model, ok := s.userModel(w, r, req)
	if !ok {
		return
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	if err := s.settleTools(r.Context(), rt, c); err != nil {
		conversationError(w, r, c, err)
		return
	}
	release, ok := s.useSharing(w, r, c.ID)
	if !ok {
		return
	}
	defer release()
	waitCtx, stopWaiting := context.WithTimeout(r.Context(), s.modelWait)
	done, err := s.holdModel(waitCtx, c.ID)
	stopWaiting()
	if err != nil {
		if r.Context().Err() == nil {
			apierr.Write(w, http.StatusConflict, apierr.CodeConversationBusy, "the conversation's model is being changed by a message: try again in a moment")
		}
		return
	}
	defer done()
	if !s.stillWritable(w, r) {
		return
	}
	if s.refuseSharedCLI(w, r, c.ID, model.Provider) {
		return
	}
	current, err := rt.Model(r.Context(), c.agentID)
	if err != nil && !hasNoModel(err) {
		conversationError(w, r, c, err)
		return
	}
	if s.refuseComputerMove(w, r, c, current.Provider, model.Provider, req.AcceptComputer) {
		return
	}
	if !c.fromRoutine() && !s.cancelLimitWait(w, r, c) {
		return
	}
	if _, err := rt.SetModel(r.Context(), c.agentID, current.Revision, model); err != nil {
		conversationError(w, r, c, err)
		return
	}
	s.afterManualAction(r.Context(), c)
	user, _ := caller(r)
	s.modelChosen(r.Context(), c.ID, user, model)
	slog.InfoContext(r.Context(), "conversation model changed", "conversation", c.ID, "provider", model.Provider, "by", user)
	req.LastAccount, req.AcceptComputer = "", false
	writeJSON(w, http.StatusOK, req)
}

func cleanTitle(title string) (string, bool) {
	title = strings.TrimSpace(title)
	if !utf8.ValidString(title) || utf8.RuneCountInString(title) > maxTitleLen ||
		strings.IndexFunc(title, func(r rune) bool { return !unicode.IsPrint(r) && r != ' ' }) >= 0 {
		return "", false
	}
	return title, true
}

func validTitle(w http.ResponseWriter, title string) (string, bool) {
	title, ok := cleanTitle(title)
	if !ok {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeConversationTitleInvalid,
			fmt.Sprintf("title must be up to %d printable characters", maxTitleLen), apierr.Params{"max": maxTitleLen})
		return "", false
	}
	return title, true
}

func printableASCII(s string) bool {
	for _, b := range []byte(s) {
		if b < 0x20 || b > 0x7e {
			return false
		}
	}
	return true
}

func admissionError(admission context.Context, w http.ResponseWriter, r *http.Request, err error) {
	if admission.Err() == nil {
		serverError(w, r, err)
		return
	}
	if r.Context().Err() == nil {
		slog.WarnContext(r.Context(), "conversations: the time to admit a message ran out before it was sent", "path", r.URL.Path, "err", err)
		unavailable(w)
	}
}

func admissionRefusal(admission context.Context, w http.ResponseWriter, r *http.Request, err error) {
	if !answerDefiniteRefusal(w, err) {
		admissionError(admission, w, r, err)
	}
}

func serverError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	slog.ErrorContext(r.Context(), "conversations: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	apierr.Internal(w)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		slog.Error("conversations: encode response", "err", err)
		status, body = http.StatusInternalServerError, []byte(`{"error":"could not encode the response","code":"internal"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}
