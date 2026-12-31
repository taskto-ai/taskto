package integrations

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/mail"
	"taskto.ai/taskto/internal/oauthbrokerclient"
	"taskto.ai/taskto/internal/ratelimit"
)

type Options struct {
	PublicURL     string
	Egress        *egress.Policy
	ClientOptions []ClientOption
	Now           func() time.Time

	ManagedRefresher ManagedRefresher
	ManagedBroker    ManagedBroker
}

type ManagedRefresher interface {
	Origin() string
	Refresh(ctx context.Context, refreshToken string) (oauthbrokerclient.Tokens, error)
}

type ChatSender interface {
	SendOwned(http.ResponseWriter, *http.Request, int64, string, string) bool
}

type Service struct {
	imapCheck        func(context.Context, string, string, string, string, string) imapCheckResult
	chat             ChatSender
	fileCounter      atomic.Pointer[fileCounterHolder]
	store            *Store
	spaces           *access.Checker
	publicURL        string
	egress           egress.Policy
	clientOpts       []ClientOption
	beforeBeginRef   func()
	afterWriteAhead  func() error
	afterCall        func() error
	beforeSettle     func(objectID string)
	beforeCall       func()
	afterRefresh     func()
	managedRefresher ManagedRefresher
	managedBroker    ManagedBroker
	managedPending   managedHandoffs
	managedStarts    *ratelimit.Limiter
	connLocks        connectionLocks
	oauthPending     pendingConnections

	now                                        func() time.Time
	hookIP, hookID, hookVerifyIP, hookVerifyID *ratelimit.Limiter
	decoy                                      WebhookSecrets
	afterLookup                                func()
	applier                                    atomic.Pointer[Applier]
	messages                                   atomic.Pointer[messageSink]
	wake                                       chan struct{}
	messageWake                                chan struct{}
	messageTidy                                <-chan time.Time
	pollMu                                     sync.Mutex
	polls                                      pollLimits
	adjustSMTP                                 func(*mail.SMTPConfig)
	appendSent                                 func(ctx context.Context, host, port, username, password string, data []byte) error
}

func New(store *Store, opts Options) *Service {
	policy := egress.MustParse("public")
	if opts.Egress != nil {
		policy = *opts.Egress
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	} else {
		store.now = now
	}
	s := &Service{store: store, publicURL: opts.PublicURL, egress: policy, clientOpts: opts.ClientOptions, now: now, wake: make(chan struct{}, 1), messageWake: make(chan struct{}, 1), decoy: newDecoy(), managedRefresher: opts.ManagedRefresher, managedBroker: opts.ManagedBroker}
	s.managedStarts = ratelimit.New(managedStartsPerWindow, oauthPendingTTL, now)
	s.hookIP, s.hookID = newHookLimits(now)
	s.hookVerifyIP, s.hookVerifyID = newHookLimits(now)
	s.messages.Store(newMessageSink())
	return s
}

func (s *Service) Client(p Provider, settings map[string]string, opts ...ClientOption) *Client {
	return NewClient(p, settings, s.egress, opts...)
}

func (s *Service) SetChatSender(sender ChatSender) { s.chat = sender }

func (s *Service) Routes(mux *http.ServeMux, a *auth.Service, spaces *access.Checker) {
	s.spaces = spaces
	admin := func(h http.HandlerFunc) http.Handler { return a.RequireAdmin(h) }
	const files = "/api/workspaces/{workspace}/files/{integration}/items"
	for _, route := range []struct{ path, action string }{{files, "list"}, {files + "/search", "search"}, {files + "/{id}/content", "content"}} {
		mux.Handle("POST "+route.path, a.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.fileRoute(w, r, a, route.action)
		})))
	}
	mux.Handle("POST "+files+"/{id}/send", a.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.fileRoute(w, r, a, "send")
	})))
	const base = "/api/workspaces/{workspace}/integrations"
	mux.Handle("GET /api/workspaces/{workspace}/integration-providers", admin(s.handleProviders))
	mux.Handle("GET "+base, admin(s.handleList))
	mux.Handle("POST "+base, admin(s.handleCreate))
	mux.Handle("GET "+base+"/{integration}", admin(s.handleGet))
	mux.Handle("PATCH "+base+"/{integration}", admin(s.handleUpdate))
	mux.Handle("DELETE "+base+"/{integration}", admin(s.handleDelete))
	mux.Handle("PUT "+base+"/{integration}/spaces", admin(s.handleSpaces))
	mux.Handle("POST "+base+"/{integration}/check", admin(s.handleCheck))
	mux.Handle("GET "+base+"/{integration}/events", admin(s.handleEvents))
	mux.Handle("POST "+base+"/{integration}/events/{event}/retry", admin(s.handleRetryEvent))
	mux.Handle("GET "+base+"/{integration}/payment-links/unresolved", admin(s.handleUnresolved))
	mux.Handle("POST "+base+"/{integration}/payment-links/{effect}/confirm-no-link", admin(s.handleConfirmNoLink))
	mux.Handle("DELETE "+base+"/{integration}/connection", a.RequireMember(s.disconnect(a)))
	mux.Handle("GET "+base+"/{integration}/connection", a.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.connectionStatus(w, r, a)
	})))
	mux.Handle("POST "+base+"/{integration}/connect", a.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.startConnection(w, r, a)
	})))
	if s.managedBroker != nil {
		mux.Handle("POST "+base+"/{integration}/managed-connect", a.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.startManagedConnection(w, r, a)
		})))
		mux.Handle("POST "+base+"/{integration}/managed-connect/{handoff}/finish", a.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.finishManagedConnection(w, r, a)
		})))
	}
	mux.HandleFunc(oauthCallbackPath, func(w http.ResponseWriter, r *http.Request) {
		s.oauthCallback(w, r, a)
	})
	mux.Handle("GET /api/workspaces/{workspace}/spaces/{space}/integrations",
		s.spaces.RequireSpace(access.Read, http.HandlerFunc(s.handleForSpace)))
}

func (s *Service) view(ctx context.Context, rec record, visible map[int64]bool) Integration {
	out := rec.Integration
	out.Spaces = []int64{}
	out.ApprovalSpaces = []int64{}
	out.OtherSpaces = 0
	for _, sp := range rec.Spaces {
		if visible[sp] {
			out.Spaces = append(out.Spaces, sp)
			if slices.Contains(rec.ApprovalSpaces, sp) {
				out.ApprovalSpaces = append(out.ApprovalSpaces, sp)
			}
		} else {
			out.OtherSpaces++
		}
	}
	out.EmailReplies = rec.Provider == emailProvider && !rec.Disabled && outgoingComplete(rec.Settings, rec.Secrets["password"] == secretSet && !rec.unreadable["password"])
	p := Lookup(rec.Provider)
	if p != nil && !pays(p) {
		out.MaxAmountMinor, out.Currencies = 0, nil
	}
	if p != nil && !declaresSecret(p, SecretWebhookSecret) {
		return out
	}
	u := hookURL(s.publicURL, rec.publicID)
	if u != "" {
		out.WebhookURL = &u
		if rec.Provider == "meta" {
			if token, err := s.metaSubscriptionToken(ctx, rec.publicID, false); err == nil && token != "" {
				value := token.Reveal()
				out.VerifyToken = &value
			}
		}
	}
	out.WebhookURLChanged = rec.registeredURL != "" && rec.registeredURL != u
	return out
}

func (s *Service) manageable(w http.ResponseWriter, r *http.Request) ([]int64, bool) {
	spaces, err := s.spaces.Manageable(r.Context(), actorOf(r), workspaceOf(r))
	if err != nil {
		serverError(w, r, err)
		return nil, false
	}
	ids := make([]int64, len(spaces))
	for i, sp := range spaces {
		ids[i] = sp.ID
	}
	return ids, true
}

func visibleTo(ids []int64) map[int64]bool {
	set := make(map[int64]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

func (s *Service) respondOne(w http.ResponseWriter, r *http.Request, status int, rec record, visible map[int64]bool) {
	writeJSON(w, status, s.view(r.Context(), rec, visible))
}

func workspaceOf(r *http.Request) int64 {
	m, _ := auth.MembershipFrom(r.Context())
	return m.WorkspaceID
}

func actorOf(r *http.Request) int64 {
	u, _ := auth.UserFrom(r.Context())
	return u.ID
}

type ProviderInfo struct {
	ID       string        `json:"id"`
	Kinds    []string      `json:"kinds" apitypes:"nonnull"`
	Secrets  []SecretSpec  `json:"secrets" apitypes:"nonnull"`
	Settings []SettingSpec `json:"settings" apitypes:"nonnull"`
}

type Registry struct {
	Providers         []ProviderInfo `json:"providers" apitypes:"nonnull"`
	Currencies        []string       `json:"currencies" apitypes:"nonnull"`
	Exponents         map[string]int `json:"exponents" apitypes:"nonnull"`
	MaxAmountMinor    int64          `json:"max_amount_minor"`
	WebhooksAvailable bool           `json:"webhooks_available"`
	ManagedSignIn     bool           `json:"managed_sign_in"`
}

func (s *Service) handleProviders(w http.ResponseWriter, _ *http.Request) {
	reg := Registry{Providers: []ProviderInfo{}, Currencies: Currencies(), Exponents: Exponents(), MaxAmountMinor: MaxAmountMinor, WebhooksAvailable: s.publicURL != "", ManagedSignIn: s.managedBroker != nil}
	for _, p := range Providers() {
		reg.Providers = append(reg.Providers, ProviderInfo{ID: p.ID(), Kinds: p.Kinds(), Secrets: p.Secrets(), Settings: p.Settings()})
	}
	writeJSON(w, http.StatusOK, reg)
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	recs, err := s.store.list(r.Context(), workspaceOf(r))
	if err != nil {
		serverError(w, r, err)
		return
	}
	ids, ok := s.manageable(w, r)
	if !ok {
		return
	}
	visible := visibleTo(ids)
	out := make([]Integration, len(recs))
	for i, rec := range recs {
		out[i] = s.view(r.Context(), rec, visible)
	}
	writeJSON(w, http.StatusOK, map[string][]Integration{"integrations": out})
}

func integrationID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("integration"), 10, 64)
	if err != nil {
		apierr.Write(w, http.StatusNotFound, apierr.CodeIntegrationNotFound, errNotFound.Error())
		return 0, false
	}
	return id, true
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	id, ok := integrationID(w, r)
	if !ok {
		return
	}
	ids, ok := s.manageable(w, r)
	if !ok {
		return
	}
	rec, err := s.store.getSnapshot(r.Context(), workspaceOf(r), id)
	if err != nil {
		fail(w, r, err)
		return
	}
	s.respondOne(w, r, http.StatusOK, rec, visibleTo(ids))
}

type createRequest struct {
	Provider       string            `json:"provider"`
	Name           string            `json:"name"`
	DisplayName    string            `json:"display_name"`
	Settings       map[string]string `json:"settings"`
	Secrets        map[string]string `json:"secrets"`
	MaxAmountMinor int64             `json:"max_amount_minor"`
	Currencies     []string          `json:"currencies"`
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if !readJSON(w, r, &req) {
		return
	}
	d, err := newDraft(req, s.managedBroker != nil)
	if err != nil {
		fail(w, r, err)
		return
	}
	d.publicURL = s.publicURL
	ids, ok := s.manageable(w, r)
	if !ok {
		return
	}
	rec, err := s.store.create(r.Context(), workspaceOf(r), actorOf(r), d)
	if err != nil {
		fail(w, r, err)
		return
	}
	slog.InfoContext(r.Context(), "integration created", "integration", rec.ID, "provider", rec.Provider, "by", actorOf(r))
	s.respondOne(w, r, http.StatusCreated, rec, visibleTo(ids))
}

type updateRequest struct {
	DisplayName    *string           `json:"display_name"`
	Settings       map[string]string `json:"settings"`
	Secrets        map[string]string `json:"secrets"`
	MaxAmountMinor *int64            `json:"max_amount_minor"`
	Currencies     []string          `json:"currencies"`
	Disabled       *bool             `json:"disabled"`
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := integrationID(w, r)
	if !ok {
		return
	}
	var req updateRequest
	if !readJSON(w, r, &req) {
		return
	}
	ids, ok := s.manageable(w, r)
	if !ok {
		return
	}
	rec, err := s.store.update(r.Context(), workspaceOf(r), actorOf(r), id, change{
		displayName: req.DisplayName, settings: req.Settings, secrets: req.Secrets,
		maxAmount: req.MaxAmountMinor, currencies: req.Currencies, disabled: req.Disabled, publicURL: s.publicURL, managed: s.managedBroker != nil,
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	slog.InfoContext(r.Context(), "integration changed", "integration", rec.ID, "provider", rec.Provider, "by", actorOf(r))
	s.respondOne(w, r, http.StatusOK, rec, visibleTo(ids))
}

func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := integrationID(w, r)
	if !ok {
		return
	}
	if err := s.store.remove(r.Context(), workspaceOf(r), id); err != nil {
		fail(w, r, err)
		return
	}
	slog.InfoContext(r.Context(), "integration removed", "integration", id, "by", actorOf(r))
	w.WriteHeader(http.StatusNoContent)
}

type spacesRequest struct {
	Spaces []int64 `json:"spaces"`
	Keep   []int64 `json:"keep"`
}

func (s *Service) handleSpaces(w http.ResponseWriter, r *http.Request) {
	id, ok := integrationID(w, r)
	if !ok {
		return
	}
	var req spacesRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.Spaces == nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "spaces must be a list of space ids")
		return
	}
	manageable, ok := s.manageable(w, r)
	if !ok {
		return
	}
	want := slices.Clone(req.Spaces)
	slices.Sort(want)
	want = slices.Compact(want)
	for _, sp := range want {
		if !slices.Contains(manageable, sp) {
			apierr.Write(w, http.StatusNotFound, apierr.CodeSpaceNotFound, "space not found")
			return
		}
	}
	keep := slices.Clone(req.Keep)
	slices.Sort(keep)
	keep = slices.Compact(keep)
	for _, sp := range keep {
		if !slices.Contains(want, sp) {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "keep names only spaces in spaces")
			return
		}
	}
	rec, err := s.store.setSpaces(r.Context(), workspaceOf(r), actorOf(r), id, want, keep, manageable)
	if err != nil {
		fail(w, r, err)
		return
	}
	slog.InfoContext(r.Context(), "integration spaces changed", "integration", id, "spaces", len(rec.Spaces), "by", actorOf(r))
	s.respondOne(w, r, http.StatusOK, rec, visibleTo(manageable))
}

type CheckResult struct {
	OK     bool          `json:"ok"`
	Remote bool          `json:"remote"`
	Code   apierr.Code   `json:"code,omitempty"`
	Params apierr.Params `json:"params,omitempty"`
}

func (s *Service) handleCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := integrationID(w, r)
	if !ok {
		return
	}
	ws := workspaceOf(r)
	var res CheckResult
	var remote func() CheckResult
	err := s.store.read(r.Context(), func(tx *sql.Tx) error {
		rec, err := s.store.get(r.Context(), tx, ws, id)
		if err != nil {
			return err
		}
		res, remote, err = s.prepareCheck(r.Context(), tx, ws, rec)
		return err
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	if remote != nil {
		res = remote()
	}
	writeJSON(w, http.StatusOK, res)
}

func settingsCheck(p Provider, settings map[string]string, clientOptional bool) (CheckResult, bool) {
	err := checkSettingsWith(p, settings, clientOptional)
	if err == nil {
		return CheckResult{}, false
	}
	return CheckResult{Code: err.Code, Params: err.Params}, true
}

func (s *Service) prepareCheck(ctx context.Context, tx *sql.Tx, workspace int64, rec record) (CheckResult, func() CheckResult, error) {
	p := Lookup(rec.Provider)
	if p == nil {
		return CheckResult{Code: apierr.CodeIntegrationProviderUnknown}, nil, nil
	}
	clientless := s.managedOnly(rec)
	if res, bad := settingsCheck(p, rec.Settings, clientless); bad {
		return res, nil, nil
	}
	for _, spec := range p.Secrets() {
		if spec.Required && rec.Secrets[spec.Name] != secretSet && (!clientless || spec.Name != SecretClientSecret) {
			return CheckResult{Code: apierr.CodeIntegrationSecretRequired, Params: apierr.Params{"secret": spec.Name}}, nil, nil
		}
	}
	creds, err := s.store.openCredentials(ctx, tx, workspace, rec.ID)
	if err != nil {
		var bad unreadableError
		if errors.As(err, &bad) {
			return CheckResult{Code: apierr.CodeIntegrationSecretUnreadable, Params: apierr.Params{"secret": bad.secret}}, nil, nil
		}
		return CheckResult{}, nil, err
	}
	if len(creds.unreadable) > 0 {
		return CheckResult{Code: apierr.CodeIntegrationSecretUnreadable, Params: apierr.Params{"secret": creds.unreadable[0]}}, nil, nil
	}
	if rec.Provider == "email_imap" {
		check := s.imapCheck
		if check == nil {
			check = (&imapCheckClient{dialer: egress.Dialer{Policy: s.egress}}).check
		}
		return CheckResult{}, func() CheckResult {
			result := check(ctx, rec.Settings["host"], rec.Settings["port"], rec.Settings["username"], creds.Extra["password"].Reveal(), rec.Settings["folder"])
			if result == imapCheckOK && rec.Settings[settingSMTPHost] != "" {
				result = s.smtpCheck(ctx, creds)
			}
			if result == imapCheckOK {
				return CheckResult{OK: true, Remote: true}
			}
			return CheckResult{Remote: true, Code: apierr.Code(result)}
		}, nil
	}
	current, previous, err := s.store.sharedWebhookSecrets(ctx, tx, rec.ID, creds)
	if err != nil {
		return CheckResult{}, nil, err
	}
	if current || previous {
		name := SecretWebhookSecret
		if !current {
			name = SecretWebhookSecretPrevious
		}
		return CheckResult{Code: apierr.CodeIntegrationWebhookSecretShared, Params: apierr.Params{"secret": name}}, nil, nil
	}
	return CheckResult{OK: true}, nil, nil
}

func (s *Service) handleForSpace(w http.ResponseWriter, r *http.Request) {
	sp, _ := access.SpaceFrom(r.Context())
	list, err := s.store.forSpace(r.Context(), workspaceOf(r), sp.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]SpaceIntegration{"integrations": list})
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var bad *apierr.Error
	switch {
	case errors.As(err, &bad):
		apierr.WriteError(w, bad)
	case errors.Is(err, auth.ErrAccountDisabled):
		auth.WriteAccountDisabled(w)
	case errors.Is(err, errNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeIntegrationNotFound, errNotFound.Error())
	case errors.Is(err, errTaken):
		apierr.Write(w, http.StatusConflict, apierr.CodeIntegrationNameTaken, errTaken.Error())
	case errors.Is(err, errTooMany):
		apierr.Write(w, http.StatusConflict, apierr.CodeTooManyIntegrations,
			"at most "+strconv.Itoa(maxIntegrations)+" integrations per workspace", apierr.Params{"max": maxIntegrations})
	case errors.Is(err, errInUse):
		apierr.Write(w, http.StatusConflict, apierr.CodeIntegrationInUse, errInUse.Error())
	default:
		serverError(w, r, err)
	}
}

func serverError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	slog.ErrorContext(r.Context(), "integrations: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	apierr.Internal(w)
}

const maxBody = 64 << 10

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	body := http.MaxBytesReader(w, r.Body, maxBody)
	var raw json.RawMessage
	dec := json.NewDecoder(body)
	if err := dec.Decode(&raw); err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body: one object expected")
		return false
	}
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body: an object expected")
		return false
	}
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	if err := strict.Decode(v); err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		slog.Error("integrations: encode response", "err", err)
		status, body = http.StatusInternalServerError, []byte(`{"error":"could not encode the response"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}
