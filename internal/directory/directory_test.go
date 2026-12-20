package directory_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/directory"
	"taskto.ai/taskto/internal/directory/testgoogle"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/serverkey"
)

const setupToken = "fake-setup-token-for-the-directory-tests"

type stack struct {
	t       *testing.T
	h       http.Handler
	cookie  *http.Cookie
	db      *sql.DB
	auth    *auth.Service
	sched   *schedule.Service
	dir     *directory.Service
	fake    *testgoogle.Server
	dataDir string
	key     *serverkey.Key
	ws      int64
	owner   int64
}

func newStack(t *testing.T) *stack {
	t.Helper()
	return newStackWith(t, schedule.Options{}, nil)
}

type hooked struct {
	directory.Provisioner
	provisioned int
	after       func(n int)
}

func (h *hooked) ProvisionUser(ctx context.Context, workspace int64, in auth.ProvisionInput) (auth.ProvisionedUser, bool, error) {
	u, created, err := h.Provisioner.ProvisionUser(ctx, workspace, in)
	h.provisioned++
	if h.after != nil {
		h.after(h.provisioned)
	}
	return u, created, err
}

func newStackWith(t *testing.T, opts schedule.Options, wrap func(directory.Provisioner) directory.Provisioner) *stack {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	sqlDB, err := db.Open(ctx, filepath.Join(dataDir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	accounts := auth.New(sqlDB, auth.Options{Key: key, SetupToken: setupToken, InsecureCookies: true, HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}})
	mux := http.NewServeMux()
	accounts.Routes(mux)
	body, _ := json.Marshal(map[string]string{"email": "owner@example.test", "name": "Owner", "password": "fake-owner-password", "workspace_name": "Home", "setup_token": setupToken})
	req := httptest.NewRequest(http.MethodPost, "/api/setup", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.RemoteAddr = "192.0.2.1:1234"
	rec := httptest.NewRecorder()
	handler := accounts.ClientAddr(mux)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("setup made no session")
	}
	fake := testgoogle.New(t)
	google, err := directory.NewGoogle(egress.Any, directory.Endpoints{Token: fake.TokenURL(), Revoke: fake.RevokeURL(), API: fake.APIBase()})
	if err != nil {
		t.Fatal(err)
	}
	sched := schedule.New(sqlDB, access.New(sqlDB, accounts), opts)
	svc := directory.New(sqlDB, key, google)
	if err := svc.Attach(sched); err != nil {
		t.Fatal(err)
	}
	var feed directory.Provisioner = accounts.ProvisionedFeed(auth.ProvisionedByDirectory)
	if wrap != nil {
		feed = wrap(feed)
	}
	svc.SetProvisioner(feed)
	svc.SetPublicURL("https://taskto.example.test")
	svc.Routes(mux, accounts)
	s := &stack{t: t, h: handler, cookie: cookies[0], db: sqlDB, auth: accounts, sched: sched, dir: svc, fake: fake, dataDir: dataDir, key: key}
	s.owner = s.one(`SELECT id FROM users WHERE email = 'owner@example.test'`)
	s.ws = s.one(`SELECT id FROM workspaces`)
	return s
}

func (s *stack) one(query string, args ...any) int64 {
	s.t.Helper()
	var n int64
	if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

func (s *stack) exec(query string, args ...any) {
	s.t.Helper()
	if _, err := s.db.Exec(query, args...); err != nil {
		s.t.Fatal(err)
	}
}

func (s *stack) addUser(email string) int64 {
	s.t.Helper()
	res, err := s.db.Exec(`INSERT INTO users (email, name, password_hash) VALUES (?, ?, '')`, email, email)
	if err != nil {
		s.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (s *stack) addWorkspace(adminEmail string) (workspace, admin int64) {
	s.t.Helper()
	admin = s.addUser(adminEmail)
	res, err := s.db.Exec(`INSERT INTO workspaces (name) VALUES ('Other')`)
	if err != nil {
		s.t.Fatal(err)
	}
	workspace, _ = res.LastInsertId()
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, workspace, admin)
	return workspace, admin
}

func credentials() directory.Credentials {
	return directory.Credentials{ClientID: testgoogle.ClientID, ClientSecret: testgoogle.ClientSecret, RefreshToken: testgoogle.RefreshToken}
}

func (s *stack) connect() string {
	s.t.Helper()
	return s.connectTo(s.ws, s.owner)
}

func (s *stack) connectWith(c directory.Credentials) string {
	s.t.Helper()
	id, err := s.dir.Connect(context.Background(), s.ws, s.owner, c, "")
	if err != nil {
		s.t.Fatal(err)
	}
	return id
}

func (s *stack) connectTo(workspace, actor int64) string {
	s.t.Helper()
	current := ""
	if st, err := s.dir.Status(context.Background(), workspace); err == nil {
		current = st.ID
	}
	id, err := s.dir.Connect(context.Background(), workspace, actor, credentials(), current)
	if err != nil {
		s.t.Fatal(err)
	}
	return id
}

func (s *stack) run() {
	s.t.Helper()
	s.sched.RunDue(context.Background())
}

func (s *stack) due() {
	s.t.Helper()
	past := time.Now().Add(-time.Minute).UTC().Format("2006-01-02T15:04:05.000Z")
	s.exec(`UPDATE scheduled_jobs SET state = 'pending', run_at = ?, retry_at = NULL, attempts = 0 WHERE kind = ?`, past, string(directory.Kind))
}

func (s *stack) pull() {
	s.t.Helper()
	s.due()
	s.run()
}

func (s *stack) status(workspace int64) directory.Status {
	s.t.Helper()
	st, err := s.dir.Status(context.Background(), workspace)
	if err != nil {
		s.t.Fatal(err)
	}
	return st
}

func (s *stack) memberOf(workspace int64, email string) (source string, ok bool) {
	var src string
	err := s.db.QueryRow(`SELECT m.source FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.workspace_id = ? AND u.email = ?`, workspace, email).Scan(&src)
	return src, err == nil
}

func (s *stack) events(action string, workspace int64) int {
	return int(s.one(`SELECT count(*) FROM audit_events WHERE action = ? AND workspace_id = ?`, action, workspace))
}

func person(id, email string) testgoogle.User {
	return testgoogle.User{ID: id, Email: email, Name: "Person " + id}
}

func TestAPullProvisionsPeopleByTheirGoogleIDAndPagesThroughTheDirectory(t *testing.T) {
	s := newStack(t)
	s.fake.PageSize(2)
	for i := 1; i <= 5; i++ {
		s.fake.Add(person(fmt.Sprintf("1000%d", i), fmt.Sprintf("user%d@example.test", i)))
	}
	s.connect()
	s.run()

	st := s.status(s.ws)
	if st.LastOutcome == nil || *st.LastOutcome != "ok" || st.Created != 5 || st.LastError != nil {
		t.Fatalf("%+v", st)
	}
	if got := s.fake.DirectoryReads(); got != 3 {
		t.Fatalf("pages read = %d, want 3", got)
	}
	for i := 1; i <= 5; i++ {
		email := fmt.Sprintf("user%d@example.test", i)
		if src, ok := s.memberOf(s.ws, email); !ok || src != "scim" {
			t.Fatalf("%s: %q %v", email, src, ok)
		}
		if n := s.one(`SELECT count(*) FROM user_identities ui JOIN users u ON u.id = ui.user_id
			WHERE u.email = ? AND ui.issuer = ? AND ui.subject = ?`, email, directory.GoogleIssuer, fmt.Sprintf("1000%d", i)); n != 1 {
			t.Fatalf("%s has no identity bound to its Google ID", email)
		}
		if n := s.one(`SELECT count(*) FROM scim_users su JOIN users u ON u.id = su.user_id
			WHERE u.email = ? AND su.workspace_id = ? AND su.issuer = ? AND su.external_id = ?`, email, s.ws, directory.GoogleIssuer, fmt.Sprintf("1000%d", i)); n != 1 {
			t.Fatalf("%s has no directory row", email)
		}
	}
	if n := s.one(`SELECT count(*) FROM audit_events WHERE action = ? AND actor_kind = 'provisioning' AND actor_id IS NULL`, audit.SCIMUserCreated); n != 5 {
		t.Fatalf("provisioning events = %d", n)
	}

	s.fake.Update("10001", func(u *testgoogle.User) { u.Email, u.Name = "renamed1@example.test", "Renamed One" })
	s.pull()
	if _, ok := s.memberOf(s.ws, "renamed1@example.test"); !ok {
		t.Fatal("a changed email wasn't followed by the Google ID")
	}
	if st := s.status(s.ws); st.Updated != 1 || st.Created != 0 {
		t.Fatalf("%+v", st)
	}
	before := s.events(audit.SCIMUserUpdated, s.ws)
	s.pull()
	if st := s.status(s.ws); st.Updated != 0 || st.Created != 0 || s.events(audit.SCIMUserUpdated, s.ws) != before {
		t.Fatalf("a second pull changed something: %+v", st)
	}
}

func TestASuspendedPersonIsDeactivatedAndARestoredOneComesBack(t *testing.T) {
	s := newStack(t)
	s.fake.Add(person("20001", "suspend@example.test"))
	s.fake.Add(person("20002", "stay@example.test"))
	s.connect()
	s.run()
	id := s.one(`SELECT id FROM users WHERE email = 'suspend@example.test'`)
	s.exec(`INSERT INTO sessions (public_id, token_hash, user_id, created_at, expires_at) VALUES ('pub-1', 'hash-1', ?, '2026-01-01T00:00:00.000Z', '2999-01-01T00:00:00.000Z')`, id)

	s.fake.Suspend("20001")
	s.pull()
	if _, ok := s.memberOf(s.ws, "suspend@example.test"); ok {
		t.Fatal("a suspended person kept their membership")
	}
	if n := s.one(`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NOT NULL AND disabled_by_directory = ?`, id, s.ws); n != 1 {
		t.Fatal("their account wasn't disabled by the directory")
	}
	if n := s.one(`SELECT count(*) FROM sessions WHERE user_id = ?`, id); n != 0 {
		t.Fatal("their sessions stayed")
	}
	if _, ok := s.memberOf(s.ws, "stay@example.test"); !ok {
		t.Fatal("someone else lost their membership")
	}
	if st := s.status(s.ws); st.Deactivated != 1 {
		t.Fatalf("%+v", st)
	}
	if n := s.one(`SELECT count(*) FROM scim_users WHERE workspace_id = ? AND user_id = ? AND deleted_at IS NULL`, s.ws, id); n != 1 {
		t.Fatal("the directory row of a suspended person isn't kept")
	}

	s.fake.Restore("20001")
	s.pull()
	if src, ok := s.memberOf(s.ws, "suspend@example.test"); !ok || src != "scim" {
		t.Fatal("a restored person wasn't added back")
	}
	if n := s.one(`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NULL`, id); n != 1 {
		t.Fatal("their account stayed disabled")
	}
}

func TestADeletedPersonIsRemovedLikeADirectoryDelete(t *testing.T) {
	s := newStack(t)
	s.fake.Add(person("30001", "gone@example.test"))
	s.fake.Add(person("30002", "kept@example.test"))
	s.connect()
	s.run()
	id := s.one(`SELECT id FROM users WHERE email = 'gone@example.test'`)

	s.fake.Delete("30001")
	s.pull()
	if _, ok := s.memberOf(s.ws, "gone@example.test"); ok {
		t.Fatal("a deleted person kept their membership")
	}
	if n := s.one(`SELECT count(*) FROM scim_users WHERE workspace_id = ? AND user_id = ? AND deleted_at IS NOT NULL`, s.ws, id); n != 1 {
		t.Fatal("the directory resource wasn't ended")
	}
	if n := s.one(`SELECT count(*) FROM users WHERE id = ?`, id); n != 1 {
		t.Fatal("the account itself was deleted")
	}
	if st := s.status(s.ws); st.Removed != 1 {
		t.Fatalf("%+v", st)
	}
	if _, ok := s.memberOf(s.ws, "kept@example.test"); !ok {
		t.Fatal("someone else was removed")
	}
}

func TestAManualMemberIsNeverAdoptedChangedOrRemoved(t *testing.T) {
	s := newStack(t)
	manual := s.addUser("manual@example.test")
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, s.ws, manual)
	s.fake.Add(person("40001", "manual@example.test"))
	s.fake.Add(person("40002", "other@example.test"))
	s.connect()
	s.run()

	st := s.status(s.ws)
	if st.Created != 1 || st.Skipped != 1 {
		t.Fatalf("%+v", st)
	}
	if src, ok := s.memberOf(s.ws, "manual@example.test"); !ok || src != "manual" {
		t.Fatalf("the manual member: %q %v", src, ok)
	}
	if n := s.one(`SELECT count(*) FROM user_identities WHERE user_id = ?`, manual); n != 0 {
		t.Fatal("an identity was bound to a manual member by email")
	}

	s.fake.Delete("40001")
	s.fake.Suspend("40002")
	s.pull()
	if src, ok := s.memberOf(s.ws, "manual@example.test"); !ok || src != "manual" {
		t.Fatalf("the manual member after the directory forgot them: %q %v", src, ok)
	}
	if n := s.one(`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NOT NULL`, manual); n != 0 {
		t.Fatal("a manual member was disabled")
	}
	if src, ok := s.memberOf(s.ws, "owner@example.test"); !ok || src != "manual" {
		t.Fatal("the owner changed")
	}
}

func TestTheLastAdminIsKeptWhateverTheDirectorySays(t *testing.T) {
	s := newStack(t)
	s.fake.Add(person("50001", "boss@example.test"))
	s.fake.Add(person("50002", "colleague@example.test"))
	s.connect()
	s.run()
	boss := s.one(`SELECT id FROM users WHERE email = 'boss@example.test'`)
	s.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, s.ws, boss)
	s.exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, s.ws, s.owner)

	s.fake.Suspend("50001")
	s.pull()
	if src, ok := s.memberOf(s.ws, "boss@example.test"); !ok || src != "scim" {
		t.Fatal("the last admin was deactivated")
	}
	st := s.status(s.ws)
	if st.Skipped != 1 || st.Deactivated != 0 {
		t.Fatalf("%+v", st)
	}
	if s.events(audit.SCIMSyncRefused, s.ws) != 1 {
		t.Fatal("the refusal wasn't recorded")
	}

	s.fake.Delete("50001")
	s.pull()
	if _, ok := s.memberOf(s.ws, "boss@example.test"); !ok {
		t.Fatal("the last admin was removed")
	}
	if st := s.status(s.ws); st.Skipped != 1 || st.Removed != 0 {
		t.Fatalf("%+v", st)
	}
}

func TestAnIdentityAnotherWorkspaceHoldsIsNeverAttached(t *testing.T) {
	s := newStack(t)
	s.fake.Add(person("60001", "shared@example.test"))
	s.fake.Add(person("60002", "second@example.test"))
	s.connect()
	s.run()

	other, admin := s.addWorkspace("admin@other.test")
	s.connectTo(other, admin)
	s.run()

	if st := s.status(other); st.Created != 0 || st.Skipped != 2 {
		t.Fatalf("%+v", st)
	}
	if n := s.one(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id <> ?`, other, admin); n != 0 {
		t.Fatal("an identity another workspace's directory holds joined this workspace")
	}
	if n := s.one(`SELECT count(*) FROM scim_users WHERE workspace_id = ?`, other); n != 0 {
		t.Fatal("a directory row was made for an identity another workspace holds")
	}
	if _, ok := s.memberOf(s.ws, "shared@example.test"); !ok {
		t.Fatal("the first workspace lost their person")
	}
}

func TestConnectingAndDisconnectingNeedAnAdminOfThatWorkspaceAndAreAudited(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	member := s.addUser("member@example.test")
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, s.ws, member)
	_, outsider := s.addWorkspace("outsider@example.test")

	for name, actor := range map[string]int64{"a member": member, "an admin of another workspace": outsider} {
		if _, err := s.dir.Connect(ctx, s.ws, actor, credentials(), ""); !errors.Is(err, directory.ErrNotAdmin) {
			t.Errorf("%s connected: %v", name, err)
		}
	}
	bad := credentials()
	bad.ClientID = "not-a-google-client"
	if _, err := s.dir.Connect(ctx, s.ws, s.owner, bad, ""); !errors.Is(err, directory.ErrInvalid) {
		t.Errorf("invalid credentials: %v", err)
	}
	if _, err := s.dir.Connect(ctx, s.ws, s.owner, credentials(), "stale"); !errors.Is(err, directory.ErrChanged) {
		t.Errorf("a stale connection: %v", err)
	}
	if s.events(audit.DirectoryConnected, s.ws) != 0 || s.status(s.ws).Connection != directory.StateNotSet {
		t.Fatal("a refused connect left a trace")
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(directory.Kind)); n != 0 {
		t.Fatal("a refused connect scheduled a pull")
	}

	id := s.connect()
	if s.events(audit.DirectoryConnected, s.ws) != 1 {
		t.Fatal("no connect event")
	}
	if err := s.dir.Disconnect(ctx, s.ws, member, id); !errors.Is(err, directory.ErrNotAdmin) {
		t.Errorf("a member disconnected: %v", err)
	}
	if err := s.dir.Disconnect(ctx, s.ws, s.owner, "stale"); !errors.Is(err, directory.ErrChanged) {
		t.Errorf("a stale disconnect: %v", err)
	}
	if s.events(audit.DirectoryDisconnected, s.ws) != 0 || s.status(s.ws).Connection != directory.StateSet {
		t.Fatal("a refused disconnect left a trace")
	}
	if err := s.dir.Disconnect(ctx, s.ws, s.owner, id); err != nil {
		t.Fatal(err)
	}
	if s.events(audit.DirectoryDisconnected, s.ws) != 1 || s.status(s.ws).Connection != directory.StateNotSet {
		t.Fatal("the disconnect isn't recorded")
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(directory.Kind)); n != 0 {
		t.Fatal("the pull was left scheduled")
	}
	if err := s.dir.Disconnect(ctx, s.ws, s.owner, id); err != nil || s.events(audit.DirectoryDisconnected, s.ws) != 1 {
		t.Fatalf("disconnecting nothing: %v", err)
	}
}

func TestTheCredentialsAreSealedAndNeverShownOrAudited(t *testing.T) {
	s := newStack(t)
	s.fake.Add(person("70001", "someone@example.test"))
	s.connect()
	s.run()

	var secret, refresh []byte
	if err := s.db.QueryRow(`SELECT sealed_client_secret, sealed_refresh_token FROM directory_connections WHERE workspace_id = ?`, s.ws).Scan(&secret, &refresh); err != nil {
		t.Fatal(err)
	}
	for name, plain := range map[string]string{"client secret": testgoogle.ClientSecret, "refresh token": testgoogle.RefreshToken} {
		if bytes.Contains(secret, []byte(plain)) || bytes.Contains(refresh, []byte(plain)) {
			t.Errorf("the %s is stored in the clear", name)
		}
	}
	shown, err := json.Marshal(s.status(s.ws))
	if err != nil {
		t.Fatal(err)
	}
	for _, plain := range []string{testgoogle.ClientSecret, testgoogle.RefreshToken} {
		if strings.Contains(string(shown), plain) {
			t.Fatal("the status shows a credential")
		}
	}
	if got := fmt.Sprintf("%v %+v %#v", credentials().ClientSecret, credentials(), credentials().RefreshToken); strings.Contains(got, "fake-") {
		t.Fatalf("a credential prints: %s", got)
	}
	audittest.NoSecrets(t, s.db, map[string]string{"client secret": testgoogle.ClientSecret, "refresh token": testgoogle.RefreshToken, "access token": "fake-access-token-0001"})

	other, admin := s.addWorkspace("admin@other.test")
	s.connectTo(other, admin)
	s.exec(`UPDATE directory_connections SET sealed_client_secret = (SELECT sealed_client_secret FROM directory_connections WHERE workspace_id = ?) WHERE workspace_id = ?`, s.ws, other)
	s.pull()
	if st := s.status(other); st.LastError == nil || *st.LastError != "unexpected" {
		t.Fatalf("a sealed value copied to another workspace opened: %+v", st)
	}
}

func TestTheDirectoryIsOnlyEverReadAndOnlyWithReadOnlyScopes(t *testing.T) {
	s := newStack(t)
	s.fake.Add(person("80001", "reader@example.test"))
	s.connect()
	s.run()
	for _, r := range s.fake.Requests() {
		switch {
		case r.Method == http.MethodPost && r.Path == "/token":
		case r.Method == http.MethodGet && r.Path == "/admin/directory/v1/users":
			if r.Query.Get("customer") != "my_customer" {
				t.Errorf("a read of another customer: %v", r.Query)
			}
		default:
			t.Errorf("a request that isn't a read of the directory: %s %s", r.Method, r.Path)
		}
	}
	if directory.ScopeUsersReadonly != testgoogle.ScopeUsersReadonly || !strings.HasSuffix(directory.ScopeUsersReadonly, ".readonly") {
		t.Fatal("the scope isn't the read-only one")
	}

	reads := s.fake.DirectoryReads()
	s.fake.GrantScopes(testgoogle.ScopeUsersReadonly + " " + testgoogle.ScopeUsersWrite)
	s.pull()
	st := s.status(s.ws)
	if st.LastError == nil || *st.LastError != "directory_refused" || s.fake.DirectoryReads() != reads {
		t.Fatalf("a token with a write scope was used: %+v", st)
	}
	s.fake.GrantScopes("openid email")
	s.pull()
	if st := s.status(s.ws); st.LastError == nil || *st.LastError != "directory_refused" || s.fake.DirectoryReads() != reads {
		t.Fatalf("a token without the directory scope was used: %+v", st)
	}
}

func TestRevokedConsentEndsThePullUntilTheAdminConnectsAgain(t *testing.T) {
	s := newStack(t)
	s.fake.Add(person("90001", "kept@example.test"))
	id := s.connect()
	s.run()

	s.fake.RevokeConsent()
	s.pull()
	st := s.status(s.ws)
	if st.LastError == nil || *st.LastError != "consent_revoked" || st.LastOutcome == nil || *st.LastOutcome != "failed" {
		t.Fatalf("%+v", st)
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND state = 'failed'`, string(directory.Kind)); n != 1 {
		t.Fatal("the pull wasn't ended")
	}
	if _, ok := s.memberOf(s.ws, "kept@example.test"); !ok {
		t.Fatal("a revoked consent removed people")
	}

	if _, err := s.dir.Connect(context.Background(), s.ws, s.owner, credentials(), id); err != nil {
		t.Fatal(err)
	}
	if st := s.status(s.ws); st.LastError != nil || st.LastOutcome != nil {
		t.Fatalf("a new connection kept the old outcome: %+v", st)
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND state = 'pending'`, string(directory.Kind)); n != 1 {
		t.Fatal("the pull wasn't scheduled again")
	}
}

func TestAnUnreachableDirectoryIsTriedAgainWithBoundedTriesAndTouchesNobody(t *testing.T) {
	s := newStack(t)
	s.fake.Add(person("11001", "steady@example.test"))
	s.connect()
	s.run()

	s.fake.FailDirectory(http.StatusServiceUnavailable)
	s.pull()
	st := s.status(s.ws)
	if st.LastError == nil || *st.LastError != "unreachable" {
		t.Fatalf("%+v", st)
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND state = 'pending' AND attempts = 1 AND retry_at IS NOT NULL`, string(directory.Kind)); n != 1 {
		t.Fatal("the failed try wasn't set to be retried")
	}
	if _, ok := s.memberOf(s.ws, "steady@example.test"); !ok {
		t.Fatal("an outage removed people")
	}

	s.fake.FailDirectory(0)
	s.exec(`UPDATE scheduled_jobs SET retry_at = run_at WHERE kind = ?`, string(directory.Kind))
	s.run()
	if st := s.status(s.ws); st.LastError != nil || st.LastOutcome == nil || *st.LastOutcome != "ok" {
		t.Fatalf("the retry: %+v", st)
	}

	s.fake.FailDirectory(http.StatusForbidden)
	s.pull()
	if st := s.status(s.ws); st.LastError == nil || *st.LastError != "directory_refused" {
		t.Fatalf("a refusal: %+v", st)
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND state = 'pending' AND retry_at IS NULL`, string(directory.Kind)); n != 1 {
		t.Fatal("a refusal wasn't left for the next occurrence")
	}
}

func TestAnEmptyListingNeverRemovesEveryone(t *testing.T) {
	s := newStack(t)
	s.fake.Add(person("12001", "a@example.test"))
	s.fake.Add(person("12002", "b@example.test"))
	s.connect()
	s.run()

	s.fake.Delete("12001")
	s.fake.Delete("12002")
	s.pull()
	st := s.status(s.ws)
	if st.LastError == nil || *st.LastError != "empty_directory" || st.Removed != 0 {
		t.Fatalf("%+v", st)
	}
	for _, email := range []string{"a@example.test", "b@example.test"} {
		if _, ok := s.memberOf(s.ws, email); !ok {
			t.Fatalf("%s was removed by an empty listing", email)
		}
	}
}

func TestAnOccurrenceThatAlreadyFinishedDoesNotReadTheDirectoryAgain(t *testing.T) {
	s := newStack(t)
	s.fake.Add(person("13001", "once@example.test"))
	s.connect()
	s.run()
	reads := s.fake.DirectoryReads()

	s.exec(`UPDATE scheduled_jobs SET state = 'pending', retry_at = NULL, attempts = 0 WHERE kind = ?`, string(directory.Kind))
	s.run()
	if s.fake.DirectoryReads() != reads {
		t.Fatal("a retried occurrence that had finished read the directory again")
	}
}

func TestARestoreKeepsADisconnectedDirectoryDisconnectedAndPullsNothing(t *testing.T) {
	ctx := context.Background()
	s := newStack(t)
	s.fake.Add(person("90001", "kept@example.test"))
	id := s.connect()
	s.run()
	var archive bytes.Buffer
	if _, err := backup.Create(ctx, s.dataDir, "v-test", &archive, backup.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := s.dir.Disconnect(ctx, s.ws, s.owner, id); err != nil {
		t.Fatal(err)
	}
	s.connect()
	reads := s.fake.DirectoryReads()

	restored := filepath.Join(t.TempDir(), "restored")
	if _, err := backup.Restore(ctx, bytes.NewReader(archive.Bytes()), restored); err != nil {
		t.Fatal(err)
	}
	restoredDB, err := db.Open(ctx, filepath.Join(restored, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restoredDB.Close() })
	google, err := directory.NewGoogle(egress.Any, directory.Endpoints{Token: s.fake.TokenURL(), Revoke: s.fake.RevokeURL(), API: s.fake.APIBase()})
	if err != nil {
		t.Fatal(err)
	}
	sched := schedule.New(restoredDB, access.New(restoredDB, s.auth), schedule.Options{})
	svc := directory.New(restoredDB, s.key, google)
	if err := svc.Attach(sched); err != nil {
		t.Fatal(err)
	}
	svc.SetProvisioner(s.auth.ProvisionedFeed(auth.ProvisionedByDirectory))

	if st, err := svc.Status(ctx, s.ws); err != nil || st.Connection != directory.StateNotSet || st.ID != "" {
		t.Fatalf("the restored connection: %+v, %v", st, err)
	}
	past := time.Now().Add(-time.Minute).UTC().Format("2006-01-02T15:04:05.000Z")
	if _, err := restoredDB.Exec(`UPDATE scheduled_jobs SET state = 'pending', run_at = ?, retry_at = NULL, attempts = 0 WHERE kind = ?`, past, string(directory.Kind)); err != nil {
		t.Fatal(err)
	}
	sched.RunDue(ctx)
	if got := s.fake.DirectoryReads(); got != reads {
		t.Errorf("the restored server read the directory %d times", got-reads)
	}
	var disconnected int
	if err := restoredDB.QueryRow(`SELECT count(*) FROM audit_events WHERE action = ? AND workspace_id = ?`, audit.DirectoryDisconnected, s.ws).Scan(&disconnected); err != nil || disconnected != 1 {
		t.Errorf("the restore's audit events: %d, %v", disconnected, err)
	}
	if _, err := svc.Connect(ctx, s.ws, s.owner, credentials(), ""); err != nil {
		t.Fatalf("an admin connecting again: %v", err)
	}
	if st, err := svc.Status(ctx, s.ws); err != nil || st.Connection != directory.StateSet {
		t.Fatalf("after connecting again: %+v, %v", st, err)
	}
}
