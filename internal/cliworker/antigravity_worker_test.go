//go:build unix

package cliworker_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

const agyTestModel = "gemini-4-hydrogen-medium"

func agyHarness(t *testing.T) *harness {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return newHarness(t, func(c *cliworker.Config) { c.Layout = cliworker.Layout{Root: filepath.Join(root, "cli")} })
}

func agyUsage(fraction string) string {
	reset := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	return fmt.Sprintf(`{"gemini-weekly":{"remaining_fraction":%s,"reset_time":%q,"reset_in_seconds":%d}}`,
		fraction, reset.Format(time.RFC3339), int(time.Until(reset).Seconds()))
}

func agySpec(id string, model string, permissions cliworker.Permissions) cliworker.TurnSpec {
	s := spec(id, 1, cliworker.Antigravity, "hello there")
	s.Session, s.Model, s.Permissions = "", model, permissions
	return s
}

func agyDirs(t *testing.T, h *harness, s clitest.Scenario) cliworker.Dirs {
	t.Helper()
	dirs, err := h.layout.EnsureSlot(h.w.HomeForTest(acct(1)), cliworker.Antigravity, "")
	if err != nil {
		t.Fatal(err)
	}
	clitest.SignIn(t, "antigravity", dirs.Config(cliworker.Antigravity))
	clitest.WriteScenario(t, dirs.Config(cliworker.Antigravity), s)
	return dirs
}

func TestAntigravityTurnRunsInTheSlotsOwnHome(t *testing.T) {
	t.Setenv("TASKTO_CANARY_SECRET", "must-not-reach-the-cli")
	h := agyHarness(t)
	dirs := agyDirs(t, h, clitest.Scenario{Usage: agyUsage("0.5")})
	events := run(t, h.w, agySpec("agy-turn", agyTestModel, cliworker.AllowAll))
	done := last(events)
	if done.Status != cliworker.StatusOK || done.Text != "echo: hello there" {
		t.Fatalf("done = %+v; events %+v", done, events)
	}
	if s, ok := find(events, cliworker.EventSession); !ok || s.Session == "" {
		t.Fatalf("no session: %+v", events)
	}
	calls := clitest.Calls(t, dirs.Config(cliworker.Antigravity))
	if len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	joined := strings.Join(calls[0].Args, " ")
	for _, want := range []string{"--model " + agyTestModel, `"toolPermission":"request-review"`, "--input-format stream-json"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args %q lack %q", joined, want)
		}
	}
	for _, bad := range []string{"hello there", "dangerously", "--continue", "--conversation"} {
		if strings.Contains(joined, bad) {
			t.Errorf("args %q have %q", joined, bad)
		}
	}
	env := map[string]string{}
	for _, kv := range calls[0].Env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	if env["HOME"] != dirs.Config(cliworker.Antigravity) || env["TASKTO_CANARY_SECRET"] != "" || env["TASKTO_TOOLS_TOKEN"] != "" {
		t.Errorf("env = %q", calls[0].Env)
	}
}

func TestAntigravityAsksNoQuestionsItCannotAnswer(t *testing.T) {
	h := agyHarness(t)
	dirs := agyDirs(t, h, clitest.Scenario{Usage: agyUsage("0.5")})
	done := last(run(t, h.w, agySpec("agy-ask", agyTestModel, cliworker.Ask)))
	if done.Status != cliworker.StatusFailed || !strings.Contains(done.Text, "allow everything") {
		t.Fatalf("done = %+v", done)
	}
	if calls := clitest.Calls(t, dirs.Config(cliworker.Antigravity)); len(calls) != 0 {
		t.Fatalf("a turn without consent ran the CLI: %+v", calls)
	}
}

func TestAntigravityLimitIsKnownOnlyWhenReadable(t *testing.T) {
	zeroWithoutReset := `{"gemini-weekly":{"remaining_amount":0}}`
	for name, tc := range map[string]struct {
		usage   string
		limited bool
		cleared bool
	}{
		"exhausted":          {agyUsage("0"), true, false},
		"available":          {agyUsage("0.9"), false, false},
		"zero with no reset": {zeroWithoutReset, false, true},
		"unreadable":         {"quota: 12%", false, true},
		"empty":              {"", false, true},
		"unknown bucket":     {`{"claude-weekly":{"remaining_fraction":0,"reset_time":"2999-01-01T00:00:00Z"}}`, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			h := agyHarness(t)
			dirs := agyDirs(t, h, clitest.Scenario{Usage: tc.usage})
			events := run(t, h.w, agySpec("agy-limit", agyTestModel, cliworker.AllowAll))
			done := last(events)
			calls := clitest.Calls(t, dirs.Config(cliworker.Antigravity))
			switch {
			case tc.limited && (!done.Limited || done.Status != cliworker.StatusFailed || len(calls) != 0):
				t.Fatalf("an exhausted window still ran: %+v, calls %d", done, len(calls))
			case !tc.limited && (done.Limited || done.Status != cliworker.StatusOK || len(calls) != 1):
				t.Fatalf("an unknown or open window blocked the turn: %+v, calls %d", done, len(calls))
			}
			if strings.Contains(fmt.Sprint(events), "quota: 12%") {
				t.Errorf("raw usage text reached the events: %+v", events)
			}
			if got := clearedWindows(events); got != tc.cleared {
				t.Errorf("an unreadable reading must clear the stored window to unknown, and a readable one must not: cleared %v, want %v: %+v", got, tc.cleared, events)
			}
		})
	}
}

func clearedWindows(events []cliworker.Event) bool {
	for _, e := range events {
		for _, l := range e.Limits {
			if l.Window == "gemini-weekly" && l.UsedPercent == nil && l.ResetsAt == nil && l.Status == "" {
				return true
			}
		}
	}
	return false
}

func TestAStoppedUsageProbeLeavesTheStoredLimitAlone(t *testing.T) {
	h := agyHarness(t)
	agyDirs(t, h, clitest.Scenario{Usage: "quota: 12%", UsageSleepMS: 20000})
	turn, _, err := h.w.Start(agySpec("agy-stop", agyTestModel, cliworker.AllowAll))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	h.w.Stop("agy-stop")
	events := waitDone(t, turn, 20*time.Second)
	if clearedWindows(events) {
		t.Fatalf("a probe that never finished cleared the stored window: %+v", events)
	}
	if done := last(events); done.Status != cliworker.StatusStopped {
		t.Fatalf("done = %+v", done)
	}
}

func TestAnEmptyModelRunsOnTheFirstModelTheAccountsCatalogOffers(t *testing.T) {
	catalog := "gemini-pro-orchestrator  Orchestrator\ngemini-4-neon-high  Neon\ngemini-4-hydrogen-medium  Hydrogen\n"
	for name, usage := range map[string]string{"readable": agyUsage("0.5"), "unreadable": "quota: 12%"} {
		t.Run(name, func(t *testing.T) {
			h := agyHarness(t)
			dirs := agyDirs(t, h, clitest.Scenario{Usage: usage, Models: catalog})
			done := last(run(t, h.w, agySpec("agy-default", "", cliworker.AllowAll)))
			calls := clitest.Calls(t, dirs.Config(cliworker.Antigravity))
			if done.Status != cliworker.StatusOK || len(calls) != 1 || !slices.Contains(calls[0].Args, "gemini-4-neon-high") {
				t.Fatalf("done = %+v, calls %+v", done, calls)
			}
		})
	}
}

func TestAntigravityTurnRefusesAModelTheAccountDoesNotOffer(t *testing.T) {
	h := agyHarness(t)
	dirs := agyDirs(t, h, clitest.Scenario{Usage: agyUsage("0.5"), Models: "gemini-4-neon-high  Gemini 4 Neon (High)\n"})
	done := last(run(t, h.w, agySpec("agy-model", agyTestModel, cliworker.AllowAll)))
	if done.Status != cliworker.StatusFailed {
		t.Fatalf("done = %+v", done)
	}
	if calls := clitest.Calls(t, dirs.Config(cliworker.Antigravity)); len(calls) != 0 {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestAntigravitySignedOutNeedsTheLoginAgain(t *testing.T) {
	h := agyHarness(t)
	dirs := agyDirs(t, h, clitest.Scenario{Usage: agyUsage("0.5"), Expired: true})
	done := last(run(t, h.w, agySpec("agy-out", agyTestModel, cliworker.AllowAll)))
	if done.Status != cliworker.StatusLoginRequired {
		t.Fatalf("done = %+v", done)
	}
	if calls := clitest.Calls(t, dirs.Config(cliworker.Antigravity)); len(calls) != 0 {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestAntigravityResumesItsOwnSession(t *testing.T) {
	h := agyHarness(t)
	dirs := agyDirs(t, h, clitest.Scenario{Usage: agyUsage("0.5")})
	first := run(t, h.w, agySpec("agy-first", agyTestModel, cliworker.AllowAll))
	session, ok := find(first, cliworker.EventSession)
	if !ok {
		t.Fatalf("no session: %+v", first)
	}
	next := agySpec("agy-next", agyTestModel, cliworker.AllowAll)
	next.Session, next.Resume = session.Session, true
	if done := last(run(t, h.w, next)); done.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", done)
	}
	calls := clitest.Calls(t, dirs.Config(cliworker.Antigravity))
	if len(calls) != 2 || !strings.Contains(strings.Join(calls[1].Args, " "), "--conversation "+session.Session) {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestAntigravityLogin(t *testing.T) {
	h := agyHarness(t)
	h.introduce(t, 1)
	l, err := h.w.StartLogin(acct(1), cliworker.Antigravity, "")
	if err != nil {
		t.Fatal(err)
	}
	info := l.Info()
	if info.State != cliworker.LoginWaiting || !info.NeedsCode || !info.URLTrusted || !strings.HasPrefix(info.URL, "https://accounts.google.com/") {
		t.Fatalf("info = %+v", info)
	}
	for _, bad := range []string{"", "two words", "has-dash", strings.Repeat("x", 513)} {
		if err := h.w.SubmitLoginCode(acct(1), cliworker.Antigravity, "", bad); !errors.Is(err, cliworker.ErrBadCode) {
			t.Errorf("code %q: %v", bad, err)
		}
	}
	if err := h.w.SubmitLoginCode(acct(1), cliworker.Antigravity, "", "4Abc9XyZ"); err != nil {
		t.Fatal(err)
	}
	if info := waitLogin(t, l); info.State != cliworker.LoginConnected {
		t.Fatalf("info = %+v", info)
	}
	if st := status(t, h.w, 1, cliworker.Antigravity); !st.LoggedIn {
		t.Errorf("status = %+v", st)
	}
	if err := h.w.Logout(t.Context(), acct(1), cliworker.Antigravity, ""); err != nil {
		t.Fatal(err)
	}
	if st := status(t, h.w, 1, cliworker.Antigravity); st.LoggedIn {
		t.Errorf("still signed in after logout: %+v", st)
	}
}

func TestAntigravityStaysOffPairedComputers(t *testing.T) {
	if cliworker.Antigravity.OnComputer() || !cliworker.Antigravity.Valid() || !cliworker.Antigravity.NeedsContainer() {
		t.Fatal("Antigravity must run in the container worker only")
	}
	for _, cli := range cliworker.CLIs {
		if cli == cliworker.Antigravity || cli.NeedsContainer() || !cli.OnComputer() {
			t.Errorf("%s", cli)
		}
	}
}
