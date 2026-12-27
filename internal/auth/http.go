package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/ratelimit"
)

func (s *Service) Routes(mux *http.ServeMux) {
	mux.Handle("GET /api/setup", refuseTokens(s.handleSetupStatus))
	mux.Handle("POST /api/setup", refuseTokens(s.handleSetup))
	mux.Handle("POST /api/login", refuseTokens(s.handleLogin))
	mux.Handle("POST /api/logout", refuseTokens(s.handleLogout))
	mux.Handle("GET /api/me", s.RequireUser(http.HandlerFunc(s.handleMe)))
	mux.Handle("PATCH /api/me", s.RequireUser(http.HandlerFunc(s.handleUpdateMe)))
	mux.Handle("POST /api/workspaces", s.RequireUser(http.HandlerFunc(s.handleCreateWorkspace)))
	mux.Handle("PATCH /api/workspaces/{workspace}", s.RequireAdmin(http.HandlerFunc(s.handleUpdateWorkspace)))

	mux.Handle("GET /api/workspaces/{workspace}/members", AcceptTokens(s.RequireMember(http.HandlerFunc(s.handleMembers))))
	mux.Handle("PATCH /api/workspaces/{workspace}/members/{user}", s.RequireAdmin(http.HandlerFunc(s.handleSetRole)))
	mux.Handle("DELETE /api/workspaces/{workspace}/members/{user}", s.RequireAdmin(http.HandlerFunc(s.handleRemoveMember)))
	mux.Handle("GET /api/workspaces/{workspace}/invites", s.RequireAdmin(http.HandlerFunc(s.handleInvites)))
	mux.Handle("POST /api/workspaces/{workspace}/invites", s.RequireAdmin(http.HandlerFunc(s.handleCreateInvite)))
	mux.Handle("DELETE /api/workspaces/{workspace}/invites/{invite}", s.RequireAdmin(http.HandlerFunc(s.handleDeleteInvite)))
	mux.Handle("POST /api/invites/accept", refuseTokens(s.handleAcceptInvite))

	mux.Handle("GET /api/workspaces/{workspace}/tokens", s.RequireMember(http.HandlerFunc(s.handleTokens)))
	mux.Handle("POST /api/workspaces/{workspace}/tokens", s.RequireMember(http.HandlerFunc(s.handleCreateToken)))
	mux.Handle("DELETE /api/workspaces/{workspace}/tokens/{token}", s.RequireMember(http.HandlerFunc(s.handleDeleteToken)))
	mux.Handle("PATCH /api/workspaces/{workspace}/tokens/{token}", s.RequireMember(http.HandlerFunc(s.handleTokenScope)))

	s.pictureRoutes(mux)
	s.passwordRoutes(mux)
	s.disableRoutes(mux)
	s.deletionRoutes(mux)
	s.sessionRoutes(mux)
	s.twoFactorRoutes(mux)
	s.routesTwoFactorRequirement(mux)
	s.ssoRoutes(mux)
	s.desktopRoutes(mux)
	s.organizationRoutes(mux)
	s.organizationAdminRoutes(mux)
}

const (
	maxBody    = 64 << 10
	maxNameLen = 100
	maxEmail   = 254
)

type Me struct {
	HasPassword        bool         `json:"has_password"`
	PasswordLogin      bool         `json:"password_login"`
	User               MeUser       `json:"user"`
	Workspaces         []Membership `json:"workspaces" apitypes:"nonnull"`
	CanCreateWorkspace bool         `json:"can_create_workspace"`
	IsOperator         bool         `json:"is_operator"`
	IsOrgAdmin         bool         `json:"is_org_admin"`
	Computers          bool         `json:"computers"`
	Session            string       `json:"session"`
}

func (s *Service) writeMe(w http.ResponseWriter, r *http.Request, status int, u User) {
	reply, err := s.meOf(r, u)
	if err != nil {
		serverError(w, r, err)
		return
	}
	for _, ck := range (&http.Response{Header: w.Header()}).Cookies() {
		if ck.Name == s.cookieName() && ck.Value != "" {
			if reply.Session, err = s.sessionPublicID(r.Context(), ck.Value); err != nil {
				serverError(w, r, err)
				return
			}
		}
	}
	writeJSON(w, status, reply)
}

func (s *Service) sessionPublicID(ctx context.Context, token string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT s.public_id FROM sessions s WHERE s.token_hash = ? AND s.expires_at > ?`+sessionInPolicy,
		append([]any{hashToken(token), stamp(s.now())}, s.policyArgs(s.now())...)...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s *Service) SessionPublicID(r *http.Request) (string, error) {
	if _, isBearer := BearerToken(r); isBearer {
		return "", nil
	}
	token := s.sessionToken(r)
	if token == "" {
		return "", nil
	}
	return s.sessionPublicID(r.Context(), token)
}

func (s *Service) meOf(r *http.Request, u User) (Me, error) {
	ws, err := s.workspacesOf(r.Context(), u.ID)
	if err != nil {
		return Me{}, err
	}
	if err := s.markEnrolmentRequired(r.Context(), r, u.ID, ws); err != nil {
		return Me{}, err
	}
	locale, err := s.UserLocale(r.Context(), u.ID)
	if err != nil {
		return Me{}, err
	}
	zone, err := UserTimeZone(r.Context(), s.db, u.ID)
	if err != nil {
		return Me{}, err
	}
	can, err := s.mayCreateWorkspace(r.Context(), s.db, u.ID)
	if err != nil {
		return Me{}, err
	}
	operator, err := s.IsOperator(r.Context(), u.ID)
	if err != nil {
		return Me{}, err
	}
	_, orgAdmin, err := organizationOfAdmin(r.Context(), s.db, u.ID)
	if err != nil {
		return Me{}, err
	}
	var hasPassword bool
	var picture string
	if err := s.db.QueryRowContext(r.Context(), `SELECT u.password_hash != '', COALESCE(p.version, '')
  FROM users u LEFT JOIN profile_pictures p ON p.user_id = u.id WHERE u.id = ?`, u.ID).Scan(&hasPassword, &picture); err != nil {
		return Me{}, err
	}
	session := ""
	if token := s.sessionToken(r); token != "" {
		if _, isBearer := BearerToken(r); !isBearer {
			if session, err = s.sessionPublicID(r.Context(), token); err != nil {
				return Me{}, err
			}
		}
	}
	return Me{
		HasPassword:        hasPassword,
		PasswordLogin:      !s.opts.DisablePasswordLogin,
		User:               MeUser{User: u, Picture: picture, Locale: locale, TimeZone: zone},
		Workspaces:         ws,
		CanCreateWorkspace: can,
		IsOperator:         operator,
		IsOrgAdmin:         orgAdmin,
		Computers:          s.opts.Computers,
		Session:            session,
	}, nil
}

func (s *Service) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	needed, err := s.setupNeeded(r.Context())
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"needed": needed})
}

func (s *Service) handleSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email         string `json:"email"`
		Name          string `json:"name"`
		Password      string `json:"password"`
		WorkspaceName string `json:"workspace_name"`
		SetupToken    string `json:"setup_token"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	needed, err := s.setupNeeded(r.Context())
	if err != nil {
		serverError(w, r, err)
		return
	}
	if !needed {
		s.fail(w, r, errSetupDone)
		return
	}
	if !s.validSetupToken(req.SetupToken) {
		if s.setupDone.Load() {
			s.fail(w, r, errSetupDone)
			return
		}
		apierr.Write(w, http.StatusForbidden, apierr.CodeSetupToken, "the setup token is missing or wrong: the server prints it to its log at startup")
		return
	}
	email, ok := normalizeEmail(req.Email)
	name, workspace := strings.TrimSpace(req.Name), strings.TrimSpace(req.WorkspaceName)
	switch {
	case !ok:
		apierr.Write(w, http.StatusBadRequest, apierr.CodeEmailInvalid, "a valid email address is required")
		return
	case !validName(name):
		nameError(w)
		return
	case !validName(workspace):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeWorkspaceNameLength,
			fmt.Sprintf("a workspace name of 1 to %d characters is required", maxNameLen), apierr.Params{"max": maxNameLen})
		return
	}
	if e := checkPassword(req.Password); e != nil {
		apierr.WriteError(w, e)
		return
	}
	hash, err := s.hasher.hash(r.Context(), req.Password)
	if err != nil {
		serverError(w, r, err)
		return
	}
	u, token, err := s.setup(r.Context(), email, name, hash, workspace)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.setupDone.Store(true)
	slog.Info("first-run setup done", "user_id", u.ID)
	s.setSessionCookie(w, token)
	s.writeMe(w, r, http.StatusCreated, u)
}

func (s *Service) handleCreateWorkspace(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if !validName(name) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeWorkspaceNameLength,
			fmt.Sprintf("a workspace name of 1 to %d characters is required", maxNameLen), apierr.Params{"max": maxNameLen})
		return
	}
	m, err := s.createWorkspace(r.Context(), u.ID, name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	slog.Info("workspace created", "workspace_id", m.WorkspaceID, "user_id", u.ID)
	reply, err := s.meOf(r, u)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		Workspace Membership `json:"workspace"`
		Me
	}{m, reply})
}

func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.opts.DisablePasswordLogin {
		passwordLoginDisabled(w)
		return
	}
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	email, _ := normalizeEmail(req.Email)
	if email == "" || req.Password == "" {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeCredentialsRequired, "email and password are required")
		return
	}

	u, hash, err := s.userByEmail(r.Context(), email)
	known := err == nil
	if err != nil && !errors.Is(err, errNotFound) {
		serverError(w, r, err)
		return
	}
	ip := s.clientIP(r)
	limits := []struct {
		l   *ratelimit.Limiter
		key string
	}{
		{s.perIP, ip},
		{s.perAccountIP, email + "|" + ip},
		{s.perAccount, email},
	}
	for i, lim := range limits {
		if ok, wait := lim.l.Take(lim.key); !ok {
			for _, taken := range limits[:i] {
				taken.l.Give(taken.key)
			}
			tooMany(w, wait)
			return
		}
	}

	if !known || hash == "" {
		s.hasher.burn(r.Context(), req.Password)
		reason := "unknown_account"
		if known {
			reason = "no_password"
		}
		s.loginFailed(r, u.ID, reason)
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeWrongCredentials, "wrong email or password")
		return
	}
	refund := func() {
		for _, lim := range limits {
			lim.l.Give(lim.key)
		}
	}
	match, err := s.hasher.verify(r.Context(), req.Password, hash)
	if err != nil {
		refund()
		serverError(w, r, err)
		return
	}
	if !match {
		s.loginFailed(r, u.ID, "wrong_password")
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeWrongCredentials, "wrong email or password")
		return
	}
	refund()
	s.at("password-verified")

	disabled, err := s.isDisabled(r.Context(), s.db, u.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if disabled {
		s.loginFailed(r, u.ID, "account_disabled")
		accountDisabled(w)
		return
	}

	out, err := s.passwordSignIn(r.Context(), u.ID, hash)
	if errors.Is(err, errPasswordChanged) {
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeWrongCredentials, "wrong email or password")
		return
	}
	if errors.Is(err, errAccountDisabled) {
		s.loginFailed(r, u.ID, "account_disabled")
		accountDisabled(w)
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	if out.challenge != "" {
		writeChallenge(w, out)
		return
	}

	token := out.session
	if old := s.sessionToken(r); old != "" {
		if err := s.deleteSession(r.Context(), old); err != nil {
			slog.WarnContext(r.Context(), "auth: deleting the replaced session", "err", err)
		}
	}
	s.setSessionCookie(w, token)
	s.writeMe(w, r, http.StatusOK, u)
}

func (s *Service) loginFailed(r *http.Request, userID int64, reason string) {
	e := audit.Event{Action: audit.LoginFailed, Details: audit.Details{"method": "password", "reason": reason}}
	if userID != 0 {
		e.TargetType, e.Target = audit.TargetUser, userID
	}
	audit.Log(r.Context(), s.db, e)
}

func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Session string `json:"session"`
	}
	if r.ContentLength != 0 && !readJSON(w, r, &body) {
		return
	}
	if token := s.sessionToken(r); token != "" {
		if body.Session != "" {
			current, err := s.sessionPublicID(r.Context(), token)
			if err != nil {
				serverError(w, r, err)
				return
			}
			if current != "" && current != body.Session {
				apierr.Write(w, http.StatusConflict, apierr.CodeAccountChanged, "this browser's login is not the one this sign-out was for")
				return
			}
		}
		if err := s.endSession(r.Context(), token); err != nil {
			serverError(w, r, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleMe(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	s.writeMe(w, r, http.StatusOK, u)
}

func (s *Service) handleMembers(w http.ResponseWriter, r *http.Request) {
	m, _ := MembershipFrom(r.Context())
	members, err := s.members(r.Context(), m.WorkspaceID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if m.Role == RoleAdmin {
		if err := s.markTwoFactor(r.Context(), m.WorkspaceID, members); err != nil {
			serverError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string][]Member{"members": members})
}

func (s *Service) handleSetRole(w http.ResponseWriter, r *http.Request) {
	m, _ := MembershipFrom(r.Context())
	userID, ok := pathID(w, r, "user", apierr.CodeMemberNotFound, "member not found")
	if !ok {
		return
	}
	var req struct {
		Role Role `json:"role"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !req.Role.valid() {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `role must be "admin" or "member"`)
		return
	}
	if err := s.setRole(r.Context(), m.WorkspaceID, userID, req.Role); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleRemoveMember(w http.ResponseWriter, r *http.Request) {
	m, _ := MembershipFrom(r.Context())
	userID, ok := pathID(w, r, "user", apierr.CodeMemberNotFound, "member not found")
	if !ok {
		return
	}
	if err := s.removeMember(r.Context(), m.WorkspaceID, userID); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleInvites(w http.ResponseWriter, r *http.Request) {
	m, _ := MembershipFrom(r.Context())
	invites, err := s.pendingInvites(r.Context(), s.db, m.WorkspaceID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]Invite{"invites": invites})
}

func (s *Service) handleCreateInvite(w http.ResponseWriter, r *http.Request) {
	m, _ := MembershipFrom(r.Context())
	u, _ := UserFrom(r.Context())
	var req struct {
		Email     string `json:"email"`
		Role      Role   `json:"role"`
		SendEmail bool   `json:"send_email"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	email, ok := normalizeEmail(req.Email)
	if !ok {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeEmailInvalid, "a valid email address is required")
		return
	}
	if req.Role == "" {
		req.Role = RoleMember
	}
	if !req.Role.valid() {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `role must be "admin" or "member"`)
		return
	}
	var release func()
	if req.SendEmail {
		if !s.EmailLinks() {
			apierr.Write(w, http.StatusConflict, apierr.CodeMailNotConfigured,
				"emailing links isn't set up: send the invite link yourself")
			return
		}
		var wait time.Duration
		if release, wait = s.takeInviteMail(u.ID, email); release == nil {
			limited(w, wait, apierr.CodeTooManyInviteEmails, "too many invitations emailed: try again later")
			return
		}
	}
	inv, token, err := s.createInvite(r.Context(), m.WorkspaceID, u.ID, email, req.Role)
	if err != nil {
		if release != nil {
			release()
		}
		s.fail(w, r, err)
		return
	}
	reply := InviteCreated{Invite: inv, Token: token}
	if req.SendEmail {
		sent := s.emailInvite(r.Context(), m, u, inv, token)
		reply.EmailSent = &sent
	}
	writeJSON(w, http.StatusCreated, reply)
}

type InviteCreated struct {
	Invite
	Token     string `json:"token"`
	EmailSent *bool  `json:"email_sent,omitempty"`
}

func (s *Service) handleDeleteInvite(w http.ResponseWriter, r *http.Request) {
	m, _ := MembershipFrom(r.Context())
	id, ok := pathID(w, r, "invite", apierr.CodeInviteNotFound, "invite not found")
	if !ok {
		return
	}
	if err := s.deleteInvite(r.Context(), m.WorkspaceID, id); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleAcceptInvite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token    string `json:"token"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Token == "" || len(req.Token) > 128 {
		s.fail(w, r, errInviteInvalid)
		return
	}
	inv, err := s.inviteByToken(r.Context(), req.Token)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	u, loggedIn, err := s.currentUser(r)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if loggedIn {
		if !strings.EqualFold(u.Email, inv.email) {
			apierr.Write(w, http.StatusForbidden, apierr.CodeInviteOtherEmail, "this invite is for another email address")
			return
		}
		if err := s.acceptAsUser(r.Context(), inv, u.ID); err != nil {
			s.fail(w, r, err)
			return
		}
		s.writeMe(w, r, http.StatusOK, u)
		return
	}

	if s.opts.DisablePasswordLogin {
		passwordLoginDisabled(w)
		return
	}
	name := strings.TrimSpace(req.Name)
	if !validName(name) {
		nameError(w)
		return
	}
	if e := checkPassword(req.Password); e != nil {
		apierr.WriteError(w, e)
		return
	}
	switch _, _, err := s.userByEmail(r.Context(), inv.email); {
	case err == nil:
		s.fail(w, r, errEmailTaken)
		return
	case !errors.Is(err, errNotFound):
		serverError(w, r, err)
		return
	}
	hash, err := s.hasher.hash(r.Context(), req.Password)
	if err != nil {
		serverError(w, r, err)
		return
	}
	u, token, err := s.acceptAsNew(r.Context(), inv, name, hash)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.setSessionCookie(w, token)
	s.writeMe(w, r, http.StatusCreated, u)
}

func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	var status int
	var code apierr.Code
	var msg string
	var rate *workspaceRateError
	switch {
	case errors.Is(err, errSetupDone):
		status, code, msg = http.StatusConflict, apierr.CodeSetupDone, errSetupDone.Error()
	case errors.Is(err, errCreationRefused):
		status, code, msg = http.StatusForbidden, apierr.CodeWorkspaceCreation, errCreationRefused.Error()
	case errors.Is(err, errWorkspaceLimit):
		apierr.Write(w, http.StatusForbidden, apierr.CodeWorkspaceLimit, err.Error(), apierr.Params{"max": maxWorkspacesPerUser})
		return
	case errors.As(err, &rate):
		limited(w, rate.wait, apierr.CodeTooManyWorkspaces, rate.Error())
		return
	case errors.Is(err, errNoWorkspace):
		status, code, msg = http.StatusNotFound, apierr.CodeWorkspaceNotFound, errNoWorkspace.Error()
	case errors.Is(err, errOrgSelfGrant):
		status, code, msg = http.StatusForbidden, apierr.CodeOrgAdminSelfGrant, errOrgSelfGrant.Error()
	case errors.Is(err, errNoOrganization):
		status, code, msg = http.StatusNotFound, apierr.CodeOrganizationNotFound, errNoOrganization.Error()
	case errors.Is(err, errNotFound):
		status, code, msg = http.StatusNotFound, apierr.CodeNotFound, "not found"
	case errors.Is(err, errLastAdmin):
		status, code, msg = http.StatusConflict, apierr.CodeLastAdmin, errLastAdmin.Error()
	case errors.Is(err, errAlreadyMember):
		status, code, msg = http.StatusConflict, apierr.CodeAlreadyMember, errAlreadyMember.Error()
	case errors.Is(err, errEmailTaken):
		status, code, msg = http.StatusConflict, apierr.CodeInviteAccountExists,
			"an account with this email exists: log in, then accept the invite"
	case errors.Is(err, errInviteInvalid):
		status, code, msg = http.StatusNotFound, apierr.CodeInviteInvalid, errInviteInvalid.Error()
	case errors.Is(err, errWorkspaceSuspended):
		status, code, msg = http.StatusForbidden, apierr.CodeWorkspaceSuspended, errWorkspaceSuspended.Error()
	case errors.Is(err, errAccountDisabled):
		accountDisabled(w)
		return
	default:
		serverError(w, r, err)
		return
	}
	apierr.Write(w, status, code, msg)
}

func accountDisabled(w http.ResponseWriter) {
	apierr.Write(w, http.StatusForbidden, apierr.CodeAccountDisabled, errAccountDisabled.Error())
}

func passwordLoginDisabled(w http.ResponseWriter) {
	apierr.Write(w, http.StatusForbidden, apierr.CodePasswordLoginDisabled, "passwords are turned off: sign in with a provider")
}

func tooMany(w http.ResponseWriter, wait time.Duration) {
	limited(w, wait, apierr.CodeTooManyLogins, "too many login attempts: try again later")
}

func setRetryAfter(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
}

func pathID(w http.ResponseWriter, r *http.Request, name string, code apierr.Code, notFound string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		apierr.Write(w, http.StatusNotFound, code, notFound)
		return 0, false
	}
	return id, true
}

func normalizeEmail(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || len(s) > maxEmail {
		return s, false
	}
	addr, err := mail.ParseAddress(s)
	return s, err == nil && addr.Address == s
}

func validName(s string) bool {
	n := utf8.RuneCountInString(s)
	if n < 1 || n > maxNameLen {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' ||
			(r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069')
	})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body: one object expected")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		slog.Error("auth: encode response", "err", err)
		status, body = http.StatusInternalServerError, []byte(`{"error":"could not encode the response"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

func nameError(w http.ResponseWriter) {
	apierr.Write(w, http.StatusBadRequest, apierr.CodeNameLength,
		fmt.Sprintf("a name of 1 to %d characters is required", maxNameLen), apierr.Params{"max": maxNameLen})
}
