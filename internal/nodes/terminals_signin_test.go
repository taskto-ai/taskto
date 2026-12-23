package nodes

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/db/dbtest"
)

type fakeSignIns struct {
	mu     sync.Mutex
	refuse error
	asked  []string
	checks []string
	during func()
}

func (f *fakeSignIns) SignInOn(_ context.Context, user, node int64, account string) (cliworker.CLI, int, func(context.Context) error, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, fmt.Sprint(user, node, account))
	return cliworker.Codex, 3, func(context.Context) error { return f.check(user, node, account) }, f.refuse
}

func (f *fakeSignIns) check(user, node int64, account string) error {
	f.mu.Lock()
	during := f.during
	f.mu.Unlock()
	if during != nil {
		during()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checks = append(f.checks, fmt.Sprint(user, node, account))
	return nil
}

func (f *fakeSignIns) checked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.checks)
}

func signInBody(password string) string {
	return fmt.Sprintf(`{"kind":"sign_in","account":"codex-3","cols":80,"rows":24,"password":%q}`, password)
}

func newSignInRig(t *testing.T) (*terminalRig, *fakeSignIns) {
	r, accounts := newTerminalRig(t), &fakeSignIns{}
	r.s.SetSignIns(accounts)
	return r, accounts
}

func (r *terminalRig) openSignIn(password string) string {
	r.t.Helper()
	w := r.as(laptopLogin, "POST", r.path(""), signInBody(password))
	if w.Code != 201 {
		r.t.Fatalf("open: %d %s", w.Code, w.Body)
	}
	return r.listed(laptopLogin).Terminals[0].ID
}

func TestASignInIsSentAsItsAgentAndNumberAndNothingElse(t *testing.T) {
	r, accounts := newSignInRig(t)
	r.turn(true)
	for _, bad := range []string{
		`{"kind":"sign_in","cols":80,"rows":24}`, `{"kind":"sign_in","account":"codex-3","folder":"home","cols":80,"rows":24}`,
		`{"kind":"shell","folder":"home","account":"codex-3","cols":80,"rows":24}`, `{"kind":"sign_in","account":"codex-3","cols":0,"rows":24}`,
		`{"kind":"sign_in","account":"codex-3","cols":80,"rows":24,"command":"sh"}`, `{"kind":"login","account":"codex-3","cols":80,"rows":24}`,
	} {
		if w := r.as(laptopLogin, "POST", r.path(""), bad); w.Code != 400 {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	if len(accounts.asked) != 0 || r.computer.asked("") != 0 {
		t.Fatal("a bad request went further")
	}
	r.openSignIn(testPassword)
	if want := []string{`{"cli":"codex","cols":80,"folder":"home","kind":"sign_in","rows":24,"slot":3,"user":1}`}; !slices.Equal(r.computer.opens, want) {
		t.Fatal(r.computer.opens)
	}
	if want := []string{fmt.Sprint(int64(1), r.node, "codex-3")}; !slices.Equal(accounts.asked, want) {
		t.Fatal(accounts.asked)
	}
	if e := r.events("node_terminal_opened"); !slices.Equal(e, []string{`{"cli":"codex","kind":"sign_in"}`}) {
		t.Fatal(e)
	}
	if l := r.listed(laptopLogin).Terminals; len(l) != 1 || l[0].Kind != "sign_in" || l[0].Account != "codex-3" || l[0].Folder != "" {
		t.Fatalf("%+v", l)
	}
}

func TestASignInNeedsEverySwitchAndThePasswordOfAShell(t *testing.T) {
	r, accounts := newSignInRig(t)
	refused := func(password string, status int, code string) {
		t.Helper()
		if w := r.as(laptopLogin, "POST", r.path(""), signInBody(password)); w.Code != status || !strings.Contains(w.Body.String(), `"`+code+`"`) {
			t.Fatalf("%d %s, want %d %s", w.Code, w.Body, status, code)
		}
	}
	refused(testPassword, 409, "node_terminal_off")
	r.turn(true)
	r.computer.set(func() { r.computer.on = false })
	refused(testPassword, 409, "node_terminal_computer_off")
	r.computer.set(func() { r.computer.on = true })
	if w := r.as(laptopLogin, "POST", r.path(""), signInBody("wrong")); w.Code == 201 {
		t.Fatal("opened with a wrong password")
	}
	if w := r.as(strangers, "POST", r.path(""), signInBody(testPassword)); w.Code != 404 {
		t.Fatalf("another person: %d", w.Code)
	}
	accounts.refuse = apierr.New(http.StatusConflict, apierr.CodeCLIAccountElsewhere, "elsewhere")
	refused(testPassword, 409, "cli_account_elsewhere")
	accounts.refuse = nil
	r.s.SetSignIns(nil)
	refused(testPassword, 409, "cli_workers_off")
	r.s.SetSignIns(accounts)
	desk := r.s.desk
	r.s.desk = nil
	refused(testPassword, 403, "node_terminal_server_off")
	r.s.desk = desk
	if len(r.computer.opens) != 0 || len(r.events("node_terminal_opened")) != 0 || len(accounts.checked()) != 0 {
		t.Fatal("a refused sign-in reached the computer, the log or the account")
	}
}

func TestTheAccountIsCheckedOnceWhenItsSignInTerminalEndsHoweverItEnds(t *testing.T) {
	for name, end := range map[string]func(r *terminalRig, id string){
		"exited": func(r *terminalRig, id string) { r.computer.end(id, "exited") },
		"idle":   func(r *terminalRig, id string) { r.computer.end(id, "idle") },
		"closed": func(r *terminalRig, id string) { r.as(laptopLogin, "DELETE", r.path("/"+id), "") },
	} {
		t.Run(name, func(t *testing.T) {
			r, accounts := newSignInRig(t)
			r.turn(true)
			id := r.openSignIn(testPassword)
			var closed string
			var recorded int
			accounts.mu.Lock()
			accounts.during = func() {
				closed = r.computer.ended(id)
				dbtest.Apart(func() { recorded = len(r.events("node_terminal_ended")) })
			}
			accounts.mu.Unlock()
			if len(accounts.checked()) != 0 {
				t.Fatal("checked while it runs")
			}
			end(r, id)
			soon(t, "the account is checked", func() bool { return len(accounts.checked()) > 0 })
			if want := []string{fmt.Sprint(int64(1), r.node, "codex-3")}; !slices.Equal(accounts.checked(), want) {
				t.Fatal(accounts.checked())
			}
			if closed != name || recorded != 1 {
				t.Fatalf("checked with the terminal %q and %d endings recorded", closed, recorded)
			}
		})
	}
}

func TestAShellOrASignInThatNeverRanChecksNoAccount(t *testing.T) {
	r, accounts := newSignInRig(t)
	r.turn(true)
	r.computer.end(r.open(laptopLogin, testPassword), "exited")
	r.endedAs("exited")
	r.computer.set(func() {
		r.computer.before = func(q *http.Request) (int, string) {
			if q.Method == "POST" && q.URL.Path == "/terminals" {
				return 409, `{"error":"x","code":"limit"}`
			}
			return 0, ""
		}
	})
	if w := r.as(laptopLogin, "POST", r.path(""), signInBody("")); w.Code != 409 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r.endedAs("not_started")
	r.computer.set(func() {
		r.computer.before = func(q *http.Request) (int, string) {
			if q.Method == "POST" && q.URL.Path == "/terminals" {
				return 200, `{}`
			}
			return 0, ""
		}
	})
	if w := r.as(laptopLogin, "POST", r.path(""), signInBody("")); w.Code < 400 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r.endedAs("unconfirmed")
	if err := r.s.Close(); err != nil {
		t.Fatal(err)
	}
	if len(accounts.checked()) != 0 {
		t.Fatal(accounts.checked())
	}
}
