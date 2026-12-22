package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func openBusyDB(t *testing.T, wait time.Duration) *sql.DB {
	t.Helper()
	ctx := context.Background()
	sqlDB, err := db.OpenWithBusyWait(ctx, filepath.Join(t.TempDir(), db.FileName), wait)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	return sqlDB
}

func holdWriteLock(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	var holder *sql.Tx
	var err error
	dbtest.Apart(func() {
		if holder, err = sqlDB.BeginTx(context.Background(), nil); err == nil {
			_, err = holder.Exec(`INSERT INTO workspaces (name) VALUES ('Held')`)
		}
	})
	if holder != nil {
		t.Cleanup(func() { _ = holder.Rollback() })
	}
	if err != nil {
		t.Fatal(err)
	}
}

func setupRequest(ctx context.Context, token string) *http.Request {
	body, _ := json.Marshal(map[string]any{
		"email": "alice@example.com", "name": "Alice", "password": fakePassword, "workspace_name": "One", "setup_token": token,
	})
	r := httptest.NewRequest(http.MethodPost, "/api/setup", bytes.NewReader(body)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	return r
}

func busyStack(t *testing.T, wait time.Duration) (http.Handler, *sql.DB, string) {
	t.Helper()
	sqlDB := openBusyDB(t, wait)
	token := auth.NewSetupToken()
	h := newHandler(t, sqlDB, Options{Auth: auth.Options{
		InsecureCookies: true, SetupToken: token, HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1},
	}})
	return h, sqlDB, token
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return body.Code
}

func TestAWriteThatCannotGetTheDatabaseAnswersBusyRetry(t *testing.T) {
	h, sqlDB, token := busyStack(t, 50*time.Millisecond)
	holdWriteLock(t, sqlDB)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, setupRequest(context.Background(), token))
	if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != string(apierr.CodeBusyRetry) {
		t.Fatalf("answer = %d %s, want 503 busy_retry", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got != "2" {
		t.Fatalf("Retry-After = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if bytes.Count(rec.Body.Bytes(), []byte("\n")) != 1 {
		t.Fatalf("body = %q, want one JSON line", rec.Body.String())
	}
}

func TestTheRequestWorksAgainOnceTheLockIsFree(t *testing.T) {
	h, sqlDB, token := busyStack(t, 50*time.Millisecond)
	var holder *sql.Tx
	var err error
	dbtest.Apart(func() { holder, err = sqlDB.BeginTx(context.Background(), nil) })
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, setupRequest(context.Background(), token))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("answer = %d %s", rec.Code, rec.Body.String())
	}
	if err := holder.Rollback(); err != nil {
		t.Fatal(err)
	}
	var workspaces int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM workspaces`).Scan(&workspaces); err != nil || workspaces != 0 {
		t.Fatalf("workspaces = %d, %v after the refused request", workspaces, err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, setupRequest(context.Background(), token))
	if rec.Code != http.StatusCreated {
		t.Fatalf("retry = %d %s", rec.Code, rec.Body.String())
	}
}

func TestABusyAnswerLeaksNoConnection(t *testing.T) {
	h, sqlDB, token := busyStack(t, 20*time.Millisecond)
	holdWriteLock(t, sqlDB)
	for range 25 {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, setupRequest(context.Background(), token))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("answer = %d %s", rec.Code, rec.Body.String())
		}
		if inUse := sqlDB.Stats().InUse; inUse != 1 {
			t.Fatalf("%d connections in use, want only the lock holder's", inUse)
		}
	}
}

func openIdle(t *testing.T, sqlDB *sql.DB, count int) {
	t.Helper()
	sqlDB.SetMaxIdleConns(count)
	conns := make([]*sql.Conn, count)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var wg sync.WaitGroup
	for i := range conns {
		wg.Go(func() {
			var err error
			if conns[i], err = sqlDB.Conn(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}
	for _, conn := range conns {
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadsAndHealthAnswerWhileManyWritersWait(t *testing.T) {
	const writers = 64
	h, sqlDB, _ := busyStack(t, 20*time.Second)
	openIdle(t, sqlDB, writers+3)
	var holder *sql.Tx
	var err error
	dbtest.Apart(func() { holder, err = sqlDB.BeginTx(context.Background(), nil) })
	if err != nil {
		t.Fatal(err)
	}
	written := make(chan error, writers)
	for range writers {
		go func() {
			_, err := sqlDB.Exec(`INSERT INTO workspaces (name) VALUES ('Waited')`)
			written <- err
		}()
	}
	for deadline := time.Now().Add(10 * time.Second); sqlDB.Stats().InUse < writers+1; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d connections in use, want the writers' and the holder's", sqlDB.Stats().InUse)
		}
	}
	for _, path := range []string{"/healthz", "/api/setup"} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx))
		cancel()
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	if len(written) != 0 {
		t.Error("a writer went through while the lock was held")
	}
	if err := holder.Rollback(); err != nil {
		t.Fatal(err)
	}
	for range writers {
		if err := <-written; err != nil {
			t.Fatal(err)
		}
	}
}

func TestACancelledRequestDoesNotAnswerBusyRetry(t *testing.T) {
	h, sqlDB, token := busyStack(t, 5*time.Second)
	holdWriteLock(t, sqlDB)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	rec := httptest.NewRecorder()
	start := time.Now()
	h.ServeHTTP(rec, setupRequest(ctx, token))
	if time.Since(start) > 3*time.Second {
		t.Fatalf("the request waited %v for the lock after its context ended", time.Since(start))
	}
	if rec.Code == http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "" || bytes.Contains(rec.Body.Bytes(), []byte(apierr.CodeBusyRetry)) {
		t.Fatalf("answer = %d %s, want the answer of a cancelled request", rec.Code, rec.Body.String())
	}
}

func busyThen(sqlDB *sql.DB, then func(w http.ResponseWriter, r *http.Request)) http.Handler {
	return busyRetry(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = sqlDB.ExecContext(r.Context(), `INSERT INTO workspaces (name) VALUES ('Refused')`)
		then(w, r)
	}))
}

func TestOnlyAFailureAfterABusyReturnBecomesBusyRetry(t *testing.T) {
	sqlDB := openBusyDB(t, 20*time.Millisecond)
	holdWriteLock(t, sqlDB)
	free := openBusyDB(t, 20*time.Millisecond)

	failure := func(w http.ResponseWriter, _ *http.Request) { apierr.Internal(w) }
	conflict := func(w http.ResponseWriter, _ *http.Request) {
		apierr.Write(w, http.StatusConflict, apierr.CodeNotFound, "x")
	}
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }

	cases := []struct {
		name   string
		db     *sql.DB
		handle func(http.ResponseWriter, *http.Request)
		status int
		code   string
	}{
		{"busy then internal", sqlDB, failure, http.StatusServiceUnavailable, "busy_retry"},
		{"busy then another status", sqlDB, conflict, http.StatusConflict, "not_found"},
		{"busy then success", sqlDB, ok, http.StatusNoContent, ""},
		{"internal with no busy", free, failure, http.StatusInternalServerError, "internal"},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		busyThen(c.db, c.handle).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
		if rec.Code != c.status {
			t.Fatalf("%s: status = %d, want %d", c.name, rec.Code, c.status)
		}
		if c.code != "" && errorCode(t, rec) != c.code {
			t.Fatalf("%s: code = %q, want %q", c.name, errorCode(t, rec), c.code)
		}
		if (rec.Header().Get("Retry-After") != "") != (c.code == "busy_retry") {
			t.Fatalf("%s: Retry-After = %q", c.name, rec.Header().Get("Retry-After"))
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx)
	busyRetry(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = sqlDB.ExecContext(context.WithoutCancel(r.Context()), `INSERT INTO workspaces (name) VALUES ('Refused')`)
		cancel()
		apierr.Internal(w)
	})).ServeHTTP(rec, r)
	if rec.Code != http.StatusInternalServerError || errorCode(t, rec) != "internal" {
		t.Fatalf("cancelled request = %d %s, want it answered as before", rec.Code, rec.Body.String())
	}
}
