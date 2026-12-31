package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/hostaddr"
	"taskto.ai/taskto/internal/mail"
	"taskto.ai/taskto/internal/ratelimit"
	"taskto.ai/taskto/internal/retention"
	"taskto.ai/taskto/internal/serverkey"
)

type Options struct {
	InsecureCookies      bool
	SessionTTL           time.Duration
	SessionIdleTimeout   time.Duration
	AccessTokenMaxAge    time.Duration
	InviteTTL            time.Duration
	ResetTTL             time.Duration
	AccountDeletionGrace time.Duration
	HashParams           Params
	SetupToken           string
	TrustedProxies       []netip.Prefix
	SSO                  []SSOProvider
	PublicURL            string
	SignInHosts          hostaddr.List
	SignInHostCheck      string
	DisablePasswordLogin bool
	WorkspaceCreation    string
	Key                  *serverkey.Key
	Mail                 *mail.Service
	Computers            bool
}

const (
	CreateByAdmins = "admins"
	CreateByAnyone = "anyone"
	CreateByNobody = "off"
)

const (
	ipAttempts           = 30
	accountAndIPAttempts = 10
	accountAttempts      = 100
	attemptWindow        = 15 * time.Minute
)

type Service struct {
	db                *sql.DB
	opts              Options
	now               func() time.Time
	hasher            *hasher
	publicationHasher *hasher

	setupHash []byte
	setupDone atomic.Bool
	creation  atomic.Pointer[string]
	grace     atomic.Int64
	lifetime  atomic.Int64
	idle      atomic.Int64

	tokenMaxAge atomic.Int64
	graceRead   atomic.Pointer[retention.GraceReader]

	afterCreationCheck func()

	perIP        *ratelimit.Limiter
	perAccountIP *ratelimit.Limiter
	perAccount   *ratelimit.Limiter

	codePerIP        *ratelimit.Limiter
	codePerAccountIP *ratelimit.Limiter
	codePerAccount   *ratelimit.Limiter

	key            *serverkey.Key
	desktopPerIP   *ratelimit.Limiter
	desktopPerUser *ratelimit.Limiter

	resetPerIP    *ratelimit.Limiter
	resetPerEmail *ratelimit.Limiter
	resetStarts   *bucket
	mailSlots     chan struct{}
	mailWork      sync.WaitGroup
	workCtx       context.Context
	stopWork      context.CancelFunc

	invitePerAdmin     *ratelimit.Limiter
	invitePerRecipient *ratelimit.Limiter

	sso *sso

	hosts signInHosts

	live liveWatches

	hook func(point string)

	deletions DeletionScheduler

	memberHooks       []MemberHook
	activatedHooks    []MemberHook
	zoneHooks         []TimeZoneHook
	explicitZoneHooks []TimeZoneHook
	enabledHooks      []TimeZoneHook
	endedHooks        []func(userID int64)
	removedHooks      []func(userID int64)
	nodesHooks        []func(nodeIDs []int64)
	foundHooks        []SignInFoundHook
}

func (s *Service) at(point string) {
	if s.hook != nil {
		s.hook(point)
	}
}

type MemberHook func(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) error

type SignInFoundHook func(ctx context.Context, tx *sql.Tx, userID, foundID int64) error

func (s *Service) OnSignInFound(h SignInFoundHook) { s.foundHooks = append(s.foundHooks, h) }

func (s *Service) OnMemberAdded(h MemberHook) { s.memberHooks = append(s.memberHooks, h) }

func (s *Service) OnAccountEnded(h func(userID int64)) { s.endedHooks = append(s.endedHooks, h) }

func (s *Service) OnMembershipRemoved(h func(userID int64)) {
	s.removedHooks = append(s.removedHooks, h)
}

func (s *Service) OnNodesEnded(h func(nodeIDs []int64)) { s.nodesHooks = append(s.nodesHooks, h) }

func (s *Service) nodesEnded(nodeIDs []int64) {
	if len(nodeIDs) == 0 {
		return
	}
	for _, h := range s.nodesHooks {
		h(nodeIDs)
	}
}

func (s *Service) accountEnded(userID int64) {
	for _, h := range s.endedHooks {
		h(userID)
	}
}

func (s *Service) membershipRemoved(userID int64) {
	for _, h := range s.removedHooks {
		h(userID)
	}
}

func New(sqlDB *sql.DB, opts Options) *Service {
	if opts.SessionTTL == 0 {
		opts.SessionTTL = 30 * 24 * time.Hour
	}
	if opts.InviteTTL == 0 {
		opts.InviteTTL = 7 * 24 * time.Hour
	}
	if opts.ResetTTL == 0 {
		opts.ResetTTL = 24 * time.Hour
	}
	s := &Service{
		db: sqlDB, opts: opts, now: time.Now,
		hasher: newHasher(opts.HashParams), publicationHasher: newHasher(opts.HashParams),
	}
	s.SetWorkspaceCreation(opts.WorkspaceCreation)
	s.SetAccountDeletionGrace(opts.AccountDeletionGrace)
	s.SetSessionPolicy(SessionPolicy{Lifetime: opts.SessionTTL, Idle: opts.SessionIdleTimeout})
	s.SetAccessTokenMaxAge(opts.AccessTokenMaxAge)
	s.hosts.address, s.hosts.own = opts.PublicURL, hostaddr.Own(opts.PublicURL, opts.SignInHosts)
	s.SetSignInHostCheck(opts.SignInHostCheck)
	if opts.SetupToken != "" {
		sum := sha256.Sum256([]byte(opts.SetupToken))
		s.setupHash = sum[:]
	}
	now := func() time.Time { return s.now() }
	s.perIP = ratelimit.New(ipAttempts, attemptWindow, now)
	s.perAccountIP = ratelimit.New(accountAndIPAttempts, attemptWindow, now)
	s.perAccount = ratelimit.New(accountAttempts, attemptWindow, now)
	s.codePerIP = ratelimit.New(codeIPAttempts, attemptWindow, now)
	s.codePerAccountIP = ratelimit.New(codeAccountAndIPAttempts, attemptWindow, now)
	s.codePerAccount = ratelimit.New(codeAccountAttempts, attemptWindow, now)
	s.desktopPerIP = ratelimit.New(desktopAttempts, attemptWindow, now)
	s.desktopPerUser = ratelimit.New(desktopAttempts, attemptWindow, now)
	s.key = opts.Key
	s.resetPerIP = ratelimit.New(resetIPAttempts, resetWindow, now)
	s.resetPerEmail = ratelimit.New(resetEmailAttempts, resetWindow, now)
	s.resetStarts = newBucket(resetStartBurst, resetStartEvery, now)
	s.mailSlots = make(chan struct{}, mailConcurrency)
	s.workCtx, s.stopWork = context.WithCancel(context.Background())
	s.invitePerAdmin = ratelimit.New(inviteAdminAttempts, inviteWindow, now)
	s.invitePerRecipient = ratelimit.New(inviteRecipientAttempts, inviteWindow, now)
	s.sso = newSSO(opts.SSO, now)
	return s
}

func (s *Service) cookieName() string {
	if s.opts.InsecureCookies {
		return "taskto_session"
	}
	return "__Host-taskto_session"
}

func (s *Service) setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, s.sessionCookie(token, int(s.sessionLifetime()/time.Second)))
}

func (s *Service) sessionCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     s.cookieName(),
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   !s.opts.InsecureCookies,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
}

func (s *Service) sessionToken(r *http.Request) string {
	if s.hosts.refuses(r.Host) {
		return ""
	}
	return s.cookieToken(r)
}

func (s *Service) cookieToken(r *http.Request) string {
	c, err := r.Cookie(s.cookieName())
	if err != nil {
		return ""
	}
	return c.Value
}

func (s *Service) currentUser(r *http.Request) (User, bool, error) {
	return s.browserUser(r, true)
}

func (s *Service) browserUser(r *http.Request, touch bool) (u User, ok bool, err error) {
	token := s.sessionToken(r)
	if token == "" {
		return User{}, false, nil
	}
	u, err = s.lookupSessionUser(r.Context(), token, touch)
	switch {
	case errors.Is(err, errNotFound):
		return User{}, false, nil
	case err != nil:
		return User{}, false, err
	}
	s.hosts.note(r.Host)
	return u, true, nil
}

// PublicationUser accepts browser sessions only, never bearer credentials.
func (s *Service) PublicationUser(r *http.Request) (User, bool, error) {
	scheme, _, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if strings.EqualFold(scheme, "Bearer") {
		return User{}, false, nil
	}
	return s.browserUser(r, false)
}

func (s *Service) PublicationUserTx(ctx context.Context, tx *sql.Tx, r *http.Request) (int64, error) {
	scheme, _, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	token := s.sessionToken(r)
	if strings.EqualFold(scheme, "Bearer") || token == "" {
		return 0, nil
	}
	var id int64
	err := tx.QueryRowContext(ctx, `
		SELECT s.user_id FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ? AND u.disabled_at IS NULL`+sessionInPolicy,
		append([]any{hashToken(token), stamp(s.now())}, s.policyArgs(s.now())...)...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func (s *Service) SessionID(r *http.Request) (id int64, ok bool, err error) {
	token := s.sessionToken(r)
	if token == "" {
		return 0, false, nil
	}
	err = s.db.QueryRowContext(r.Context(), `SELECT s.id FROM sessions s WHERE s.token_hash = ? AND s.expires_at > ?`+sessionInPolicy,
		append([]any{hashToken(token), stamp(s.now())}, s.policyArgs(s.now())...)...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

type (
	userKey       struct{}
	membershipKey struct{}
)

func WithCaller(ctx context.Context, u User, m Membership) context.Context {
	ctx = audit.WithActor(context.WithValue(ctx, userKey{}, u), u.ID)
	return context.WithValue(ctx, membershipKey{}, m)
}

func actingAs(ctx context.Context, u User, t *Token) context.Context {
	ctx = audit.WithActor(context.WithValue(ctx, userKey{}, u), u.ID)
	if t != nil {
		return t.Attribute(ctx, u.ID)
	}
	return audit.WithSession(ctx, u.ID, u.session)
}

func UserFrom(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(userKey{}).(User)
	return u, ok
}

func MembershipFrom(ctx context.Context) (Membership, bool) {
	m, ok := ctx.Value(membershipKey{}).(Membership)
	return m, ok
}

func (s *Service) authenticate(w http.ResponseWriter, r *http.Request) (u User, t *Token, ok bool) {
	if raw, isToken := BearerToken(r); isToken {
		return s.tokenRequest(w, r, raw)
	}
	u, ok, err := s.currentUser(r)
	if err != nil {
		serverError(w, r, err)
		return User{}, nil, false
	}
	if !ok && s.hosts.refuses(r.Host) {
		writeSignInHost(w, http.StatusUnauthorized, s.hosts.refusal(r.Host))
		return User{}, nil, false
	}
	if !ok {
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeNotLoggedIn, "log in first")
		return User{}, nil, false
	}
	return u, nil, true
}

func (s *Service) RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, t, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		ctx := actingAs(r.Context(), u, t)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Service) RequireMember(next http.Handler) http.Handler {
	return s.requireRole(next, false, false)
}

func (s *Service) RequireAdmin(next http.Handler) http.Handler {
	return s.requireRole(next, true, false)
}

func (s *Service) RequireAdminWhileSuspended(next http.Handler) http.Handler {
	return s.requireRole(next, true, true)
}

func (s *Service) RequireOperator(next http.Handler) http.Handler {
	return s.RequireAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := UserFrom(r.Context())
		ok, err := s.IsOperator(r.Context(), u.ID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		if !ok {
			apierr.Write(w, http.StatusForbidden, apierr.CodeOperatorOnly, "only the server's operator can do this")
			return
		}
		next.ServeHTTP(w, r)
	}))
}

func (s *Service) RequireOperatorOverWorkspace(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, t, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		setup, err := s.operatorMembership(r.Context(), u.ID)
		if errors.Is(err, errNotFound) {
			apierr.Write(w, http.StatusForbidden, apierr.CodeOperatorOnly, "only the server's operator can do this")
			return
		}
		if err != nil {
			serverError(w, r, err)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("workspace"), 10, 64)
		if err != nil {
			apierr.Write(w, http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")
			return
		}
		var exists bool
		if err := s.db.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM workspaces WHERE id = ?)`, id).Scan(&exists); err != nil {
			serverError(w, r, err)
			return
		}
		if !exists {
			apierr.Write(w, http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")
			return
		}
		if gated, err := s.gatedRequest(r, setup, u.ID, false); err != nil {
			serverError(w, r, err)
			return
		} else if gated {
			writeEnrolmentRequired(w)
			return
		}
		ctx := actingAs(r.Context(), u, t)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Service) operatorMembership(ctx context.Context, userID int64) (Membership, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT m.workspace_id FROM memberships m JOIN workspaces w ON w.id = m.workspace_id
		WHERE m.user_id = ? AND m.role = ? AND w.is_setup = 1`, userID, RoleAdmin).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Membership{}, errNotFound
	}
	if err != nil {
		return Membership{}, err
	}
	return s.membership(ctx, id, userID)
}

func (s *Service) IsOperator(ctx context.Context, userID int64) (bool, error) {
	return isOperator(ctx, s.db, userID)
}

func OperatorCheck(db *sql.DB) func(ctx context.Context, userID int64) (bool, error) {
	return func(ctx context.Context, userID int64) (bool, error) { return isOperator(ctx, db, userID) }
}

func IsOperatorIn(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, userID int64) (bool, error) {
	return isOperator(ctx, q, userID)
}

func isOperator(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, userID int64) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships m JOIN workspaces w ON w.id = m.workspace_id
		WHERE m.user_id = ? AND m.role = ? AND w.is_setup = 1)`, userID, RoleAdmin).Scan(&ok)
	return ok, err
}

func (s *Service) requireRole(next http.Handler, admin, whileSuspended bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, t, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(r.PathValue("workspace"), 10, 64)
		if err != nil || (t != nil && t.WorkspaceID != id) {
			apierr.Write(w, http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")
			return
		}
		m, err := s.membership(r.Context(), id, u.ID)
		if errors.Is(err, errNotFound) {
			apierr.Write(w, http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")
			return
		}
		if err != nil {
			serverError(w, r, err)
			return
		}
		if !whileSuspended && m.Suspended {
			apierr.Write(w, http.StatusForbidden, apierr.CodeWorkspaceSuspended, "this workspace is suspended: its deletion is requested")
			return
		}
		if gated, err := s.gatedRequest(r, m, u.ID, t != nil); err != nil {
			serverError(w, r, err)
			return
		} else if gated {
			writeEnrolmentRequired(w)
			return
		}
		if admin && m.Role != RoleAdmin {
			apierr.Write(w, http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
			return
		}
		ctx := actingAs(r.Context(), u, t)
		ctx = context.WithValue(ctx, membershipKey{}, m)
		if t != nil {
			ctx = context.WithValue(ctx, tokenKey{}, *t)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func serverError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	if refused, ok := refusedHost(err); ok {
		writeSignInHost(w, http.StatusForbidden, refused)
		return
	}
	slog.Error("auth: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	apierr.Internal(w)
}
