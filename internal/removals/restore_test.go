package removals_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/removals"
	"taskto.ai/taskto/internal/serverkey"
)

const password = "fake-test-password"

type server struct {
	t     *testing.T
	db    *sql.DB
	svc   *auth.Service
	h     http.Handler
	setup string
}

func serve(t *testing.T, sqlDB *sql.DB, key *serverkey.Key) *server {
	t.Helper()
	setup := auth.NewSetupToken()
	svc := auth.New(sqlDB, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, SetupToken: setup, Key: key})
	t.Cleanup(func() { _ = svc.Shutdown(context.Background()) })
	mux := http.NewServeMux()
	svc.Routes(mux)
	return &server{t: t, db: sqlDB, svc: svc, h: svc.ClientAddr(auth.CSRF(mux, auth.RawBodyRoutes...)), setup: setup}
}

type browser struct {
	s      *server
	cookie *http.Cookie
	bearer string
}

func (s *server) browser() *browser { return &browser{s: s} }

func (b *browser) do(method, path string, body any) *httptest.ResponseRecorder {
	b.s.t.Helper()
	var r *http.Request
	if body == nil {
		r = httptest.NewRequest(method, path, nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			b.s.t.Fatal(err)
		}
		r = httptest.NewRequest(method, path, bytes.NewReader(raw))
	}
	if method != http.MethodGet {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.RemoteAddr = "192.0.2.1:1234"
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	if b.bearer != "" {
		r.Header.Set("Authorization", "Bearer "+b.bearer)
	}
	rec := httptest.NewRecorder()
	b.s.h.ServeHTTP(rec, r)
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			b.cookie = nil
		} else {
			b.cookie = c
		}
	}
	return rec
}

func (b *browser) want(rec *httptest.ResponseRecorder, status int) *httptest.ResponseRecorder {
	b.s.t.Helper()
	if rec.Code != status {
		b.s.t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body)
	}
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return v
}

func (s *server) join(owner *browser, ws int64, email string) (*browser, int64) {
	s.t.Helper()
	invite := decode[struct{ Token string }](s.t, owner.want(owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/invites", ws),
		map[string]string{"email": email, "role": "member"}), http.StatusCreated))
	b := s.browser()
	m := decode[auth.Me](s.t, b.want(b.do(http.MethodPost, "/api/invites/accept",
		map[string]string{"token": invite.Token, "name": "Someone", "password": password}), http.StatusCreated))
	return b, m.User.ID
}

func (s *server) count(q string, args ...any) int64 {
	s.t.Helper()
	return scalar(s.t, s.db, q, args...)
}

func TestARestoreKeepsOutEveryoneRemovedDisabledOrDeletedAfterItsSnapshot(t *testing.T) {
	ctx := context.Background()
	dataDir, logDir := t.TempDir(), filepath.Join(t.TempDir(), "removals")
	recorder := removals.NewRecorder()
	live, err := db.OpenServer(ctx, filepath.Join(dataDir, db.FileName), nil, recorder.BeforeCommit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = live.Close()
		_ = recorder.Close()
	})
	if _, err := dbtest.Migrate(ctx, live); err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	s := serve(t, live, key)
	if _, err := recorder.Start(ctx, live, logDir, removals.Appliers{Accounts: s.svc, Spaces: access.New(live, nil)}); err != nil {
		t.Fatal(err)
	}
	owner := s.browser()
	me := decode[auth.Me](t, owner.want(owner.do(http.MethodPost, "/api/setup", map[string]string{
		"email": "owner@example.com", "name": "Owner", "password": password, "workspace_name": "Home", "setup_token": s.setup,
	}), http.StatusCreated))
	ws := me.Workspaces[0].WorkspaceID
	bob, bobID := s.join(owner, ws, "bob@example.com")
	_, carolID := s.join(owner, ws, "carol@example.com")
	dave, daveID := s.join(owner, ws, "dave@example.com")
	erin, _, err := s.svc.ProvisionUser(ctx, ws, auth.ProvisionInput{Issuer: "https://idp.example.test", ExternalID: "erin", Email: "erin@example.com", Name: "Erin", Active: true})
	if err != nil {
		t.Fatal(err)
	}
	directory := s.svc.ProvisionedFeed(auth.ProvisionedByDirectory)
	frank, _, err := directory.ProvisionUser(ctx, ws, auth.ProvisionInput{Issuer: "https://accounts.google.com", ExternalID: "frank", Email: "frank@example.com", Name: "Frank", Active: true})
	if err != nil {
		t.Fatal(err)
	}
	before := &browser{s: s}
	token := decode[struct {
		Token string `json:"token"`
	}](t, bob.want(bob.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", ws), map[string]string{"name": "laptop"}), http.StatusCreated)).Token
	before.bearer = token
	before.want(before.do(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", ws), nil), http.StatusOK)
	if _, err := live.Exec(`INSERT INTO scheduled_jobs (kind, user_id, workspace_id, dedupe_key, run_at, created_at, updated_at)
		VALUES ('routine.run', ?, ?, 'r1', '2099-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z')`, bobID, ws); err != nil {
		t.Fatal(err)
	}

	var archive bytes.Buffer
	if _, err := backup.Create(ctx, dataDir, "test", &archive, backup.Options{}); err != nil {
		t.Fatal(err)
	}

	owner.want(owner.do(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/members/%d", ws, bobID), nil), http.StatusNoContent)
	owner.want(owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/members/%d/disable", ws, carolID), nil), http.StatusNoContent)
	dave.want(dave.do(http.MethodPost, "/api/me/deletion", map[string]string{"password": password}), http.StatusAccepted)
	if err := s.svc.RemoveProvisionedUser(ctx, ws, erin.ID); err != nil {
		t.Fatal(err)
	}
	if err := directory.RemoveProvisionedUser(ctx, ws, frank.ID); err != nil {
		t.Fatal(err)
	}

	restoredDir := filepath.Join(t.TempDir(), "restored")
	var res removals.Result
	after := func(ctx context.Context, ex backup.Extracted) error {
		c, err := removals.Read(logDir)
		if err != nil {
			return err
		}
		sqlDB, err := db.Open(ctx, filepath.Join(ex.DataDir, db.FileName))
		if err != nil {
			return err
		}
		defer sqlDB.Close()
		res, err = removals.Replay(ctx, sqlDB, c, appliers(sqlDB), false)
		return err
	}
	if _, err := backup.RestoreWith(ctx, bytes.NewReader(archive.Bytes()), restoredDir, after); err != nil {
		t.Fatal(err)
	}
	restored := openCopy(t, filepath.Join(restoredDir, db.FileName))
	restoredKey, err := serverkey.LoadExisting(restoredDir)
	if err != nil {
		t.Fatal(err)
	}
	r := serve(t, restored, restoredKey)
	if res.Applied == 0 {
		t.Fatalf("the replay applied nothing: %+v", res)
	}

	for _, email := range []string{"carol@example.com", "dave@example.com"} {
		b := r.browser()
		if rec := b.do(http.MethodPost, "/api/login", map[string]string{"email": email, "password": password}); rec.Code == http.StatusOK {
			t.Errorf("%s signed in after the restore", email)
		}
	}
	again := r.browser()
	again.want(again.do(http.MethodPost, "/api/login", map[string]string{"email": "bob@example.com", "password": password}), http.StatusOK)
	if rec := again.do(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", ws), nil); rec.Code == http.StatusOK {
		t.Error("a member removed after the snapshot reads the workspace after the restore")
	}
	withToken := &browser{s: r, bearer: token}
	if rec := withToken.do(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", ws), nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("a token made before the snapshot works after the restore: %d", rec.Code)
	}
	for _, who := range []int64{erin.ID, frank.ID} {
		if r.count(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id = ?`, ws, who) != 0 {
			t.Errorf("user %d, removed by provisioning after the snapshot, is a member again", who)
		}
		if r.count(`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NOT NULL`, who) != 1 {
			t.Errorf("user %d, disabled by provisioning after the snapshot, is active again", who)
		}
	}
	if r.count(`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NOT NULL`, carolID) != 1 {
		t.Error("an account disabled after the snapshot is active again")
	}
	if r.count(`SELECT count(*) FROM account_deletions WHERE user_id = ?`, daveID) != 1 {
		t.Error("an account deletion requested after the snapshot is not pending again")
	}
	if r.count(`SELECT count(*) FROM scheduled_jobs WHERE user_id = ? AND workspace_id = ?`, bobID, ws) != 0 {
		t.Error("a removed member's routine would run again after the restore")
	}
	if n := r.count(`SELECT count(*) FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.workspace_id = ? AND u.disabled_at IS NULL`, ws); n != 1 {
		t.Errorf("%d active members after the restore, want the owner alone", n)
	}
}
