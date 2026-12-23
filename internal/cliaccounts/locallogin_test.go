//go:build unix

package cliaccounts

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

type localLogin struct {
	*env
	owner *client
	cfg   cliworker.Config
}

func newLocalLogin(t *testing.T, mode Mode) *localLogin {
	t.Helper()
	l := &localLogin{}
	l.env = newEnv(t, mode, func(c *cliworker.Config) {
		c.LoginState = filepath.Dir(c.Layout.Root)
		l.cfg = *c
	})
	l.owner, _ = l.setup()
	clitest.WriteScenario(t, l.dirsSlot(l.owner.id, cliworker.Claude, "2").ConfigOf(cliworker.Claude, "2"), clitest.Scenario{})
	return l
}

func (l *localLogin) command(typed io.Reader) error {
	l.t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		l.t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	go func() {
		_, _ = io.Copy(w, typed)
		_ = w.Close()
	}()
	return cliworker.NodeSignIn{State: l.cfg.LoginState, Path: l.cfg.Path, Bin: l.cfg.Bins[cliworker.Claude], CLI: cliworker.Claude, Number: 2, Stdin: r}.Run()
}

func (l *localLogin) check() Account {
	l.t.Helper()
	rec := l.owner.do(http.MethodPost, base+"/claude-2/check", map[string]any{"node_id": nil})
	expect(l.t, rec, http.StatusOK)
	return decode[Account](l.t, rec)
}

func TestInLocalModeTheCheckSavesASignInFinishedFromTheCommandLine(t *testing.T) {
	l := newLocalLogin(t, Local)
	if a := l.check(); a.State != Disconnected || !a.Available || l.hasRow(l.owner.id, cliworker.Claude, 2) {
		t.Fatalf("a check before the sign-in: %+v", a)
	}
	if err := l.command(strings.NewReader("wrong\n")); !errors.Is(err, cliworker.ErrSignInUnfinished) {
		t.Fatalf("a wrong code: %v", err)
	}
	if a := l.check(); a.State != Disconnected || !a.Available || l.hasRow(l.owner.id, cliworker.Claude, 2) {
		t.Fatalf("a check after a sign-in that failed: %+v", a)
	}
	if err := l.command(strings.NewReader(clitest.GoodCode + "\n")); err != nil {
		t.Fatal(err)
	}
	if a := l.check(); a.State != Connected || a.NodeID != nil || !a.Available || !l.hasRow(l.owner.id, cliworker.Claude, 2) {
		t.Fatalf("a check after the sign-in: %+v", a)
	}
}

func TestOutsideLocalModeTheCheckSavesNoAccountOnTheServer(t *testing.T) {
	l := newLocalLogin(t, LocalUnsafe)
	if err := l.command(strings.NewReader(clitest.GoodCode + "\n")); err != nil {
		t.Fatal(err)
	}
	if a := l.check(); a.State != Disconnected || l.hasRow(l.owner.id, cliworker.Claude, 2) {
		t.Fatalf("%+v", a)
	}
}

const localLoginRoute = base + "/claude-2/login"

func TestInLocalModeTheCommandWaitsForNoSignInOfTheWebApp(t *testing.T) {
	l := newLocalLogin(t, Local)
	expect(t, l.owner.do(http.MethodPost, localLoginRoute, map[string]any{}), http.StatusOK)
	if err := l.command(strings.NewReader("")); !errors.Is(err, cliworker.ErrLoginInProgress) {
		t.Fatalf("the command beside the web app: %v", err)
	}
}

func TestInLocalModeTheWebAppIsToldOfTheCommandsSignIn(t *testing.T) {
	l := newLocalLogin(t, Local)
	keyboard, person := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- l.command(keyboard) }()
	dir := l.dirsSlot(l.owner.id, cliworker.Claude, "2").ConfigOf(cliworker.Claude, "2")
	eventually(t, "the command's sign-in runs", func() bool { return len(clitest.AuthCalls(t, dir)) == 1 })
	rec := l.owner.do(http.MethodPost, localLoginRoute, map[string]any{})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"cli_login_in_progress"`) {
		t.Errorf("the web app beside the command: %d %s", rec.Code, rec.Body)
	}
	_, _ = io.WriteString(person, clitest.GoodCode+"\n")
	_ = person.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
