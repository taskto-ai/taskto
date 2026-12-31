package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/suspension"
)

const AccessTokenPrefix = "ttp_"

const (
	maxTokens       = 50
	tokenTouchEvery = time.Minute
)

type Token struct {
	Assistant         *AssistantGrant `json:"assistant,omitempty"`
	ID                int64           `json:"id"`
	WorkspaceID       int64           `json:"workspace_id"`
	Name              string          `json:"name"`
	CreatedAt         string          `json:"created_at"`
	ExpiresAt         *string         `json:"expires_at"`
	LastUsedAt        *string         `json:"last_used_at"`
	ReadConversations bool            `json:"read_conversations"`
	AuditRead         bool            `json:"audit_read"`
	FileTools         bool            `json:"file_tools"`
	AppControl        bool            `json:"app_control"`
	ScopeRevision     string          `json:"scope_revision"`

	madeBy string
}

func (t Token) Attribute(ctx context.Context, user int64) context.Context {
	return audit.WithSession(ctx, user, t.madeBy)
}

func TokenAgent(name string) string { return name + " (access token)" }

var (
	ErrTokenInvalid      = errors.New("the access token is unknown, revoked or expired")
	errAuditReadAdmin    = errors.New("only a workspace admin can make an access token with the audit:read scope")
	errFileToolsPlain    = "only a plain access token can use the cloud file tools: an audit:read token or an assistant's token never has them"
	errFileToolsNotPlain = errors.New(errFileToolsPlain)

	errAppControlPlain    = "only a plain access token can open screens and change settings: an audit:read token or an assistant's token never can"
	errAppControlNotPlain = errors.New(errAppControlPlain)
	errTooManyTokens      = fmt.Errorf("a member can have at most %d access tokens in a workspace: revoke one first", maxTokens)
)

const errTokensRefused = "access tokens can't be used here: this needs a login in the browser"

type (
	tokenKey         struct{}
	acceptsTokensKey struct{}
	auditRouteKey    struct{}
)

func TokenFrom(ctx context.Context) (Token, bool) {
	t, ok := ctx.Value(tokenKey{}).(Token)
	return t, ok
}

func AcceptTokens(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), acceptsTokensKey{}, true)))
	})
}

func AcceptAuditTokens(next http.Handler) http.Handler {
	return AcceptTokens(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), auditRouteKey{}, true)))
	}))
}

func BearerToken(r *http.Request) (string, bool) {
	scheme, value, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	value = strings.TrimSpace(value)
	return value, strings.HasPrefix(value, AccessTokenPrefix)
}

func refuseTokens(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := BearerToken(r); ok {
			apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, errTokensRefused)
			return
		}
		next(w, r)
	})
}

var liveToken = `FROM access_tokens t JOIN users u ON u.id = t.user_id
		WHERE (t.expires_at IS NULL OR t.expires_at > ?) AND t.created_at > ?
		  AND u.disabled_at IS NULL
		  AND ` + suspension.NotSuspendedSQL(`t.workspace_id`) + `
		  AND EXISTS (SELECT 1 FROM memberships m WHERE m.workspace_id = t.workspace_id AND m.user_id = t.user_id)`

func (s *Service) CanReadConversations(ctx context.Context, user int64, t Token) (bool, error) {
	var allowed bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 `+liveToken+`
		AND t.id = ? AND t.workspace_id = ? AND t.user_id = ? AND t.scope_revision = ? AND t.read_conversations = 1)`,
		append(s.liveTokenArgs(s.now()), t.ID, t.WorkspaceID, user, t.ScopeRevision)...).Scan(&allowed)
	return allowed, err
}

func (s *Service) TokenUser(ctx context.Context, raw string) (User, Token, error) {
	u, t, err := s.LookupToken(ctx, raw)
	if err != nil {
		return User{}, Token{}, err
	}
	s.RecordTokenUse(ctx, u, &t, raw)
	return u, t, nil
}

func (s *Service) LookupToken(ctx context.Context, raw string) (User, Token, error) {
	if !strings.HasPrefix(raw, AccessTokenPrefix) || len(raw) > 128 {
		return User{}, Token{}, ErrTokenInvalid
	}
	now := s.now()
	var u User
	var t Token
	err := s.db.QueryRowContext(ctx, `
		SELECT t.id, t.workspace_id, t.name, t.created_at, t.expires_at, t.last_used_at, t.read_conversations, t.audit_read, t.file_tools, t.app_control, t.scope_revision, t.assistant, coalesce(t.made_by, ''), u.id, u.email, u.name
		`+liveToken+` AND t.token_hash = ?`,
		append(s.liveTokenArgs(now), hashToken(raw))...).
		Scan(&t.ID, &t.WorkspaceID, &t.Name, &t.CreatedAt, &t.ExpiresAt, &t.LastUsedAt, &t.ReadConversations, &t.AuditRead, &t.FileTools, &t.AppControl, &t.ScopeRevision, &t.Assistant, &t.madeBy, &u.ID, &u.Email, &u.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, Token{}, ErrTokenInvalid
	}
	if err != nil {
		return User{}, Token{}, err
	}
	return u, t, nil
}

func (s *Service) RecordTokenUse(ctx context.Context, u User, t *Token, raw string) {
	now := s.now()
	if t.LastUsedAt != nil && *t.LastUsedAt > stamp(now.Add(-tokenTouchEvery)) {
		return
	}
	used, err := s.touchToken(ctx, u.ID, *t, hashToken(raw), now)
	if err != nil {
		slog.WarnContext(ctx, "auth: recording an access token's use", "token_id", t.ID, "err", err)
	} else if used != "" {
		t.LastUsedAt = &used
	}
}

func (s *Service) touchToken(ctx context.Context, user int64, t Token, hash string, now time.Time) (string, error) {
	used := stamp(now)
	var advanced bool
	err := s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE access_tokens SET last_used_at = ?
			WHERE id = ? AND token_hash = ? AND user_id = ? AND workspace_id = ?
			  AND (last_used_at IS NULL OR last_used_at <= ?)`,
			used, t.ID, hash, user, t.WorkspaceID, stamp(now.Add(-tokenTouchEvery)))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		advanced = true
		return audit.Record(ctx, tx, audit.Event{Workspace: t.WorkspaceID, Actor: user, Action: audit.AccessTokenUsed,
			TargetType: audit.TargetAccessToken, Target: t.ID, TargetCreated: t.CreatedAt})
	})
	if err != nil || !advanced {
		return "", err
	}
	return used, nil
}

func (s *Service) tokenRequest(w http.ResponseWriter, r *http.Request, raw string) (User, *Token, bool) {
	if accepts, _ := r.Context().Value(acceptsTokensKey{}).(bool); !accepts {
		apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, errTokensRefused)
		return User{}, nil, false
	}
	u, t, err := s.LookupToken(r.Context(), raw)
	if errors.Is(err, ErrTokenInvalid) {
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeTokenInvalid, ErrTokenInvalid.Error())
		return User{}, nil, false
	}
	if err != nil {
		serverError(w, r, err)
		return User{}, nil, false
	}
	if t.Assistant != nil {
		apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, errTokensRefused)
		return User{}, nil, false
	}
	onAuditRoute, _ := r.Context().Value(auditRouteKey{}).(bool)
	switch {
	case t.AuditRead && !onAuditRoute:
		apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, errTokensRefused)
		return User{}, nil, false
	case onAuditRoute && !t.AuditRead:
		apierr.Write(w, http.StatusForbidden, apierr.CodeAuditScopeRequired, "this access token doesn't have the audit:read scope")
		return User{}, nil, false
	}
	s.RecordTokenUse(r.Context(), u, &t, raw)
	return u, &t, true
}

func (s *Service) handleTokens(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	m, _ := MembershipFrom(r.Context())
	tokens, err := s.tokensOf(r.Context(), m.WorkspaceID, u.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, TokenList{Tokens: tokens, MaxDays: s.tokenMaxDays()})
}

func (s *Service) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	m, _ := MembershipFrom(r.Context())
	var req struct {
		Assistant         *AssistantGrant `json:"assistant"`
		Name              string          `json:"name"`
		ExpiresAt         *string         `json:"expires_at"`
		ReadConversations bool            `json:"read_conversations"`
		AuditRead         bool            `json:"audit_read"`
		FileTools         *bool           `json:"file_tools"`
		AppControl        bool            `json:"app_control"`
	}
	if !readJSON(w, r, &req) || !req.Assistant.valid(w) {
		return
	}
	if req.AuditRead && (req.ReadConversations || req.Assistant != nil) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "an audit:read token holds no other scope")
		return
	}
	plain := !req.AuditRead && req.Assistant == nil
	fileTools := plain
	if req.FileTools != nil {
		if *req.FileTools && !plain {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, errFileToolsPlain)
			return
		}
		fileTools = *req.FileTools
	}
	if req.AppControl && !plain {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, errAppControlPlain)
		return
	}
	name := strings.TrimSpace(req.Name)
	if !validName(name) {
		nameError(w)
		return
	}
	var expires *string
	if req.ExpiresAt != nil {
		at, err := time.Parse(time.RFC3339, *req.ExpiresAt)
		if err != nil || !at.After(s.now()) {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeTokenExpiryInvalid,
				"expires_at must be a time in the future, in RFC 3339 (like 2027-01-31T00:00:00Z)")
			return
		}
		e := stamp(at)
		expires = &e
	}
	t, token, err := s.createToken(r.Context(), s.sessionToken(r), m.WorkspaceID, u.ID, name, expires, tokenScopes{readConversations: req.ReadConversations, auditRead: req.AuditRead, fileTools: fileTools, appControl: req.AppControl}, req.Assistant)
	if err != nil {
		tokenCreationError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, TokenCreated{Token: t, Secret: token})
}

func tokenCreationError(w http.ResponseWriter, r *http.Request, err error) {
	var over tokenOverLimit
	if errors.As(err, &over) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeTokenExpiryOverLimit, err.Error(), apierr.Params{"max_days": over.days})
		return
	}
	if errors.Is(err, errSessionGone) {
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeNotLoggedIn, "log in first")
		return
	}
	if errors.Is(err, errAuditReadAdmin) {
		apierr.Write(w, http.StatusForbidden, apierr.CodeAdminOnly, err.Error())
		return
	}
	if errors.Is(err, errAssistantAdmin) {
		apierr.Write(w, http.StatusForbidden, apierr.CodeAdminOnly, err.Error())
		return
	}
	if errors.Is(err, errAssistantOperator) {
		apierr.Write(w, http.StatusForbidden, apierr.CodeOperatorOnly, err.Error())
		return
	}
	if errors.Is(err, errTooManyTokens) {
		apierr.Write(w, http.StatusConflict, apierr.CodeTooManyTokens, err.Error(), apierr.Params{"max": maxTokens})
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
}

type TokenList struct {
	Tokens  []Token `json:"tokens"`
	MaxDays *int64  `json:"max_days"`
}

type TokenCreated struct {
	Token
	Secret string `json:"token"`
}

func (s *Service) handleDeleteToken(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	m, _ := MembershipFrom(r.Context())
	id, ok := pathID(w, r, "token", apierr.CodeTokenNotFound, "token not found")
	if !ok {
		return
	}
	err := s.write(r.Context(), func(tx *sql.Tx) error {
		var created string
		err := tx.QueryRowContext(r.Context(), `DELETE FROM access_tokens WHERE id = ? AND workspace_id = ? AND user_id = ? RETURNING created_at`,
			id, m.WorkspaceID, u.ID).Scan(&created)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(r.Context(), tx, audit.Event{Workspace: m.WorkspaceID, Action: audit.AccessTokenRevoked,
			TargetType: audit.TargetAccessToken, Target: id, TargetCreated: created})
	})
	if errors.Is(err, errNotFound) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeTokenNotFound, "token not found")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type tokenScopes struct {
	readConversations, auditRead, fileTools, appControl bool
}

func (s *Service) createToken(ctx context.Context, session string, workspaceID, userID int64, name string, expires *string, scopes tokenScopes, grant *AssistantGrant) (Token, string, error) {
	secret, _ := newToken()
	return s.issueToken(ctx, session, workspaceID, userID, name, expires, scopes, grant, AccessTokenPrefix+secret)
}

func (s *Service) issueToken(ctx context.Context, session string, workspaceID, userID int64, name string, expires *string, scopes tokenScopes, grant *AssistantGrant, token string) (Token, string, error) {
	readConversations, auditRead := scopes.readConversations, scopes.auditRead
	fileTools := scopes.fileTools && !auditRead && grant == nil
	appControl := scopes.appControl && !auditRead && grant == nil
	now := s.now()
	if err := s.checkTokenExpiry(expires, now); err != nil {
		return Token{}, "", err
	}
	t := Token{Assistant: grant, WorkspaceID: workspaceID, Name: name, CreatedAt: stamp(now), ExpiresAt: expires,
		ReadConversations: readConversations, AuditRead: auditRead, FileTools: fileTools, AppControl: appControl, ScopeRevision: newPublicID()}
	s.at("token-requested")
	err := s.write(ctx, func(tx *sql.Tx) error {
		madeBy, err := s.callerSession(ctx, tx, userID, session)
		if err != nil {
			return err
		}
		if err := grant.authorize(ctx, tx, workspaceID, userID); err != nil {
			return err
		}
		if auditRead {
			var admin bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memberships WHERE workspace_id = ? AND user_id = ? AND role = ?)`,
				workspaceID, userID, RoleAdmin).Scan(&admin); err != nil {
				return err
			}
			if !admin {
				return errAuditReadAdmin
			}
		}
		if err := EndAccessTokensOutside(ctx, tx, []time.Duration{s.accessTokenMaxAge()}, now); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM access_tokens WHERE workspace_id = ? AND user_id = ?`,
			workspaceID, userID).Scan(&n); err != nil {
			return err
		}
		if n >= maxTokens {
			return errTooManyTokens
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO access_tokens (user_id, workspace_id, name, token_hash, created_at, expires_at, read_conversations, audit_read, file_tools, app_control, scope_revision, assistant, made_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, userID, workspaceID, name, hashToken(token), t.CreatedAt, expires, t.ReadConversations, t.AuditRead, t.FileTools, t.AppControl, t.ScopeRevision, grant, madeBy)
		if err != nil {
			return err
		}
		if t.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		d := grant.details(readConversations)
		d["expires"] = expires != nil
		d["file_tools"] = fileTools
		d["app_control"] = appControl
		if auditRead {
			d["audit_read"] = true
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Actor: userID, Action: audit.AccessTokenCreated,
			TargetType: audit.TargetAccessToken, Target: t.ID, TargetCreated: t.CreatedAt, Details: d})
	})
	if err != nil {
		return Token{}, "", err
	}
	return t, token, nil
}

func (s *Service) tokensOf(ctx context.Context, workspaceID, userID int64) ([]Token, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, workspace_id, name, created_at, expires_at, last_used_at, read_conversations, audit_read, file_tools, app_control, scope_revision, assistant
		FROM access_tokens WHERE workspace_id = ? AND user_id = ? AND created_at > ? ORDER BY id`, workspaceID, userID, s.liveTokenArgs(s.now())[1])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []Token{}
	for rows.Next() {
		var t Token
		if err := rows.Scan(&t.ID, &t.WorkspaceID, &t.Name, &t.CreatedAt, &t.ExpiresAt, &t.LastUsedAt, &t.ReadConversations, &t.AuditRead, &t.FileTools, &t.AppControl, &t.ScopeRevision, &t.Assistant); err != nil {
			return nil, err
		}
		all = append(all, t)
	}
	return all, rows.Err()
}

func (s *Service) handleTokenScope(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u, _ := UserFrom(ctx)
	m, _ := MembershipFrom(ctx)
	id, ok := pathID(w, r, "token", apierr.CodeTokenNotFound, "token not found")
	if !ok {
		return
	}
	var req struct {
		Assistant         *AssistantGrant `json:"assistant"`
		ReadConversations *bool           `json:"read_conversations"`
		FileTools         *bool           `json:"file_tools"`
		AppControl        *bool           `json:"app_control"`
		ScopeRevision     string          `json:"scope_revision"`
		Password          string          `json:"password"`
		Code              string          `json:"code"`
	}
	if !readJSON(w, r, &req) || !req.Assistant.valid(w) {
		return
	}
	if req.ReadConversations == nil || req.ScopeRevision == "" {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "read_conversations and scope_revision are required")
		return
	}
	if req.Assistant != nil && req.FileTools != nil && *req.FileTools {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, errFileToolsPlain)
		return
	}
	if req.Assistant != nil && req.AppControl != nil && *req.AppControl {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, errAppControlPlain)
		return
	}
	change := func(ctx context.Context, tx *sql.Tx, proved bool) error {
		if err := req.Assistant.authorize(ctx, tx, m.WorkspaceID, u.ID); err != nil {
			return err
		}
		var before heldScope
		err := tx.QueryRowContext(ctx, `SELECT read_conversations, file_tools, app_control, assistant FROM access_tokens
			WHERE id = ? AND workspace_id = ? AND user_id = ? AND scope_revision = ? AND audit_read = 0`,
			id, m.WorkspaceID, u.ID, req.ScopeRevision).Scan(&before.readConversations, &before.fileTools, &before.appControl, &before.assistant)
		if err != nil {
			return err
		}
		assistant := before.assistant != nil
		if assistant && req.FileTools != nil && *req.FileTools {
			return errFileToolsNotPlain
		}
		if assistant && req.AppControl != nil && *req.AppControl {
			return errAppControlNotPlain
		}
		if before.keptBy(*req.ReadConversations, req.FileTools, req.AppControl, req.Assistant) {
			return nil
		}
		if !proved && before.widenedBy(*req.ReadConversations, req.FileTools, req.AppControl, req.Assistant) {
			return errTokenReauth
		}
		var created string
		var grant *AssistantGrant
		var fileTools, appControl bool
		err = tx.QueryRowContext(ctx, `
			UPDATE access_tokens SET read_conversations = ?, scope_revision = ?, assistant = coalesce(?, assistant),
			  file_tools = CASE WHEN ? IS NULL AND assistant IS NULL THEN coalesce(?, file_tools) ELSE 0 END,
			  app_control = CASE WHEN ? IS NULL AND assistant IS NULL THEN coalesce(?, app_control) ELSE 0 END
			WHERE id = ? AND workspace_id = ? AND user_id = ? AND scope_revision = ? AND audit_read = 0
			RETURNING created_at, assistant, file_tools, app_control`, *req.ReadConversations, newPublicID(), req.Assistant, req.Assistant, req.FileTools,
			req.Assistant, req.AppControl, id, m.WorkspaceID, u.ID, req.ScopeRevision).Scan(&created, &grant, &fileTools, &appControl)
		if err != nil {
			return err
		}
		d := grant.details(*req.ReadConversations)
		d["file_tools"] = fileTools
		d["app_control"] = appControl
		return audit.Record(ctx, tx, audit.Event{Workspace: m.WorkspaceID, Action: audit.AccessTokenScopeChanged,
			TargetType: audit.TargetAccessToken, Target: id, TargetCreated: created, Details: d})
	}
	err := s.write(ctx, func(tx *sql.Tx) error { return change(ctx, tx, false) })
	if errors.Is(err, errTokenReauth) && (req.Password != "" || !s.hasPassword(ctx, u.ID)) {
		var done bool
		done, err = s.Reauthenticate(w, r, req.Password, req.Code, func(ctx context.Context, tx *sql.Tx, _ int64) error { return change(ctx, tx, true) })
		if err == nil && !done {
			return
		}
	}
	if errors.Is(err, errTokenReauth) {
		apierr.Write(w, http.StatusForbidden, apierr.CodeAccessReauth, err.Error())
		return
	}
	if errors.Is(err, errAssistantAdmin) {
		apierr.Write(w, http.StatusForbidden, apierr.CodeAdminOnly, err.Error())
		return
	}
	if errors.Is(err, errAssistantOperator) {
		apierr.Write(w, http.StatusForbidden, apierr.CodeOperatorOnly, err.Error())
		return
	}
	if errors.Is(err, errFileToolsNotPlain) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, errFileToolsPlain)
		return
	}
	if errors.Is(err, errAppControlNotPlain) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, errAppControlPlain)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeTokenNotFound, "token revision not found")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
