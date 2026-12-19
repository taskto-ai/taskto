package speech

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/providers"
)

func (s *Service) Routes(mux *http.ServeMux, a *auth.Service) {
	s.language = a.Language
	mux.Handle("GET /api/workspaces/{workspace}/speech", a.RequireMember(http.HandlerFunc(s.handleStatus)))
	mux.Handle("PATCH /api/workspaces/{workspace}/speech", a.RequireAdmin(http.HandlerFunc(s.handleUpdate)))
	mux.Handle("POST /api/workspaces/{workspace}/speech/synthesis", a.RequireMember(http.HandlerFunc(s.handleSynthesis)))
}

type APIReply struct {
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	Voice   string `json:"voice"`
	APIKey  string `json:"api_key"`
}

type SettingsReply struct {
	Engine    string   `json:"engine"`
	API       APIReply `json:"api"`
	UpdatedAt string   `json:"updated_at,omitempty"`
}

type Status struct {
	Engine         string        `json:"engine"`
	Reason         string        `json:"reason,omitempty"`
	ReasonCode     apierr.Code   `json:"reason_code,omitempty"`
	ReasonParams   apierr.Params `json:"reason_params,omitempty"`
	Local          *LocalState   `json:"local,omitempty"`
	Credits        []Credit      `json:"credits,omitempty"`
	Settings       SettingsReply `json:"settings"`
	LocalEnabled   bool          `json:"local_enabled"`
	LocalSizeBytes int64         `json:"local_size_bytes"`
}

func (s *Service) status(ctx context.Context, workspaceID int64) (Status, error) {
	st, err := s.load(ctx, workspaceID)
	if err != nil {
		return Status{}, err
	}
	keyState := "not set"
	if st.sealed != nil {
		keyState = "set"
	}
	reply := Status{
		Settings: SettingsReply{
			Engine: st.engine, UpdatedAt: st.updatedAt,
			API: APIReply{BaseURL: st.baseURL, Model: st.model, Voice: st.voice, APIKey: keyState},
		},
	}
	local := s.selected()
	reply.LocalEnabled = local != nil
	lv, isLocal := local.(*LocalEngine)
	if isLocal {
		reply.LocalSizeBytes = lv.total
		ls := lv.State()
		reply.Local = &ls
	}
	name, _, err := s.engineWith(workspaceID, st, local)
	if u, ok := unavailable(err); ok {
		reply.Reason, reply.ReasonCode, reply.ReasonParams = u.Reason, u.Code, u.Params
		return reply, nil
	}
	reply.Engine = name
	if isLocal && name == EngineLocal {
		ls := *reply.Local
		reply.Credits = lv.Credits()
		if ls.State != LocalReady {
			u := LocalReason(ls)
			reply.Reason, reply.ReasonCode, reply.ReasonParams = u.Reason, u.Code, u.Params
		}
	}
	return reply, err
}

func (s *Service) handleStatus(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	reply, err := s.status(r.Context(), m.WorkspaceID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, reply)
}

type optional[T any] struct {
	set   bool
	value *T
}

func (o *optional[T]) UnmarshalJSON(raw []byte) error {
	o.set = true
	if string(raw) == "null" {
		return nil
	}
	o.value = new(T)
	return json.Unmarshal(raw, o.value)
}

type updateRequest struct {
	Engine *string `json:"engine"`
	API    *struct {
		BaseURL *string          `json:"base_url"`
		Model   *string          `json:"model"`
		Voice   *string          `json:"voice"`
		APIKey  optional[string] `json:"api_key"`
	} `json:"api"`
}

const maxNameLen = 100

func badRequest(code apierr.Code, msg string, params ...apierr.Params) *apierr.Error {
	return apierr.New(http.StatusBadRequest, code, msg, params...)
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	var req updateRequest
	if !readJSON(w, r, &req, maxRequest) {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	st, err := s.load(r.Context(), m.WorkspaceID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	newKey, err := s.apply(r.Context(), &st, req)
	var bad *apierr.Error
	if errors.As(err, &bad) {
		apierr.WriteError(w, bad)
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	if err := s.save(r.Context(), m.WorkspaceID, u.ID, st, newKey); err != nil {
		serverError(w, r, err)
		return
	}
	reply, err := s.status(r.Context(), m.WorkspaceID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, reply)
}

func (s *Service) apply(ctx context.Context, st *settings, req updateRequest) (*string, error) {
	var newKey *string
	if a := req.API; a != nil {
		for _, f := range []struct {
			field string
			in    *string
			out   *string
		}{{"api.model", a.Model, &st.model}, {"api.voice", a.Voice, &st.voice}} {
			if f.in == nil {
				continue
			}
			value := strings.TrimSpace(*f.in)
			if value == "" || utf8.RuneCountInString(value) > maxNameLen || strings.ContainsFunc(value, unicode.IsControl) {
				return nil, badRequest(apierr.CodeSpeechNameInvalid, f.field+" must be 1 to 100 printable characters", apierr.Params{"max": maxNameLen})
			}
			*f.out = value
		}
		baseURL := st.baseURL
		if a.BaseURL != nil {
			baseURL = *a.BaseURL
		}
		hasKey := st.sealed != nil
		if a.APIKey.set {
			hasKey = a.APIKey.value != nil
		}
		normalized, key, err := providers.CheckEndpoint(baseURL, a.APIKey.value, hasKey)
		if bad := (*apierr.Error)(nil); errors.As(err, &bad) {
			e := *bad
			e.Msg = "api." + e.Msg
			return nil, &e
		}
		if err != nil {
			return nil, err
		}
		if st.sealed != nil && !a.APIKey.set && hostOf(normalized) != hostOf(st.baseURL) {
			return nil, badRequest(apierr.CodeSpeechKeyRequired, "api.api_key must be sent again to change api.base_url's host")
		}
		if err := s.checkEgress(ctx, normalized); err != nil {
			if refused := egress.Refusal(err); refused != nil {
				return nil, refused.APIError("api.base_url")
			}
			return nil, err
		}
		st.baseURL = normalized
		if a.APIKey.set {
			empty := ""
			newKey = &empty
			if key != nil {
				newKey = key
			}
		}
	}
	if req.Engine != nil {
		switch e := *req.Engine; e {
		case EngineAPI, EngineOff:
		case EngineLocal:
			if st.engine != EngineLocal {
				local := s.selected()
				if local == nil {
					return nil, badRequest(apierr.CodeSpeechLocalOff, "engine: the server's local voice is off (speech_local)")
				}
				if lv, ok := local.(*LocalEngine); ok {
					if ls := lv.State(); ls.State == LocalUnavailable {
						return nil, badRequest(cmp.Or(ls.ErrorCode, apierr.CodeSpeechLocalNoBuild), "engine: "+ls.Error, ls.ErrorParams)
					}
				}
			}
		default:
			return nil, badRequest(apierr.CodeBadRequest, "engine must be local, api or off")
		}
		st.engine = *req.Engine
	}
	return newKey, nil
}

func hostOf(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Host), ".")
}

const (
	maxReplyBytes = 256 * 1024
	maxReplyRunes = 8 * MaxRunes
)

type synthesisRequest struct {
	Conversation int64  `json:"conversation"`
	Permission   string `json:"permission,omitempty"`
	Entry        int64  `json:"entry"`
	Index        int    `json:"index"`
	Language     string `json:"language"`
	Offset       *int   `json:"offset"`
	Digest       string `json:"digest"`
}

func (s *Service) replyText(ctx context.Context, w http.ResponseWriter, r *http.Request, workspace, user int64, req synthesisRequest, language, engine string) (string, string, bool) {
	var text, identity string
	var err error
	if req.Permission != "" {
		permissions, ok := s.replies.(Permissions)
		if !ok {
			err = cliworker.ErrNoPermission
		} else {
			text, identity, err = permissions.PermissionText(ctx, workspace, user, req.Conversation, req.Permission)
		}
	} else {
		text, err = s.replies.ReplyText(ctx, workspace, user, req.Conversation, req.Entry, req.Index)
	}
	switch {
	case err == nil:
	case errors.Is(err, conversations.ErrNotFound), errors.Is(err, cliworker.ErrNoPermission):
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, "conversation not found")
		return "", "", false
	case errors.Is(err, conversations.ErrNoTranscript), errors.Is(err, conversations.ErrGone):
		apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeAgentOff, "the agent runtime isn't answering")
		return "", "", false
	case req.Permission != "" || !errors.Is(err, conversations.ErrNoReply):
		serverError(w, r, err)
		return "", "", false
	}
	if req.Permission != "" && engine == EngineAPI {
		return permissionNotice(language), identity, true
	}
	maxRunes := MaxRunes
	if req.Offset != nil {
		maxRunes = maxReplyRunes
	}
	if len(text) > maxReplyBytes {
		apierr.Write(w, http.StatusRequestEntityTooLarge, apierr.CodeSpeechReplyTooLong, "that reply is too long to read aloud", apierr.Params{"max": maxRunes})
		return "", "", false
	}
	text = Plain(text, language)
	switch {
	case text == "":
		apierr.Write(w, http.StatusNotFound, apierr.CodeSpeechReplyNotFound, "that message is not an agent reply with text")
		return "", "", false
	case utf8.RuneCountInString(text) > maxRunes:
		apierr.Write(w, http.StatusRequestEntityTooLarge, apierr.CodeSpeechReplyTooLong, "that reply is too long to read aloud", apierr.Params{"max": maxRunes})
		return "", "", false
	}
	return text, identity, true
}

func (s *Service) handleSynthesis(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	var req synthesisRequest
	if !readJSON(w, r, &req, maxRequest) {
		return
	}
	// The first request can keep the legacy JSON shape so older servers can play short replies.
	if req.Offset == nil && r.Header.Get("X-Speech-Parts") == "1" {
		first := 0
		req.Offset = &first
	}
	if !auth.ValidLocale(req.Language) || req.Index < 0 || req.Conversation < 1 || len(req.Permission) > 256 || (req.Permission == "" && req.Entry < 1) || (req.Permission != "" && (req.Entry != 0 || req.Index != 0)) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "conversation, entry, index and language are invalid")
		return
	}
	if !s.claim(u.ID) {
		apierr.Write(w, http.StatusTooManyRequests, apierr.CodeSpeechBusy, "a reply is already being made into speech for you: wait for it to finish")
		return
	}
	defer s.release(u.ID)
	select {
	case s.busy <- struct{}{}:
		defer func() { <-s.busy }()
	default:
		apierr.Write(w, http.StatusTooManyRequests, apierr.CodeSpeechServerBusy, "the server is making too many replies into speech at once: try again in a moment")
		return
	}
	language := req.Language
	if language == "" && s.language != nil {
		language = s.language(r, "")
	}
	st, err := s.load(r.Context(), m.WorkspaceID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	text, identity, ok := s.replyText(r.Context(), w, r, m.WorkspaceID, u.ID, req, language, st.engine)
	if !ok {
		return
	}
	whole := text
	next := 0
	digest := ""
	if req.Offset != nil {
		digestInput := whole
		if req.Permission != "" {
			digestInput = identity + "\x00" + whole
		}
		sum := sha256.Sum256([]byte(digestInput))
		digest = hex.EncodeToString(sum[:])
		if (*req.Offset > 0 && req.Digest != digest) || (*req.Offset == 0 && req.Digest != "") {
			apierr.Write(w, http.StatusConflict, apierr.CodeSpeechReplyChanged, "the reply changed: try again")
			return
		}
		runes := []rune(whole)
		if *req.Offset < 0 || *req.Offset >= len(runes) {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "invalid reply offset")
			return
		}
		end := min(*req.Offset+MaxRunes, len(runes))
		if end < len(runes) {
			segment := string(runes[*req.Offset:end])
			if i := strings.LastIndex(segment, "\n\n"); i > 0 {
				end = *req.Offset + utf8.RuneCountInString(segment[:i+2])
			}
			next = end
		}
		text = string(runes[*req.Offset:end])
	}
	engineName, engine, err := s.engine(m.WorkspaceID, st)
	if un, ok := unavailable(err); ok {
		apierr.Write(w, http.StatusServiceUnavailable, un.Code, un.Reason)
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	if s.beforeCall != nil {
		s.beforeCall()
	}
	if req.Permission != "" {
		current, currentIdentity, ok := s.replyText(r.Context(), w, r, m.WorkspaceID, u.ID, req, language, st.engine)
		if !ok {
			return
		}
		if current != whole || currentIdentity != identity {
			apierr.Write(w, http.StatusConflict, apierr.CodeSpeechReplyChanged, "the question changed: try again")
			return
		}
	}
	audio, held, err := s.speakUnderSettings(w, r, m.WorkspaceID, st, engine, text, language)
	if !held {
		return
	}
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		if un, ok := unavailable(err); ok {
			status := http.StatusServiceUnavailable
			if un.Code == apierr.CodeSpeechLanguageUnsupported {
				status = http.StatusUnprocessableEntity
			}
			apierr.Write(w, status, un.Code, un.Reason, un.Params)
			return
		}
		slog.Warn("speech: synthesis failed", "workspace", m.WorkspaceID, "engine", engineName, "err", err)
		if refused := egress.Refusal(err); refused != nil {
			apierr.Write(w, http.StatusBadGateway, apierr.CodeEgressRefused, "the text-to-speech API's endpoint is refused by the server's egress policy",
				apierr.Params{"host": refused.Host})
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			apierr.Write(w, http.StatusGatewayTimeout, apierr.CodeSpeechTimeout, "making the speech took too long; try again")
			return
		}
		apierr.Write(w, http.StatusBadGateway, apierr.CodeSpeechFailed, "the text-to-speech engine failed; the server log has the details")
		return
	}
	if api, ok := engine.(apiEngine); ok {
		s.recordUsage(r.Context(), u.ID, m.WorkspaceID, api)
	}
	again, againIdentity, ok := s.replyText(r.Context(), w, r, m.WorkspaceID, u.ID, req, language, st.engine)
	if !ok {
		return
	}
	if again != whole || againIdentity != identity {
		apierr.Write(w, http.StatusConflict, apierr.CodeSpeechReplyChanged, "the reply changed while it was being made into speech: try again")
		return
	}
	if req.Offset != nil {
		w.Header().Set("X-Speech-Digest", digest)
		w.Header().Set("X-Speech-Next", strconv.Itoa(next))
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(audio.Bytes)
}

func (s *Service) speakUnderSettings(w http.ResponseWriter, r *http.Request, workspaceID int64, built settings, engine Engine, text, language string) (Audio, bool, error) {
	s.settingsMu.RLock()
	defer s.settingsMu.RUnlock()
	if !s.settingsStillHold(r.Context(), w, r, workspaceID, built) {
		return Audio{}, false, nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.deadline)
	defer cancel()
	audio, err := engine.Speak(ctx, text, Options{Language: language})
	return audio, true, err
}

func (s *Service) settingsStillHold(ctx context.Context, w http.ResponseWriter, r *http.Request, workspaceID int64, built settings) bool {
	current, err := s.load(ctx, workspaceID)
	if s.afterSettingsRead != nil {
		s.afterSettingsRead()
	}
	if err != nil {
		serverError(w, r, err)
		return false
	}
	if built.same(current) {
		return true
	}
	if _, _, err := s.engine(workspaceID, current); err != nil {
		if un, ok := unavailable(err); ok {
			apierr.Write(w, http.StatusServiceUnavailable, un.Code, un.Reason)
			return false
		}
		serverError(w, r, err)
		return false
	}
	apierr.Write(w, http.StatusConflict, apierr.CodeSpeechSettingsChanged, "the spoken-reply settings changed while the reply was being made into speech: try again")
	return false
}

const maxRequest = 4 << 10

func readJSON(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		return true
	}
	if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
		apierr.Write(w, http.StatusRequestEntityTooLarge, apierr.CodeInvalidJSON, fmt.Sprintf("the request body is over %d bytes", limit))
		return false
	}
	apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
	return false
}

func serverError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	slog.Error("speech: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	apierr.Internal(w)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("speech: encode response", "err", err)
	}
}
