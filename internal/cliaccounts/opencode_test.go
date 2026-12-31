//go:build unix

package cliaccounts

import (
	"bytes"
	"context"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

const openCodeScript = `#!/bin/sh
state="$XDG_DATA_HOME"
mkdir -p "$state"
case "$*" in
"auth list --standalone --format json")
  if [ -s "$state/credential" ]; then
    printf '%s' '[{"id":"openai","name":"OpenAI","connections":[{"type":"credential","id":"taskto-openai","label":"TaskTo","method":"key"}]}]'
  else
    printf '%s' '[]'
  fi
  ;;
"auth import --standalone")
  input=$(cat)
  echo import >> "@DIR@/calls"
  case "$input" in
    *reject*) printf '%s' "$input" >&2; exit 3 ;;
    *ghost*) exit 0 ;;
    *lost*) printf '%s' installed > "$state/credential"; exit 4 ;;
    *hold*)
      echo held >> "@DIR@/held"
      while [ ! -e "@DIR@/release" ]; do sleep 0.05; done
      ;;
  esac
  printf '%s' installed > "$state/credential"
  ;;
*) exit 1 ;;
esac
`

type openCodeFixture struct {
	t   *testing.T
	dir string
}

func (f openCodeFixture) calls() int {
	raw, err := os.ReadFile(filepath.Join(f.dir, "calls"))
	if err != nil {
		return 0
	}
	return strings.Count(string(raw), "import")
}

func (f openCodeFixture) release() {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, "release"), nil, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f openCodeFixture) held() bool {
	_, err := os.Stat(filepath.Join(f.dir, "held"))
	return err == nil
}

func newOpenCodeEnv(t *testing.T) (*env, openCodeFixture) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "opencode")
	if err := os.WriteFile(bin, []byte(strings.ReplaceAll(openCodeScript, "@DIR@", dir)), 0o700); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, LocalUnsafe, func(cfg *cliworker.Config) { cfg.Bins[cliworker.OpenCode] = bin })
	return e, openCodeFixture{t: t, dir: dir}
}

func (e *env) credential(user int64, slot cliworker.Slot) string {
	e.t.Helper()
	return filepath.Join(e.dirsSlot(user, cliworker.OpenCode, slot).ConfigOf(cliworker.OpenCode, slot), "data", "credential")
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (c *client) importKey(id, key string) *httptest.ResponseRecorder {
	c.e.t.Helper()
	return c.do(http.MethodPost, base+"/"+id+"/key", map[string]string{"key": key})
}

func (c *client) codeOf(rec *httptest.ResponseRecorder) apierr.Code {
	c.e.t.Helper()
	return decode[struct {
		Code apierr.Code `json:"code"`
	}](c.e.t, rec).Code
}

func (e *env) auditCount(action string) int { return len(e.events(0, action)) }

const (
	keyGood   = "synthetic-opencode-key-good"
	keyReject = "synthetic-opencode-key-reject"
	keyLost   = "synthetic-opencode-key-lost"
	keyGhost  = "synthetic-opencode-key-ghost"
	keyHold   = "synthetic-opencode-key-hold"
)

func TestOpenCodeConnectCheckAndDisconnect(t *testing.T) {
	e, fx := newOpenCodeEnv(t)
	owner, _ := e.setup()

	a := owner.accountByID("opencode")
	if !a.Available || a.State != Disconnected || a.CLI != cliworker.OpenCode || a.Name != "OpenCode" || a.Login != nil {
		t.Fatalf("before connecting: %+v", a)
	}

	rec := owner.importKey("opencode", keyGood)
	expect(t, rec, http.StatusOK)
	if got := decode[Account](t, rec); got.State != Connected || got.AuthMethod != "api_key" || got.ID != "opencode" {
		t.Fatalf("connected = %+v", got)
	}
	if strings.Contains(rec.Body.String(), keyGood) {
		t.Fatal("the key is in the response")
	}
	if !exists(e.credential(owner.id, "")) || fx.calls() != 1 {
		t.Fatalf("credential written = %v, import calls = %d", exists(e.credential(owner.id, "")), fx.calls())
	}
	if a := owner.accountByID("opencode"); a.State != Connected {
		t.Fatalf("listed = %+v", a)
	}

	rec = owner.do(http.MethodPost, base+"/opencode/check", nil)
	expect(t, rec, http.StatusOK)
	if got := decode[Account](t, rec); got.State != Connected {
		t.Fatalf("checked = %+v", got)
	}
	if fx.calls() != 1 {
		t.Fatalf("a check imported again: %d calls", fx.calls())
	}

	expect(t, owner.do(http.MethodDelete, base+"/opencode", nil), http.StatusNoContent)
	if exists(e.credential(owner.id, "")) {
		t.Fatal("the credential survived the disconnect")
	}
	if a := owner.accountByID("opencode"); a.State != Disconnected {
		t.Fatalf("after disconnect: %+v", a)
	}
	var rows int
	if err := e.db.QueryRow(`SELECT count(*) FROM cli_accounts WHERE user_id = ? AND cli = 'opencode'`, owner.id).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("rows = %d, %v", rows, err)
	}

	connected, disconnected := e.events(0, audit.CLIAccountConnected), e.events(0, audit.CLIAccountDisconnected)
	if len(connected) != 1 || len(disconnected) != 1 {
		t.Fatalf("events: connected %d, disconnected %d", len(connected), len(disconnected))
	}
	for _, ev := range append(connected, disconnected...) {
		if ev.WorkspaceID != nil || *ev.ActorID != owner.id || ev.TargetType != audit.TargetUser || *ev.TargetID != owner.id ||
			ev.Details["cli"] != "opencode" || ev.Details["slot"] != float64(1) || len(ev.Details) != 2 || ev.TargetCreatedAt == nil {
			t.Fatalf("event = %+v", ev)
		}
	}
	audittest.NoSecrets(t, e.db, map[string]string{"key": keyGood})
}

func TestOpenCodeKeyNeverLeaks(t *testing.T) {
	e, fx := newOpenCodeEnv(t)
	owner, _ := e.setup()
	var logs bytes.Buffer
	logger, output, flags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() {
		slog.SetDefault(logger)
		log.SetOutput(output)
		log.SetFlags(flags)
	})

	for _, key := range []string{keyReject, keyLost, keyGhost, keyGood} {
		rec := owner.importKey("opencode", key)
		if strings.Contains(rec.Body.String(), key) || strings.Contains(rec.Header().Get("Cache-Control")+rec.Header().Get("Location"), key) {
			t.Errorf("the key %q is in the reply: %s", key, rec.Body.String())
		}
	}
	rec := owner.importKey("opencode", "bad key with spaces "+keyGood)
	expect(t, rec, http.StatusBadRequest)
	if strings.Contains(rec.Body.String(), keyGood) {
		t.Error("a refused key is echoed")
	}
	if fx.calls() != 4 {
		t.Fatalf("calls = %d", fx.calls())
	}
	for _, key := range []string{keyReject, keyLost, keyGhost, keyGood} {
		if strings.Contains(logs.String(), key) {
			t.Errorf("the key %q is in the logs: %s", key, logs.String())
		}
	}
	audittest.NoSecrets(t, e.db, map[string]string{"rejected": keyReject, "lost": keyLost, "ghost": keyGhost, "good": keyGood})
}

func TestOpenCodeUnconfirmedImportIsNeverReplayedAndCanBeRecovered(t *testing.T) {
	e, fx := newOpenCodeEnv(t)
	owner, _ := e.setup()

	rec := owner.importKey("opencode", keyLost)
	expect(t, rec, http.StatusBadGateway)
	if owner.codeOf(rec) != apierr.CodeCLIOpenCodeUnconfirmed {
		t.Fatalf("code = %s", rec.Body.String())
	}
	if fx.calls() != 1 {
		t.Fatalf("the import ran %d times", fx.calls())
	}
	if a := owner.accountByID("opencode"); a.State != Disconnected {
		t.Fatalf("an unconfirmed import made a row: %+v", a)
	}
	if e.auditCount(audit.CLIAccountConnected) != 0 {
		t.Fatal("an unconfirmed import was audited as a connection")
	}
	if !exists(e.credential(owner.id, "")) {
		t.Fatal("the fixture should have installed the credential before losing the acknowledgement")
	}

	rec = owner.do(http.MethodPost, base+"/opencode/check", nil)
	expect(t, rec, http.StatusOK)
	if got := decode[Account](t, rec); got.State != Connected {
		t.Fatalf("a check did not recover the account: %+v", got)
	}
	if fx.calls() != 1 || e.auditCount(audit.CLIAccountConnected) != 1 {
		t.Fatalf("calls %d, connected events %d", fx.calls(), e.auditCount(audit.CLIAccountConnected))
	}
	expect(t, owner.do(http.MethodPost, base+"/opencode/check", nil), http.StatusOK)
	if e.auditCount(audit.CLIAccountConnected) != 1 {
		t.Fatal("a second check that changed nothing was audited")
	}

	expect(t, owner.do(http.MethodDelete, base+"/opencode", nil), http.StatusNoContent)
	if exists(e.credential(owner.id, "")) {
		t.Fatal("the disconnect left the credential")
	}
	if fx.calls() != 1 {
		t.Fatalf("a disconnect imported: %d", fx.calls())
	}
}

func TestOpenCodeImportThatIsRefusedOrSucceedsWithoutACredentialMakesNoAccount(t *testing.T) {
	e, fx := newOpenCodeEnv(t)
	owner, _ := e.setup()
	baseline := len(e.events(0, ""))
	for i, key := range []string{keyReject, keyGhost} {
		rec := owner.importKey("opencode", key)
		expect(t, rec, http.StatusBadGateway)
		if owner.codeOf(rec) != apierr.CodeCLIOpenCodeUnconfirmed || fx.calls() != i+1 {
			t.Fatalf("%s: %s, calls %d", key, rec.Body.String(), fx.calls())
		}
		expect(t, owner.do(http.MethodPost, base+"/opencode/check", nil), http.StatusOK)
		var rows int
		if err := e.db.QueryRow(`SELECT count(*) FROM cli_accounts WHERE cli = 'opencode'`).Scan(&rows); err != nil || rows != 0 {
			t.Fatalf("%s: rows = %d, %v", key, rows, err)
		}
	}
	if n := len(e.events(0, "")); n != baseline {
		t.Fatalf("refused imports recorded %d events", n-baseline)
	}
}

func TestOpenCodeInvalidKeysAreRefusedBeforeAnythingRunsOrIsRecorded(t *testing.T) {
	e, fx := newOpenCodeEnv(t)
	owner, _ := e.setup()
	baseline := len(e.events(0, ""))
	for name, key := range map[string]string{
		"empty": "", "blank": "   ", "inner space": "two words", "newline inside": "one\ntwo", "control": "one\x01two",
		"too long": strings.Repeat("k", maxOpenCodeKey+1), "tab": "a\tb",
	} {
		rec := owner.importKey("opencode", key)
		expect(t, rec, http.StatusBadRequest)
		if owner.codeOf(rec) != apierr.CodeCLIOpenCodeKeyInvalid {
			t.Errorf("%s: %s", name, rec.Body.String())
		}
	}
	expect(t, owner.do(http.MethodPost, base+"/opencode/key", map[string]any{"key": "x", "extra": 1}), http.StatusBadRequest)
	expect(t, owner.do(http.MethodPost, base+"/opencode/key", map[string]any{}), http.StatusBadRequest)
	if fx.calls() != 0 {
		t.Fatalf("the CLI ran %d times", fx.calls())
	}
	if n := len(e.events(0, "")); n != baseline {
		t.Fatalf("refusals recorded %d events", n-baseline)
	}
	rec := owner.importKey("opencode", "  "+keyGood+"\n")
	expect(t, rec, http.StatusOK)
}

func TestOpenCodeRoutesAreTheCallersOwn(t *testing.T) {
	e, fx := newOpenCodeEnv(t)
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com")
	expect(t, owner.importKey("opencode", keyGood), http.StatusOK)
	expect(t, owner.importKey("opencode-2", keyGood), http.StatusOK)
	ownerCredential := e.credential(owner.id, "")

	if a := other.accountByID("opencode"); a.State != Disconnected {
		t.Fatalf("another user sees the owner's account: %+v", a)
	}
	rec := other.do(http.MethodPost, base+"/opencode/check", nil)
	expect(t, rec, http.StatusOK)
	if got := decode[Account](t, rec); got.State != Disconnected {
		t.Fatalf("another user's check: %+v", got)
	}
	expect(t, other.do(http.MethodDelete, base+"/opencode", nil), http.StatusNoContent)
	expect(t, other.do(http.MethodDelete, base+"/opencode-2", nil), http.StatusNoContent)
	if !exists(ownerCredential) || !exists(e.credential(owner.id, "2")) {
		t.Fatal("another user's disconnect removed the owner's credential")
	}
	for _, id := range []string{"opencode", "opencode-2"} {
		if a := owner.accountByID(id); a.State != Connected {
			t.Fatalf("another user changed the owner's %s: %+v", id, a)
		}
	}
	if n := e.auditCount(audit.CLIAccountDisconnected); n != 0 {
		t.Fatalf("disconnecting slots that held nothing recorded %d events", n)
	}

	expect(t, other.importKey("opencode-3", keyGood), http.StatusOK)
	if exists(e.credential(owner.id, "3")) {
		t.Fatal("another user's import reached the owner's directory")
	}
	if !exists(e.credential(other.id, "3")) || fx.calls() != 3 {
		t.Fatalf("calls = %d", fx.calls())
	}

	anon := &client{e: e}
	expect(t, anon.importKey("opencode", keyGood), http.StatusUnauthorized)
	expect(t, anon.do(http.MethodPost, base+"/opencode/check", nil), http.StatusUnauthorized)
	expect(t, anon.do(http.MethodDelete, base+"/opencode", nil), http.StatusUnauthorized)
	if fx.calls() != 3 {
		t.Fatalf("an anonymous call reached the CLI: %d", fx.calls())
	}
}

func TestOpenCodeSlotsAreSeparate(t *testing.T) {
	e, _ := newOpenCodeEnv(t)
	owner, _ := e.setup()
	expect(t, owner.importKey("opencode", keyGood), http.StatusOK)
	expect(t, owner.importKey("opencode-2", keyGood), http.StatusOK)
	expect(t, owner.importKey("opencode-3", keyGood), http.StatusOK)
	var ids []string
	for _, a := range owner.list().Accounts {
		if a.CLI == cliworker.OpenCode {
			ids = append(ids, a.ID)
		}
	}
	if strings.Join(ids, " ") != "opencode opencode-2 opencode-3" {
		t.Fatalf("listed = %v", ids)
	}
	expect(t, owner.do(http.MethodDelete, base+"/opencode-2", nil), http.StatusNoContent)
	if exists(e.credential(owner.id, "2")) || !exists(e.credential(owner.id, "")) || !exists(e.credential(owner.id, "3")) {
		t.Fatal("disconnecting one slot touched another")
	}
	if owner.accountByID("opencode").State != Connected || owner.accountByID("opencode-3").State != Connected {
		t.Fatal("disconnecting one slot changed another's state")
	}
	for _, bad := range []string{"opencode-1", "opencode-10", "opencode-s1", "opencode-"} {
		expect(t, owner.do(http.MethodPost, base+"/"+bad+"/key", map[string]string{"key": keyGood}), http.StatusNotFound)
		expect(t, owner.do(http.MethodDelete, base+"/"+bad, nil), http.StatusNotFound)
	}
}

func TestOpenCodeDisconnectWaitsForAnImportThatIsRunning(t *testing.T) {
	e, fx := newOpenCodeEnv(t)
	owner, _ := e.setup()

	imported := make(chan *httptest.ResponseRecorder, 1)
	go func() { imported <- owner.importKey("opencode", keyHold) }()
	eventually(t, "the import never started", fx.held)

	disconnected := make(chan *httptest.ResponseRecorder, 1)
	go func() { disconnected <- owner.do(http.MethodDelete, base+"/opencode", nil) }()
	select {
	case rec := <-disconnected:
		t.Fatalf("the disconnect did not wait for the import: %d", rec.Code)
	case <-time.After(400 * time.Millisecond):
	}
	fx.release()
	expect(t, <-imported, http.StatusOK)
	expect(t, <-disconnected, http.StatusNoContent)

	if exists(e.credential(owner.id, "")) {
		t.Fatal("a credential survived the disconnect")
	}
	var rows int
	if err := e.db.QueryRow(`SELECT count(*) FROM cli_accounts WHERE cli = 'opencode'`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("a connected row survived the disconnect: %d, %v", rows, err)
	}
	connected, disconnected2 := e.events(0, audit.CLIAccountConnected), e.events(0, audit.CLIAccountDisconnected)
	if len(connected) != 1 || len(disconnected2) != 1 || connected[0].ID > disconnected2[0].ID {
		t.Fatalf("events out of order: %+v %+v", connected, disconnected2)
	}
}

func TestOpenCodeStaysOutOfSwitchingAndTurns(t *testing.T) {
	e, _ := newOpenCodeEnv(t)
	owner, _ := e.setup()
	expect(t, owner.importKey("opencode", keyGood), http.StatusOK)
	owner.connect(cliworker.Claude)

	rows, err := e.svc.own(context.Background(), owner.id, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ref.cli == cliworker.OpenCode {
			t.Fatalf("an OpenCode row is offered to switching and hops: %+v", r)
		}
	}
	if own, err := e.svc.own(context.Background(), owner.id, cliworker.OpenCode); err != nil || len(own) != 1 {
		t.Fatalf("own(opencode) = %d, %v", len(own), err)
	}

	rec := owner.do(http.MethodGet, "/api/me/cli-switching", nil)
	expect(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), "opencode") {
		t.Fatalf("switching lists OpenCode: %s", rec.Body.String())
	}
	rec = owner.do(http.MethodPut, "/api/me/cli-switching", map[string]any{"queue": []map[string]any{{"account": "opencode"}}})
	if rec.Code < 400 {
		t.Fatalf("OpenCode was put in the switching queue: %d %s", rec.Code, rec.Body.String())
	}

	for _, c := range e.svc.queueCandidatesOf(t, owner.id) {
		if c.cli() == cliworker.OpenCode {
			t.Fatalf("OpenCode is a switching candidate: %+v", c)
		}
	}
}

func (s *Service) queueCandidatesOf(t *testing.T, user int64) []choice {
	t.Helper()
	var accounts []int64
	rows, err := s.db.Query(`SELECT id FROM cli_accounts WHERE user_id = ?`, user)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		accounts = append(accounts, id)
	}
	rows.Close()
	for i, id := range accounts {
		if _, err := s.db.Exec(`INSERT INTO cli_switch_queue (user_id, position, account_id) VALUES (?, ?, ?)`, user, i+1, id); err != nil {
			t.Fatal(err)
		}
	}
	out, err := s.candidates(context.Background(), conversations.Principal{User: user, Workspace: 1})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestOpenCodeNeedsItsBinaryAndTheGenericRoutesRefuseIt(t *testing.T) {
	e := newEnv(t, LocalUnsafe, nil)
	owner, _ := e.setup()
	baseline := len(e.events(0, ""))
	for _, a := range owner.list().Accounts {
		if a.CLI == cliworker.OpenCode {
			t.Fatalf("OpenCode is listed with no binary: %+v", a)
		}
	}
	for _, rc := range []struct{ method, path string }{
		{http.MethodPost, base + "/opencode/key"}, {http.MethodPost, base + "/opencode/check"}, {http.MethodDelete, base + "/opencode"},
	} {
		rec := owner.do(rc.method, rc.path, map[string]string{"key": keyGood})
		expect(t, rec, http.StatusServiceUnavailable)
		if owner.codeOf(rec) != apierr.CodeCLINotInstalled {
			t.Errorf("%s %s: %s", rc.method, rc.path, rec.Body.String())
		}
	}
	if n := len(e.events(0, "")); n != baseline {
		t.Fatalf("refusals recorded %d events", n-baseline)
	}

	e2, fx := newOpenCodeEnv(t)
	o2, _ := e2.setup()
	for _, rc := range []struct{ method, path string }{
		{http.MethodPost, base + "/opencode/login"}, {http.MethodGet, base + "/opencode/login"}, {http.MethodPost, base + "/opencode/login/code"},
		{http.MethodDelete, base + "/opencode/login"}, {http.MethodPatch, base + "/opencode"}, {http.MethodPost, base + "/claude/key"},
		{http.MethodPost, base + "/opencode-2/login"},
	} {
		rec := o2.do(rc.method, rc.path, map[string]string{"label": "x", "code": "x", "key": keyGood})
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s = %d", rc.method, rc.path, rec.Code)
		}
	}
	if fx.calls() != 0 {
		t.Fatalf("the CLI ran %d times", fx.calls())
	}
}

func (e *env) serveRemote() *cliworker.Remote {
	e.t.Helper()
	dir, err := os.MkdirTemp("", "ocw")
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "w.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		e.t.Fatal(err)
	}
	srv := &http.Server{Handler: e.worker.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	e.t.Cleanup(func() { _ = srv.Close() })
	return cliworker.NewRemote(sock)
}

func TestOpenCodeThroughARemoteWorker(t *testing.T) {
	e, fx := newOpenCodeEnv(t)
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com")
	e.swappable().use(RemoteWorker(e.serveRemote()))

	if a := owner.accountByID("opencode"); !a.Available || a.State != Disconnected {
		t.Fatalf("remote listing: %+v", a)
	}
	expect(t, owner.importKey("opencode-2", keyGood), http.StatusOK)
	if fx.calls() != 1 || !exists(e.credential(owner.id, "2")) {
		t.Fatalf("calls %d", fx.calls())
	}
	rec := owner.importKey("opencode", keyLost)
	expect(t, rec, http.StatusBadGateway)
	if owner.codeOf(rec) != apierr.CodeCLIOpenCodeUnconfirmed || fx.calls() != 2 {
		t.Fatalf("%s, calls %d", rec.Body.String(), fx.calls())
	}
	expect(t, owner.do(http.MethodPost, base+"/opencode/check", nil), http.StatusOK)
	if owner.accountByID("opencode").State != Connected {
		t.Fatal("the check did not recover the remote account")
	}

	expect(t, other.do(http.MethodDelete, base+"/opencode-2", nil), http.StatusNoContent)
	if !exists(e.credential(owner.id, "2")) {
		t.Fatal("another user's remote disconnect removed the owner's credential")
	}
	if n := e.auditCount(audit.CLIAccountDisconnected); n != 0 {
		t.Fatalf("a remote disconnect of an empty slot recorded %d events", n)
	}
	expect(t, owner.do(http.MethodDelete, base+"/opencode-2", nil), http.StatusNoContent)
	if exists(e.credential(owner.id, "2")) || !exists(e.credential(owner.id, "")) {
		t.Fatal("the remote disconnect removed the wrong slot")
	}
	expect(t, owner.do(http.MethodDelete, base+"/opencode", nil), http.StatusNoContent)
	if exists(e.credential(owner.id, "")) {
		t.Fatal("the remote disconnect left the credential")
	}
	if n := e.auditCount(audit.CLIAccountDisconnected); n != 2 {
		t.Fatalf("remote disconnects of two used slots recorded %d events", n)
	}
}

func TestOpenCodeWithAnUnreachableWorkerIsNotReady(t *testing.T) {
	e, fx := newOpenCodeEnv(t)
	owner, _ := e.setup()
	dir, err := os.MkdirTemp("", "gone")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	e.swappable().use(RemoteWorker(cliworker.NewRemote(filepath.Join(dir, "w.sock"))))
	for _, rc := range []struct{ method, path string }{
		{http.MethodGet, base}, {http.MethodPost, base + "/opencode/key"}, {http.MethodPost, base + "/opencode/check"}, {http.MethodDelete, base + "/opencode"},
	} {
		rec := owner.do(rc.method, rc.path, map[string]string{"key": keyGood})
		expect(t, rec, http.StatusServiceUnavailable)
		if owner.codeOf(rec) != apierr.CodeCLIWorkerNotReady {
			t.Errorf("%s %s: %s", rc.method, rc.path, rec.Body.String())
		}
	}
	if fx.calls() != 0 {
		t.Fatal("the CLI ran")
	}
}

func TestOpenCodeImportFinishesWhenTheClientGoesAway(t *testing.T) {
	e, fx := newOpenCodeEnv(t)
	owner, _ := e.setup()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, base+"/opencode/key", strings.NewReader(`{"key":"`+keyHold+`"}`)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(owner.cookie)
	done := make(chan struct{})
	go func() {
		e.h.ServeHTTP(httptest.NewRecorder(), req)
		close(done)
	}()
	eventually(t, "the import never started", fx.held)
	cancel()
	fx.release()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the request never ended")
	}
	if a := owner.accountByID("opencode"); a.State != Connected {
		t.Fatalf("an import whose client left left %+v", a)
	}
	if !exists(e.credential(owner.id, "")) || e.auditCount(audit.CLIAccountConnected) != 1 {
		t.Fatal("the credential and the row disagree")
	}
}

func TestOpenCodeCheckOfAMissingCredentialAsksForANewImport(t *testing.T) {
	e, _ := newOpenCodeEnv(t)
	owner, _ := e.setup()
	expect(t, owner.importKey("opencode", keyGood), http.StatusOK)
	if err := os.Remove(e.credential(owner.id, "")); err != nil {
		t.Fatal(err)
	}
	connected := e.auditCount(audit.CLIAccountConnected)
	rec := owner.do(http.MethodPost, base+"/opencode/check", nil)
	expect(t, rec, http.StatusOK)
	if got := decode[Account](t, rec); got.State != Reconnect {
		t.Fatalf("checked = %+v", got)
	}
	if e.auditCount(audit.CLIAccountConnected) != connected {
		t.Fatal("a failed check was audited as a connection")
	}
	expect(t, owner.importKey("opencode", keyGood), http.StatusOK)
	if owner.accountByID("opencode").State != Connected {
		t.Fatal("a new import did not reconnect the account")
	}
}

type busyOpenCode struct {
	Worker
	OpenCodeWorker
}

func (busyOpenCode) RemoveOpenCodeSlot(context.Context, cliowner.Account, cliworker.Slot) (bool, error) {
	return false, cliworker.ErrBusy
}

func TestOpenCodeDisconnectThatCannotFinishRemovesAndRecordsNothing(t *testing.T) {
	e, _ := newOpenCodeEnv(t)
	owner, _ := e.setup()
	expect(t, owner.importKey("opencode", keyGood), http.StatusOK)
	local := LocalWorker(e.worker)
	e.swappable().use(busyOpenCode{local, local.(OpenCodeWorker)})
	rec := owner.do(http.MethodDelete, base+"/opencode", nil)
	expect(t, rec, http.StatusConflict)
	if owner.codeOf(rec) != apierr.CodeCLIAccountBusy {
		t.Fatalf("%s", rec.Body.String())
	}
	if !exists(e.credential(owner.id, "")) || owner.accountByID("opencode").State != Connected || e.auditCount(audit.CLIAccountDisconnected) != 0 {
		t.Fatal("a disconnect that failed changed something")
	}
}

func TestAnUnconfirmedImportIntoAnotherSlotStaysListedToBeCheckedOrDisconnected(t *testing.T) {
	e, fx := newOpenCodeEnv(t)
	owner, _ := e.setup()
	expect(t, owner.importKey("opencode", keyGood), http.StatusOK)
	expect(t, owner.importKey("opencode-2", keyLost), http.StatusBadGateway)
	if a := owner.accountByID("opencode-2"); a.State != Disconnected || !a.Available {
		t.Fatalf("the unconfirmed slot is not listed: %+v", a)
	}
	rec := owner.do(http.MethodPost, base+"/opencode-2/check", nil)
	expect(t, rec, http.StatusOK)
	if got := decode[Account](t, rec); got.State != Connected {
		t.Fatalf("checked = %+v", got)
	}
	expect(t, owner.importKey("opencode-3", keyReject), http.StatusBadGateway)
	expect(t, owner.do(http.MethodDelete, base+"/opencode-3", nil), http.StatusNoContent)
	for _, a := range owner.list().Accounts {
		if a.ID == "opencode-3" {
			t.Fatalf("a disconnected slot is still listed: %+v", a)
		}
	}
	other := e.invite(owner, 1, "other@example.com")
	for _, a := range other.list().Accounts {
		if a.ID == "opencode-2" || a.ID == "opencode-3" {
			t.Fatalf("another user sees the owner's pending slot: %+v", a)
		}
	}
	if fx.calls() != 3 {
		t.Fatalf("calls = %d", fx.calls())
	}
}

type goneAfterStatus struct {
	Worker
	OpenCodeWorker
	seen atomic.Bool
}

func (g *goneAfterStatus) OpenCodeStatus(ctx context.Context, a cliowner.Account, slot cliworker.Slot) (cliworker.AuthStatus, error) {
	st, err := g.OpenCodeWorker.OpenCodeStatus(ctx, a, slot)
	g.seen.Store(true)
	return st, err
}

func (g *goneAfterStatus) OpenCodeInstalled() (bool, error) {
	if g.seen.Load() {
		return false, cliworker.ErrUnreachable
	}
	return g.OpenCodeWorker.OpenCodeInstalled()
}

func (e *env) goneAfterStatus() {
	e.t.Helper()
	local := LocalWorker(e.worker)
	e.swappable().use(&goneAfterStatus{Worker: local, OpenCodeWorker: local.(OpenCodeWorker)})
}

func TestOpenCodeImportThatCommittedAnswersOkWhenTheWorkerGoesAwayAfterwards(t *testing.T) {
	e, _ := newOpenCodeEnv(t)
	owner, _ := e.setup()
	e.goneAfterStatus()
	rec := owner.importKey("opencode", keyGood)
	expect(t, rec, http.StatusOK)
	if got := decode[Account](t, rec); got.State != Connected {
		t.Fatalf("answered %+v", got)
	}
	if e.auditCount(audit.CLIAccountConnected) != 1 {
		t.Fatal("the connection was not recorded once")
	}
}

func TestOpenCodeCheckThatRecoveredAnAccountAnswersOkWhenTheWorkerGoesAwayAfterwards(t *testing.T) {
	e, _ := newOpenCodeEnv(t)
	owner, _ := e.setup()
	expect(t, owner.importKey("opencode", keyLost), http.StatusBadGateway)
	e.goneAfterStatus()
	rec := owner.do(http.MethodPost, base+"/opencode/check", nil)
	expect(t, rec, http.StatusOK)
	if got := decode[Account](t, rec); got.State != Connected {
		t.Fatalf("answered %+v", got)
	}
	if e.auditCount(audit.CLIAccountConnected) != 1 {
		t.Fatal("the recovery was not recorded once")
	}
}

func TestOpenCodeDisconnectRecordsOnlyWhatItRemoved(t *testing.T) {
	e, _ := newOpenCodeEnv(t)
	owner, _ := e.setup()
	expect(t, owner.do(http.MethodDelete, base+"/opencode-4", nil), http.StatusNoContent)
	expect(t, owner.do(http.MethodDelete, base+"/opencode-4", nil), http.StatusNoContent)
	if n := e.auditCount(audit.CLIAccountDisconnected); n != 0 {
		t.Fatalf("a slot that held nothing was recorded %d times", n)
	}

	expect(t, owner.importKey("opencode-2", keyLost), http.StatusBadGateway)
	credential := e.credential(owner.id, "2")
	if !exists(credential) || owner.accountByID("opencode-2").State != Disconnected {
		t.Fatal("the fixture should leave a credential and no row")
	}
	expect(t, owner.do(http.MethodDelete, base+"/opencode-2", nil), http.StatusNoContent)
	if exists(credential) {
		t.Fatal("the credential of an unconfirmed import survived")
	}
	expect(t, owner.do(http.MethodDelete, base+"/opencode-2", nil), http.StatusNoContent)
	if n := e.auditCount(audit.CLIAccountDisconnected); n != 1 {
		t.Fatalf("erasing a credential with no row was recorded %d times", n)
	}
}

func (e *env) failAudit() {
	e.t.Helper()
	if _, err := e.db.Exec(`CREATE TRIGGER fail_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'audit refused'); END`); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) allowAudit() {
	e.t.Helper()
	if _, err := e.db.Exec(`DROP TRIGGER fail_audit`); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) opencodeRows() int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM cli_accounts WHERE cli = 'opencode'`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestOpenCodeRowAndAuditEventAreOneTransaction(t *testing.T) {
	e, _ := newOpenCodeEnv(t)
	owner, _ := e.setup()

	e.failAudit()
	if rec := owner.importKey("opencode", keyGood); rec.Code < 500 {
		t.Fatalf("an import whose audit failed answered %d", rec.Code)
	}
	if e.opencodeRows() != 0 {
		t.Fatal("a connection was committed without its audit event")
	}
	e.allowAudit()

	expect(t, owner.importKey("opencode", keyGood), http.StatusOK)
	e.failAudit()
	if rec := owner.do(http.MethodDelete, base+"/opencode", nil); rec.Code < 500 {
		t.Fatalf("a disconnect whose audit failed answered %d", rec.Code)
	}
	if e.opencodeRows() != 1 {
		t.Fatal("a row was deleted without its audit event")
	}
	e.allowAudit()
	expect(t, owner.do(http.MethodDelete, base+"/opencode", nil), http.StatusNoContent)
	if e.opencodeRows() != 0 || e.auditCount(audit.CLIAccountDisconnected) != 1 {
		t.Fatal("the second disconnect did not finish the job")
	}
}

func TestOpenCodeCheckWaitsForAnImportThatIsRunning(t *testing.T) {
	e, fx := newOpenCodeEnv(t)
	owner, _ := e.setup()
	imported := make(chan *httptest.ResponseRecorder, 1)
	go func() { imported <- owner.importKey("opencode", keyHold) }()
	eventually(t, "the import never started", fx.held)
	checked := make(chan *httptest.ResponseRecorder, 1)
	go func() { checked <- owner.do(http.MethodPost, base+"/opencode/check", nil) }()
	select {
	case rec := <-checked:
		t.Fatalf("the check did not wait for the import: %d", rec.Code)
	case <-time.After(400 * time.Millisecond):
	}
	fx.release()
	expect(t, <-imported, http.StatusOK)
	rec := <-checked
	expect(t, rec, http.StatusOK)
	if got := decode[Account](t, rec); got.State != Connected || e.auditCount(audit.CLIAccountConnected) != 1 {
		t.Fatalf("checked = %+v", got)
	}
}

func TestOpenCodeDisconnectWhoseClientLeftWhileWaitingRemovesNothing(t *testing.T) {
	e, fx := newOpenCodeEnv(t)
	owner, _ := e.setup()
	expect(t, owner.importKey("opencode", keyGood), http.StatusOK)

	imported := make(chan *httptest.ResponseRecorder, 1)
	go func() { imported <- owner.importKey("opencode", keyHold) }()
	eventually(t, "the import never started", fx.held)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodDelete, base+"/opencode", nil).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(owner.cookie)
	done := make(chan struct{})
	go func() {
		e.h.ServeHTTP(httptest.NewRecorder(), req)
		close(done)
	}()
	time.Sleep(300 * time.Millisecond)
	cancel()
	fx.release()
	expect(t, <-imported, http.StatusOK)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the request never ended")
	}
	if !exists(e.credential(owner.id, "")) || owner.accountByID("opencode").State != Connected || e.auditCount(audit.CLIAccountDisconnected) != 0 {
		t.Fatal("a disconnect whose client left before it ran still removed the slot")
	}
}

func (e *env) codexDir(user int64) string {
	e.t.Helper()
	return e.dirsSlot(user, cliworker.OpenCode, "").Config(cliworker.Codex)
}

func TestOpenCodeDisconnectNeedsNothingOfAnotherCLIsDirectories(t *testing.T) {
	e, _ := newOpenCodeEnv(t)
	owner, _ := e.setup()
	expect(t, owner.importKey("opencode-2", keyGood), http.StatusOK)

	codex, credential := e.codexDir(owner.id), e.credential(owner.id, "2")
	if err := os.RemoveAll(codex); err != nil {
		t.Fatal(err)
	}
	expect(t, owner.do(http.MethodDelete, base+"/opencode-2", nil), http.StatusNoContent)
	if exists(codex) {
		t.Fatal("a disconnect recreated another CLI's directory")
	}
	if exists(credential) || e.auditCount(audit.CLIAccountDisconnected) != 1 {
		t.Fatal("the disconnect did not finish")
	}

	if err := os.WriteFile(codex, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		expect(t, owner.do(http.MethodDelete, base+"/opencode-4", nil), http.StatusNoContent)
	}
	if n := e.auditCount(audit.CLIAccountDisconnected); n != 1 {
		t.Fatalf("an empty slot beside a broken directory recorded %d events", n-1)
	}
}

func TestOpenCodeDisconnectOfAKeyWithNoRowIsRecordedOnceEvenWhenTheAuditFailsFirst(t *testing.T) {
	e, _ := newOpenCodeEnv(t)
	owner, _ := e.setup()
	expect(t, owner.importKey("opencode-2", keyLost), http.StatusBadGateway)
	if !exists(e.credential(owner.id, "2")) || e.opencodeRows() != 0 {
		t.Fatal("the fixture should leave a credential and no row")
	}
	e.failAudit()
	if rec := owner.do(http.MethodDelete, base+"/opencode-2", nil); rec.Code < 500 {
		t.Fatalf("a disconnect whose audit failed answered %d", rec.Code)
	}
	e.allowAudit()
	expect(t, owner.do(http.MethodDelete, base+"/opencode-2", nil), http.StatusNoContent)
	if n := e.auditCount(audit.CLIAccountDisconnected); n != 1 {
		t.Fatalf("the removal was recorded %d times", n)
	}
	expect(t, owner.do(http.MethodDelete, base+"/opencode-2", nil), http.StatusNoContent)
	if n := e.auditCount(audit.CLIAccountDisconnected); n != 1 {
		t.Fatalf("a repeat was recorded: %d", n)
	}
}

func TestOpenCodeRemoteDisconnectOfAKeyWithNoRowIsRecorded(t *testing.T) {
	e, _ := newOpenCodeEnv(t)
	owner, _ := e.setup()
	e.swappable().use(RemoteWorker(e.serveRemote()))
	expect(t, owner.importKey("opencode-2", keyLost), http.StatusBadGateway)
	if !exists(e.credential(owner.id, "2")) || e.opencodeRows() != 0 {
		t.Fatal("the fixture should leave a credential and no row")
	}
	expect(t, owner.do(http.MethodDelete, base+"/opencode-2", nil), http.StatusNoContent)
	if exists(e.credential(owner.id, "2")) {
		t.Fatal("the remote disconnect left the credential")
	}
	if n := e.auditCount(audit.CLIAccountDisconnected); n != 1 {
		t.Fatalf("a remote removal of a key with no row was recorded %d times", n)
	}
}

func TestOpenCodeDisconnectOfARowWhoseSlotIsAlreadyGoneIsRecorded(t *testing.T) {
	e, _ := newOpenCodeEnv(t)
	owner, _ := e.setup()
	expect(t, owner.importKey("opencode-2", keyGood), http.StatusOK)
	slot := e.dirsSlot(owner.id, cliworker.OpenCode, "2").ConfigOf(cliworker.OpenCode, "2")
	if err := os.RemoveAll(slot); err != nil {
		t.Fatal(err)
	}
	expect(t, owner.do(http.MethodDelete, base+"/opencode-2", nil), http.StatusNoContent)
	if e.opencodeRows() != 0 {
		t.Fatal("the row survived the disconnect")
	}
	if n := e.auditCount(audit.CLIAccountDisconnected); n != 1 {
		t.Fatalf("the deleted row was recorded %d times", n)
	}
}
