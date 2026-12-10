package speech

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/serverkey"
)

var ctx = context.Background()

const (
	fakePassword = "fake-test-password"
	fakeKey      = "fake-speech-api-key"
)

var setupToken = auth.NewSetupToken()

func wav(samples uint32) []byte {
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, 36+samples*2)
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(22050), uint32(44100), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, samples*2)
	b.Write(make([]byte, samples*2))
	return b.Bytes()
}

type fakeAPI struct {
	*httptest.Server
	mu      sync.Mutex
	bodies  []map[string]string
	auth    []string
	code    int
	reply   []byte
	onCall  func()
	entered chan struct{}
	hold    chan struct{}
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{code: http.StatusOK, reply: wav(100)}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/audio/speech" {
			http.NotFound(w, r)
			return
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.bodies = append(f.bodies, body)
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		code, reply, onCall, entered, hold := f.code, f.reply, f.onCall, f.entered, f.hold
		f.mu.Unlock()
		if entered != nil {
			entered <- struct{}{}
		}
		if hold != nil {
			<-hold
		}
		if onCall != nil {
			onCall()
		}
		if code != http.StatusOK {
			http.Error(w, "echo "+r.Header.Get("Authorization"), code)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(reply)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeAPI) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bodies)
}

type fakeReplies struct {
	mu                 sync.Mutex
	texts              map[int64]string
	readers            map[int64]map[int64]bool
	calls              int
	permissionOwner    int64
	permissionText     string
	permissionIdentity string
}

func (f *fakeReplies) ReplyText(_ context.Context, _, user, conversation, entry int64, index int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if !f.readers[conversation][user] {
		return "", conversations.ErrNotFound
	}
	if entry != 7 || index != 0 {
		return "", conversations.ErrNoReply
	}
	return f.texts[conversation], nil
}

func (f *fakeReplies) PermissionText(_ context.Context, _, user, conversation int64, id string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if user != f.permissionOwner || conversation != 1 || id != "q1" || f.permissionIdentity == "" {
		return "", "", cliworker.ErrNoPermission
	}
	return f.permissionText, f.permissionIdentity, nil
}

func (f *fakeReplies) allow(conversation, user int64, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readers[conversation] == nil {
		f.readers[conversation] = map[int64]bool{}
	}
	f.readers[conversation][user] = ok
}

type env struct {
	t       *testing.T
	h       http.Handler
	db      *sql.DB
	svc     *Service
	api     *fakeAPI
	replies *fakeReplies
}

type fakeLocal struct {
	mu    sync.Mutex
	calls []Options
	texts []string
}

func (f *fakeLocal) Speak(_ context.Context, text string, o Options) (Audio, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, o)
	f.texts = append(f.texts, text)
	return Audio{Format: "wav", Bytes: wav(10)}, nil
}

func newEnv(t *testing.T, policy egress.Policy, more ...func(*Config)) *env {
	t.Helper()
	dir := t.TempDir()
	sqlDB, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	accounts := auth.New(sqlDB, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, SetupToken: setupToken})
	replies := &fakeReplies{texts: map[int64]string{1: "Hello **there**.\n\n```go\nfmt.Println(1)\n```\n\nBye."}, readers: map[int64]map[int64]bool{}}
	cfg := Config{DB: sqlDB, Key: key, Egress: policy, Replies: replies}
	for _, f := range more {
		f(&cfg)
	}
	svc := New(cfg)
	svc.resolve = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	mux := http.NewServeMux()
	accounts.Routes(mux)
	svc.Routes(mux, accounts)
	return &env{t: t, h: auth.CSRF(mux), db: sqlDB, svc: svc, api: newFakeAPI(t), replies: replies}
}

type client struct {
	e      *env
	id     int64
	cookie *http.Cookie
}

func (c *client) do(method, target string, body any) *httptest.ResponseRecorder {
	return c.doWithHeaders(method, target, body, nil)
}

func (c *client) doWithHeaders(method, target string, body any, headers http.Header) *httptest.ResponseRecorder {
	c.e.t.Helper()
	var r *http.Request
	if body == nil {
		r = httptest.NewRequest(method, target, nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			c.e.t.Fatal(err)
		}
		r = httptest.NewRequest(method, target, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
	}
	for name, values := range headers {
		r.Header[name] = values
	}
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if c.cookie != nil {
		r.AddCookie(c.cookie)
	}
	rec := httptest.NewRecorder()
	c.e.h.ServeHTTP(rec, r)
	for _, ck := range rec.Result().Cookies() {
		if ck.MaxAge >= 0 {
			c.cookie = ck
		}
	}
	return rec
}

func expect(t *testing.T, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body %s", rec.Code, status, rec.Body.String())
	}
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func codeOf(t *testing.T, rec *httptest.ResponseRecorder) apierr.Code {
	t.Helper()
	return decode[struct {
		Code apierr.Code `json:"code"`
	}](t, rec).Code
}

type meReply struct {
	User       auth.User
	Workspaces []auth.Membership
}

func (e *env) setup() (*client, int64) {
	owner := &client{e: e}
	rec := owner.do(http.MethodPost, "/api/setup", map[string]string{
		"email": "owner@example.com", "name": "Owner", "password": fakePassword, "workspace_name": "Home", "setup_token": setupToken,
	})
	expect(e.t, rec, http.StatusCreated)
	me := decode[meReply](e.t, rec)
	owner.id = me.User.ID
	return owner, me.Workspaces[0].WorkspaceID
}

func (e *env) join(owner *client, ws int64, name string) *client {
	rec := owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/invites", ws),
		map[string]string{"email": name + "@example.com", "role": "member"})
	expect(e.t, rec, http.StatusCreated)
	token := decode[struct{ Token string }](e.t, rec).Token
	c := &client{e: e}
	rec = c.do(http.MethodPost, "/api/invites/accept", map[string]string{"token": token, "name": name, "password": fakePassword})
	expect(e.t, rec, http.StatusCreated)
	c.id = decode[meReply](e.t, rec).User.ID
	return c
}

func (e *env) otherWorkspace(owner *client, ws int64) (*client, int64) {
	stranger := e.join(owner, ws, "stranger")
	res, err := e.db.Exec(`INSERT INTO workspaces (name) VALUES ('Other')`)
	if err != nil {
		e.t.Fatal(err)
	}
	other, _ := res.LastInsertId()
	if _, err := e.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, other, stranger.id); err != nil {
		e.t.Fatal(err)
	}
	expect(e.t, owner.do(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/members/%d", ws, stranger.id), nil), http.StatusNoContent)
	return stranger, other
}

func route(ws int64, rest string) string {
	return strings.TrimSuffix(fmt.Sprintf("/api/workspaces/%d/speech/%s", ws, rest), "/")
}

func ask(conversation int64) map[string]any {
	return map[string]any{"conversation": conversation, "entry": 7, "index": 0, "language": "pt-BR"}
}

func (e *env) useAPI(owner *client, ws int64) {
	e.t.Helper()
	expect(e.t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "api", "api": map[string]any{
		"base_url": e.api.URL + "/v1/", "model": "tts-test", "voice": "nova", "api_key": fakeKey,
	}}), http.StatusOK)
}

func TestDefaultsWithoutALocalVoice(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	rec := owner.do(http.MethodGet, route(ws, ""), nil)
	expect(t, rec, http.StatusOK)
	st := decode[Status](t, rec)
	if st.Engine != "" || st.ReasonCode != apierr.CodeSpeechLocalOff || st.Settings.Engine != EngineLocal ||
		st.Settings.API.APIKey != "not set" || st.Settings.API.BaseURL != defaultBaseURL {
		t.Fatalf("status = %+v", st)
	}
	rec = owner.do(http.MethodPost, route(ws, "synthesis"), ask(1))
	expect(t, rec, http.StatusServiceUnavailable)
	if codeOf(t, rec) != apierr.CodeSpeechLocalOff {
		t.Fatalf("code = %s", codeOf(t, rec))
	}
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "local"}), http.StatusOK)
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "off"}), http.StatusOK)
	rec = owner.do(http.MethodPost, route(ws, "synthesis"), ask(1))
	expect(t, rec, http.StatusServiceUnavailable)
	if codeOf(t, rec) != apierr.CodeSpeechOff {
		t.Fatalf("code = %s", codeOf(t, rec))
	}
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "api"}), http.StatusOK)
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "local"}), http.StatusBadRequest)
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "whisper"}), http.StatusBadRequest)
}

func TestTheLocalEngineSpeaksOnlyTheReplyWithoutMarkdown(t *testing.T) {
	local := &fakeLocal{}
	e := newEnv(t, egress.Policy{}, func(c *Config) { c.Local = local })
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	rec := owner.do(http.MethodPost, route(ws, "synthesis"), ask(1))
	expect(t, rec, http.StatusOK)
	if rec.Header().Get("Content-Type") != "audio/wav" || !isWAV(rec.Body.Bytes()) {
		t.Fatalf("reply = %v, %d bytes", rec.Header(), rec.Body.Len())
	}
	if len(local.texts) != 1 || local.texts[0] != "Hello there.\n\ncódigo omitido\n\nBye." || local.calls[0].Language != "pt-BR" {
		t.Fatalf("the engine was given %q with %+v", local.texts, local.calls)
	}
	if e.api.calls() != 0 {
		t.Fatal("the hosted API was called with the local engine chosen")
	}
}

func TestTheAPIEngineSendsTheReplyAndTheKeyAndNothingElse(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	rec := owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "api", "api": map[string]any{
		"base_url": e.api.URL + "/v1/", "model": "tts-test", "voice": "nova", "api_key": fakeKey,
	}})
	expect(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), fakeKey) {
		t.Fatal("the reply holds the key")
	}
	st := decode[Status](t, rec)
	if st.Engine != EngineAPI || st.Settings.API.APIKey != "set" || st.Settings.API.Voice != "nova" {
		t.Fatalf("status = %+v", st)
	}
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusOK)
	got := e.api.bodies[0]
	want := map[string]string{"model": "tts-test", "voice": "nova", "response_format": "wav", "input": "Hello there.\n\ncódigo omitido\n\nBye."}
	if fmt.Sprint(got) != fmt.Sprint(want) || e.api.auth[0] != "Bearer "+fakeKey {
		t.Fatalf("the API got %v with %q, want %v", got, e.api.auth[0], want)
	}
	rec = owner.do(http.MethodGet, route(ws, ""), nil)
	if strings.Contains(rec.Body.String(), fakeKey) {
		t.Fatal("the status holds the key")
	}
}

func TestOnlyAReaderOfTheConversationCanHaveItsReplySpoken(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	reader := e.join(owner, ws, "reader")
	outsider := e.join(owner, ws, "outsider")
	stranger, other := e.otherWorkspace(owner, ws)
	e.replies.allow(1, owner.id, true)
	e.replies.allow(1, reader.id, true)
	e.replies.allow(1, stranger.id, true)
	e.useAPI(owner, ws)

	expect(t, reader.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusOK)
	rec := outsider.do(http.MethodPost, route(ws, "synthesis"), ask(1))
	expect(t, rec, http.StatusNotFound)
	if codeOf(t, rec) != apierr.CodeConversationNotFound {
		t.Fatalf("code = %s", codeOf(t, rec))
	}
	expect(t, outsider.do(http.MethodPost, route(ws, "synthesis"), ask(2)), http.StatusNotFound)
	expect(t, stranger.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusNotFound)
	expect(t, stranger.do(http.MethodPost, route(other, "synthesis"), ask(1)), http.StatusServiceUnavailable)
	if e.api.calls() != 1 {
		t.Fatalf("the hosted API was called %d times, want 1 (only the reader's)", e.api.calls())
	}
}

func TestAReplyIsNotSpokenWhenAccessEndsWhileItIsMade(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	reader := e.join(owner, ws, "reader")
	e.replies.allow(1, reader.id, true)
	e.useAPI(owner, ws)
	e.api.onCall = func() { e.replies.allow(1, reader.id, false) }

	rec := reader.do(http.MethodPost, route(ws, "synthesis"), ask(1))
	expect(t, rec, http.StatusNotFound)
	if rec.Body.Len() > 0 && bytes.Contains(rec.Body.Bytes(), []byte("RIFF")) {
		t.Fatal("audio was sent after access ended")
	}
}

func TestAReplyThatChangesWhileItIsMadeIsNotSpoken(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	e.useAPI(owner, ws)
	e.api.onCall = func() {
		e.replies.mu.Lock()
		e.replies.texts[1] = "A different reply."
		e.replies.mu.Unlock()
	}
	rec := owner.do(http.MethodPost, route(ws, "synthesis"), ask(1))
	expect(t, rec, http.StatusConflict)
	if codeOf(t, rec) != apierr.CodeSpeechReplyChanged {
		t.Fatalf("code = %s", codeOf(t, rec))
	}
}

func TestBadRequestsReachNoEngine(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	e.useAPI(owner, ws)
	for name, body := range map[string]map[string]any{
		"no conversation":  {"entry": 7, "index": 0},
		"negative index":   {"conversation": 1, "entry": 7, "index": -1},
		"part of a reply":  {"conversation": 1, "entry": 7, "index": 0, "part": 1},
		"bad language":     {"conversation": 1, "entry": 7, "index": 0, "language": "not a tag!"},
		"text from client": {"conversation": 1, "entry": 7, "index": 0, "text": "say this"},
	} {
		rec := owner.do(http.MethodPost, route(ws, "synthesis"), body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, body %s", name, rec.Code, rec.Body.String())
		}
	}
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), map[string]any{"conversation": 1, "entry": 8, "index": 0}), http.StatusNotFound)
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), map[string]any{"conversation": 1, "entry": 7, "index": 1}), http.StatusNotFound)
	if e.api.calls() != 0 {
		t.Fatalf("the hosted API was called %d times", e.api.calls())
	}
}

func TestOnlyAdminsChangeTheSettingsAndTheyAreAudited(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	member := e.join(owner, ws, "member")
	stranger, other := e.otherWorkspace(owner, ws)

	expect(t, member.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "off"}), http.StatusForbidden)
	expect(t, stranger.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "off"}), http.StatusNotFound)
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"api": map[string]any{"base_url": "http://speech.example.com/v1", "api_key": fakeKey}}), http.StatusBadRequest)
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"api": map[string]any{"model": "bad\nmodel"}}), http.StatusBadRequest)
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"api": map[string]any{"voice": " "}}), http.StatusBadRequest)
	expect(t, member.do(http.MethodGet, route(ws, ""), nil), http.StatusOK)
	if rows := events(t, e, 0); len(rows) != 0 {
		t.Fatalf("refusals left %+v", rows)
	}

	e.useAPI(owner, ws)
	rows := events(t, e, ws)
	if len(rows) != 1 {
		t.Fatalf("speech_settings_changed = %+v", rows)
	}
	r := rows[0]
	if *r.ActorID != owner.id || *r.TargetID != ws || r.TargetType != audit.TargetWorkspace ||
		r.Details["engine"] != "api" || r.Details["api_key_changed"] != true || r.Details["api_key_set"] != true || r.Details["base_host"] == "" {
		t.Fatalf("event = %+v", r)
	}
	expect(t, stranger.do(http.MethodPatch, route(other, ""), map[string]any{"engine": "off"}), http.StatusOK)
	if len(events(t, e, other)) != 1 || len(events(t, e, ws)) != 1 {
		t.Fatalf("events: other %d, this %d", len(events(t, e, other)), len(events(t, e, ws)))
	}
	audittest.NoSecrets(t, e.db, map[string]string{"speech key": fakeKey})
	var sealed []byte
	if err := e.db.QueryRow(`SELECT api_key FROM speech_settings WHERE workspace_id = ?`, ws).Scan(&sealed); err != nil || bytes.Contains(sealed, []byte(fakeKey)) {
		t.Fatalf("the key is stored in the clear: %v", err)
	}
}

func events(t *testing.T, e *env, workspace int64) []audit.Row {
	t.Helper()
	rows, err := audit.List(ctx, e.db, audit.Filter{Workspace: workspace, Action: audit.SpeechSettingsChanged, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestTheKeyMustBeSentAgainToMoveItToAnotherHost(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	e.useAPI(owner, ws)
	rec := owner.do(http.MethodPatch, route(ws, ""), map[string]any{"api": map[string]any{"base_url": "https://speech.example.com/v1"}})
	expect(t, rec, http.StatusBadRequest)
	if codeOf(t, rec) != apierr.CodeSpeechKeyRequired {
		t.Fatalf("code = %s", codeOf(t, rec))
	}
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"api": map[string]any{"voice": "echo"}}), http.StatusOK)
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"api": map[string]any{"api_key": nil}}), http.StatusOK)
	st := decode[Status](t, owner.do(http.MethodGet, route(ws, ""), nil))
	if st.Settings.API.APIKey != "not set" {
		t.Fatalf("the key was not removed: %+v", st)
	}
}

func TestTheEgressPolicyRefusesAPrivateEndpointWhenSavedAndWhenCalled(t *testing.T) {
	e := newEnv(t, egress.MustParse("public"))
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	rec := owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "api", "api": map[string]any{"base_url": e.api.URL + "/v1"}})
	expect(t, rec, http.StatusBadRequest)
	if codeOf(t, rec) != apierr.CodeEgressRefused {
		t.Fatalf("code = %s", codeOf(t, rec))
	}
	if _, err := e.db.Exec(`INSERT INTO speech_settings (workspace_id, engine, api_base_url) VALUES (?, 'api', ?)`, ws, e.api.URL+"/v1"); err != nil {
		t.Fatal(err)
	}
	rec = owner.do(http.MethodPost, route(ws, "synthesis"), ask(1))
	expect(t, rec, http.StatusBadGateway)
	if codeOf(t, rec) != apierr.CodeEgressRefused || e.api.calls() != 0 {
		t.Fatalf("code = %s, the API was called %d times", codeOf(t, rec), e.api.calls())
	}
}

func TestAnEngineFailureIsAGatewayErrorWithoutTheProvidersWords(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	e.useAPI(owner, ws)
	e.api.code = http.StatusUnauthorized
	rec := owner.do(http.MethodPost, route(ws, "synthesis"), ask(1))
	expect(t, rec, http.StatusBadGateway)
	if codeOf(t, rec) != apierr.CodeSpeechFailed || strings.Contains(rec.Body.String(), fakeKey) {
		t.Fatalf("reply = %s", rec.Body.String())
	}
	e.api.code, e.api.reply = http.StatusOK, []byte("<html>not audio</html>")
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusBadGateway)
}

func TestOnePerPersonAndFourAtATime(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	users := []*client{owner}
	for _, n := range []string{"a", "b", "c", "d"} {
		users = append(users, e.join(owner, ws, n))
	}
	for _, u := range users {
		e.replies.allow(1, u.id, true)
	}
	e.useAPI(owner, ws)
	e.api.entered, e.api.hold = make(chan struct{}, 8), make(chan struct{})
	var release sync.Once
	letGo := func() { release.Do(func() { close(e.api.hold) }) }
	t.Cleanup(letGo)

	var wg sync.WaitGroup
	codes := make(chan int, 8)
	for _, u := range users[:4] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- u.do(http.MethodPost, route(ws, "synthesis"), ask(1)).Code
		}()
	}
	for range 4 {
		<-e.api.entered
	}
	rec := users[0].do(http.MethodPost, route(ws, "synthesis"), ask(1))
	expect(t, rec, http.StatusTooManyRequests)
	if codeOf(t, rec) != apierr.CodeSpeechBusy {
		t.Fatalf("the same person twice: code = %s", codeOf(t, rec))
	}
	rec = users[4].do(http.MethodPost, route(ws, "synthesis"), ask(1))
	expect(t, rec, http.StatusTooManyRequests)
	if codeOf(t, rec) != apierr.CodeSpeechServerBusy {
		t.Fatalf("a fifth person: code = %s", codeOf(t, rec))
	}
	letGo()
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != http.StatusOK {
			t.Fatalf("a held request ended with %d", code)
		}
	}
	expect(t, users[4].do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusOK)
}

func TestAReplyOverTheLimitIsRefusedBeforeAnyEngineSeesIt(t *testing.T) {
	local := &fakeLocal{}
	e := newEnv(t, egress.Policy{}, func(c *Config) { c.Local = local })
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	e.replies.texts[1] = strings.Repeat("word ", 799) + "words"
	e.replies.texts[1] += "!"
	rec := owner.do(http.MethodPost, route(ws, "synthesis"), ask(1))
	expect(t, rec, http.StatusRequestEntityTooLarge)
	if codeOf(t, rec) != apierr.CodeSpeechReplyTooLong || len(local.texts) != 0 {
		t.Fatalf("code = %s, the engine got %d texts", codeOf(t, rec), len(local.texts))
	}
	e.replies.texts[1] = strings.Repeat("word ", 799) + "wordy"
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusOK)
	if n := len([]rune(local.texts[0])); n != 4000 {
		t.Fatalf("the engine got %d characters", n)
	}
}

type signalReader struct {
	r     io.Reader
	first chan struct{}
	once  sync.Once
}

func (s *signalReader) Read(p []byte) (int, error) {
	s.once.Do(func() { close(s.first) })
	return s.r.Read(p)
}

func TestAStalledRequestBodyHoldsNoSynthesisSlot(t *testing.T) {
	e := newEnv(t, egress.Policy{}, func(c *Config) { c.Local = &fakeLocal{} })
	owner, ws := e.setup()
	users := []*client{owner}
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		users = append(users, e.join(owner, ws, n))
	}
	for _, u := range users {
		e.replies.allow(1, u.id, true)
	}
	var wg sync.WaitGroup
	var stalledBodies []*io.PipeWriter
	for _, u := range users[:4] {
		pr, pw := io.Pipe()
		stalledBodies = append(stalledBodies, pw)
		t.Cleanup(func() { _ = pw.Close() })
		body := &signalReader{r: pr, first: make(chan struct{})}
		stalled := httptest.NewRequest(http.MethodPost, route(ws, "synthesis"), body)
		stalled.Header.Set("Content-Type", "application/json")
		stalled.Header.Set("Sec-Fetch-Site", "same-origin")
		stalled.AddCookie(u.cookie)
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.h.ServeHTTP(httptest.NewRecorder(), stalled)
		}()
		<-body.first
	}
	for _, u := range []*client{users[0], users[4], users[5], users[0]} {
		expect(t, u.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusOK)
	}
	for _, pw := range stalledBodies {
		_ = pw.Close()
	}
	wg.Wait()
}

func TestASynthesisThatNeverAnswersEndsAndFreesItsSlot(t *testing.T) {
	cases := []struct {
		name   string
		config func(*Config)
	}{
		{"the API client's own timeout", func(c *Config) {
			c.ClientTimeout, c.SynthesisTimeout = 150*time.Millisecond, time.Hour
		}},
		{"the whole synthesis's deadline", func(c *Config) {
			c.ClientTimeout, c.SynthesisTimeout = time.Hour, 150*time.Millisecond
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, egress.Policy{}, c.config)
			owner, ws := e.setup()
			e.replies.allow(1, owner.id, true)
			e.useAPI(owner, ws)
			e.api.hold = make(chan struct{})
			var release sync.Once
			letGo := func() { release.Do(func() { close(e.api.hold) }) }
			t.Cleanup(letGo)
			answered := make(chan *httptest.ResponseRecorder, 1)
			go func() { answered <- owner.do(http.MethodPost, route(ws, "synthesis"), ask(1)) }()
			select {
			case rec := <-answered:
				expect(t, rec, http.StatusGatewayTimeout)
				if codeOf(t, rec) != apierr.CodeSpeechTimeout {
					t.Fatalf("code = %s", codeOf(t, rec))
				}
			case <-time.After(10 * time.Second):
				t.Fatal("a synthesis that was never answered did not end")
			}
			if n := len(e.svc.busy); n != 0 {
				t.Fatalf("%d server slots are still held", n)
			}
			if !e.svc.claim(owner.id) {
				t.Fatal("the person's slot is still held")
			}
			e.svc.release(owner.id)
			letGo()
		})
	}
}

func TestSettingsChangedBeforeTheCallSendNothingToTheOldEndpoint(t *testing.T) {
	cases := []struct {
		name   string
		change func(e *env, owner *client, ws int64, other *fakeAPI) map[string]any
		status int
		code   apierr.Code
	}{
		{"turned off", func(*env, *client, int64, *fakeAPI) map[string]any { return map[string]any{"engine": "off"} },
			http.StatusServiceUnavailable, apierr.CodeSpeechOff},
		{"another endpoint", func(_ *env, _ *client, _ int64, other *fakeAPI) map[string]any {
			return map[string]any{"api": map[string]any{"base_url": other.URL + "/v1", "api_key": fakeKey}}
		}, http.StatusConflict, apierr.CodeSpeechSettingsChanged},
		{"another path on the same host", func(e *env, _ *client, _ int64, _ *fakeAPI) map[string]any {
			return map[string]any{"api": map[string]any{"base_url": e.api.URL + "/v2"}}
		}, http.StatusConflict, apierr.CodeSpeechSettingsChanged},
		{"another model", func(*env, *client, int64, *fakeAPI) map[string]any {
			return map[string]any{"api": map[string]any{"model": "tts-other"}}
		}, http.StatusConflict, apierr.CodeSpeechSettingsChanged},
		{"another voice", func(*env, *client, int64, *fakeAPI) map[string]any {
			return map[string]any{"api": map[string]any{"voice": "echo"}}
		}, http.StatusConflict, apierr.CodeSpeechSettingsChanged},
		{"another key", func(*env, *client, int64, *fakeAPI) map[string]any {
			return map[string]any{"api": map[string]any{"api_key": "another-fake-key"}}
		}, http.StatusConflict, apierr.CodeSpeechSettingsChanged},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, egress.Policy{})
			owner, ws := e.setup()
			e.replies.allow(1, owner.id, true)
			e.useAPI(owner, ws)
			other := newFakeAPI(t)
			changed := false
			e.svc.beforeCall = func() {
				if changed {
					return
				}
				changed = true
				expect(t, owner.do(http.MethodPatch, route(ws, ""), c.change(e, owner, ws, other)), http.StatusOK)
			}
			rec := owner.do(http.MethodPost, route(ws, "synthesis"), ask(1))
			expect(t, rec, c.status)
			if codeOf(t, rec) != c.code {
				t.Fatalf("code = %s", codeOf(t, rec))
			}
			if e.api.calls() != 0 || other.calls() != 0 {
				t.Fatalf("the old endpoint got %d requests and the new one %d", e.api.calls(), other.calls())
			}
			if !changed {
				t.Fatal("the setting was never changed")
			}
			if len(e.svc.busy) != 0 {
				t.Fatal("a server slot is still held")
			}
		})
	}
}

func TestTheFinalSettingsReadCannotBeRaced(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	e.useAPI(owner, ws)
	var patchReturned atomic.Bool
	var returnedAtCall atomic.Bool
	e.api.mu.Lock()
	e.api.onCall = func() { returnedAtCall.Store(patchReturned.Load()) }
	e.api.mu.Unlock()
	patched := make(chan *httptest.ResponseRecorder, 1)
	var once sync.Once
	e.svc.afterSettingsRead = func() {
		once.Do(func() {
			go func() {
				rec := owner.do(http.MethodPatch, route(ws, ""), map[string]any{"api": map[string]any{"model": "tts-other"}})
				patchReturned.Store(true)
				patched <- rec
			}()
			deadline := time.Now().Add(300 * time.Millisecond)
			for !patchReturned.Load() && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
	rec := owner.do(http.MethodPost, route(ws, "synthesis"), ask(1))
	switch rec.Code {
	case http.StatusOK:
		if e.api.calls() != 1 {
			t.Fatalf("the old endpoint got %d requests", e.api.calls())
		}
	case http.StatusConflict:
		if e.api.calls() != 0 {
			t.Fatalf("a refused synthesis still reached the old endpoint %d times", e.api.calls())
		}
	default:
		t.Fatalf("status = %d, want 200 or 409; body %s", rec.Code, rec.Body.String())
	}
	if returnedAtCall.Load() {
		t.Fatal("the old endpoint was called after the settings update had returned")
	}
	select {
	case rec := <-patched:
		expect(t, rec, http.StatusOK)
	case <-time.After(10 * time.Second):
		t.Fatal("the settings update never returned")
	}
}

func TestAnUpdateDuringAHeldCallReturnsWithinTheCallsBound(t *testing.T) {
	e := newEnv(t, egress.Policy{}, func(c *Config) {
		c.ClientTimeout, c.SynthesisTimeout = time.Hour, 300*time.Millisecond
	})
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	e.useAPI(owner, ws)
	e.api.mu.Lock()
	e.api.entered, e.api.hold = make(chan struct{}, 1), make(chan struct{})
	e.api.mu.Unlock()
	t.Cleanup(func() { close(e.api.hold) })
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- owner.do(http.MethodPost, route(ws, "synthesis"), ask(1)) }()
	select {
	case <-e.api.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the call never reached the endpoint")
	}
	patched := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		patched <- owner.do(http.MethodPatch, route(ws, ""), map[string]any{"api": map[string]any{"model": "tts-other"}})
	}()
	select {
	case rec := <-patched:
		expect(t, rec, http.StatusOK)
	case <-time.After(10 * time.Second):
		t.Fatal("the settings update was still waiting long after the call's bound")
	}
	select {
	case rec := <-answered:
		expect(t, rec, http.StatusGatewayTimeout)
	case <-time.After(10 * time.Second):
		t.Fatal("the held call never ended")
	}
}

func TestReplyPartsAreBoundedAndBoundToTheReply(t *testing.T) {
	local := &fakeLocal{}
	e := newEnv(t, egress.Policy{}, func(c *Config) { c.Local = local })
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	original := strings.Repeat("é", 3999) + "\n\n" + strings.Repeat("界", 4001)
	e.replies.texts[1] = original
	request := ask(1)
	headers := make(http.Header)
	headers.Set("X-Speech-Parts", "1")
	rec := owner.doWithHeaders(http.MethodPost, route(ws, "synthesis"), request, headers)
	expect(t, rec, http.StatusOK)
	digest := rec.Header().Get("X-Speech-Digest")
	offset := 4000
	if rec.Header().Get("X-Speech-Next") != "4000" || digest == "" {
		t.Fatalf("headers: %v", rec.Header())
	}
	request["offset"], request["digest"] = offset, digest
	rec = owner.do(http.MethodPost, route(ws, "synthesis"), request)
	expect(t, rec, http.StatusOK)
	request["offset"] = 8000
	rec = owner.do(http.MethodPost, route(ws, "synthesis"), request)
	expect(t, rec, http.StatusOK)
	if rec.Header().Get("X-Speech-Next") != "0" || strings.Join(local.texts, "") != original {
		t.Fatalf("parts: %q", local.texts)
	}
	for _, part := range local.texts {
		if len([]rune(part)) > MaxRunes {
			t.Fatal("part too long")
		}
	}
	e.replies.texts[1] += "changed"
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), request), http.StatusConflict)
	e.replies.allow(1, owner.id, false)
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), request), http.StatusNotFound)
}

func TestMultipartRejectsOversizeRepliesBeforeSynthesis(t *testing.T) {
	local := &fakeLocal{}
	e := newEnv(t, egress.Policy{}, func(c *Config) { c.Local = local })
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	request := ask(1)
	request["offset"] = 0
	for _, input := range []string{
		strings.Repeat("a", maxReplyRunes+1),
		strings.Repeat(" ", maxReplyBytes) + "a",
	} {
		e.replies.texts[1] = input
		rec := owner.do(http.MethodPost, route(ws, "synthesis"), request)
		expect(t, rec, http.StatusRequestEntityTooLarge)
		if codeOf(t, rec) != apierr.CodeSpeechReplyTooLong || len(local.texts) != 0 {
			t.Fatalf("code = %s, the engine got %d texts", codeOf(t, rec), len(local.texts))
		}
	}
}

func TestPermissionSpeechChecksOwnerAndPendingQuestionAgain(t *testing.T) {
	local := &fakeLocal{}
	e := newEnv(t, egress.Policy{}, func(c *Config) { c.Local = local })
	owner, ws := e.setup()
	reader := e.join(owner, ws, "reader")
	e.replies.permissionOwner = owner.id
	e.replies.permissionText = "Bash touch x"
	e.replies.permissionIdentity = "first"
	request := map[string]any{"conversation": 1, "permission": "q1", "language": "pt-BR", "offset": 0}
	expect(t, reader.do(http.MethodPost, route(ws, "synthesis"), request), http.StatusNotFound)
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), request), http.StatusOK)
	if len(local.texts) != 1 || local.texts[0] != e.replies.permissionText {
		t.Fatalf("local input = %q", local.texts)
	}
	e.useAPI(owner, ws)
	rec := owner.do(http.MethodPost, route(ws, "synthesis"), request)
	expect(t, rec, http.StatusOK)
	if input := e.api.bodies[0]["input"]; input != "O agente precisa de sua permissão. Consulte os detalhes e responda na conversa." {
		t.Fatalf("hosted input = %q", input)
	}
	if rec.Header().Get("X-Speech-Next") != "0" || rec.Header().Get("X-Speech-Digest") == "" {
		t.Fatal("expected a single permission notice with a digest")
	}
	e.svc.beforeCall = func() { e.replies.permissionIdentity = "" }
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), request), http.StatusNotFound)
	if e.api.calls() != 1 {
		t.Fatalf("calls = %d", e.api.calls())
	}
	e.svc.beforeCall = func() { e.replies.permissionIdentity = "replacement" }
	e.replies.permissionIdentity = "first"
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), request), http.StatusConflict)
	e.svc.beforeCall = nil
	e.replies.permissionIdentity = "first"
	e.api.onCall = func() { e.replies.mu.Lock(); defer e.replies.mu.Unlock(); e.replies.permissionIdentity = "" }
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), request), http.StatusNotFound)
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), map[string]any{"conversation": 1, "permission": "q1", "entry": 7}), http.StatusBadRequest)
}

func TestAnUnavailableLocalVoiceCannotBeChosen(t *testing.T) {
	e := newEnv(t, egress.Policy{}, func(c *Config) {
		c.Local = newLocal(nil, t.TempDir(), "plan9/mips", http.DefaultClient)
	})
	owner, ws := e.setup()
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "api"}), http.StatusOK)
	rec := owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "local"})
	expect(t, rec, http.StatusBadRequest)
	if codeOf(t, rec) != apierr.CodeSpeechLocalNoBuild {
		t.Fatalf("code = %s", codeOf(t, rec))
	}
	st := decode[Status](t, owner.do(http.MethodGet, route(ws, ""), nil))
	if st.Settings.Engine != EngineAPI || !st.LocalEnabled || st.Local == nil || st.Local.State != LocalUnavailable ||
		st.Local.ErrorCode != apierr.CodeSpeechLocalNoBuild || st.Local.ErrorParams["platform"] != "plan9/mips" {
		t.Fatalf("status = %+v", st)
	}
}

func TestAnUnavailableLocalVoiceAlreadyChosenStillSavesOtherSettings(t *testing.T) {
	e := newEnv(t, egress.Policy{}, func(c *Config) {
		c.Local = newLocal(nil, t.TempDir(), "plan9/mips", http.DefaultClient)
	})
	owner, ws := e.setup()
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "local"}), http.StatusOK)
}
