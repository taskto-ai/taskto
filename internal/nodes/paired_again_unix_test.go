//go:build unix

package nodes

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

type pairedComputer struct {
	t      *testing.T
	config NodeCLIConfig
}

func newPairedComputer(t *testing.T) *pairedComputer {
	t.Helper()
	bins := clitest.Install(t, t.TempDir())
	replaceLinksWithPrograms(t, bins)
	return &pairedComputer{t: t, config: NodeCLIConfig{State: t.TempDir(), WorkDir: filepath.Join(t.TempDir(), "work"), Dirs: []string{filepath.Dir(bins[string(cliworker.Claude)])}}}
}

func (c *pairedComputer) with(a cliowner.Account, use func(NodeCLIWorker)) {
	c.t.Helper()
	built, err := NewNodeCLIFactory(c.config)(a)
	if err != nil {
		c.t.Fatal(err)
	}
	defer built.Close()
	use(built)
}

func (c *pairedComputer) runsATurn(built NodeCLIWorker, a cliowner.Account, id string) {
	c.t.Helper()
	d, err := built.worker.AccountDirs(a, cliworker.Claude, "")
	if err != nil {
		c.t.Fatal(err)
	}
	clitest.SignIn(c.t, "claude", d.Config(cliworker.Claude))
	clitest.WriteScenario(c.t, d.Config(cliworker.Claude), clitest.Scenario{})
	started, err := built.worker.StartNodeContext(c.t.Context(), cliworker.NodeTurnSpec{ID: id, User: a.User, Identity: a.Identity, CLI: cliworker.Claude, Conversation: 7, Session: "00000000-0000-4000-8000-000000000001", Prompt: "hello", TTLMillis: 60000})
	if err != nil {
		c.t.Fatalf("a turn of account %d: %t %v", a.User, started, err)
	}
	eventually(c.t, "the turn to end", func() bool {
		rec := c.asks(built, a, http.MethodGet, fmt.Sprintf("/turns/%s?user=%d", id, a.User), "")
		return strings.Contains(rec.Body.String(), `"over":true`)
	})
}

func (c *pairedComputer) asks(built NodeCLIWorker, a cliowner.Account, method, path, body string) *httptest.ResponseRecorder {
	c.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-Taskto-Identity", a.Identity)
	rec := httptest.NewRecorder()
	built.Handler.ServeHTTP(rec, r)
	return rec
}

func (c *pairedComputer) signedIn(built NodeCLIWorker, a cliowner.Account) string {
	c.t.Helper()
	rec := c.asks(built, a, http.MethodGet, fmt.Sprintf("/status/%d/claude", a.User), "")
	if rec.Code != http.StatusOK {
		c.t.Fatalf("the status of account %d: %d %s", a.User, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func (c *pairedComputer) folders() []string {
	c.t.Helper()
	found, err := filepath.Glob(filepath.Join(c.config.WorkDir, "*", "c7"))
	if err != nil {
		c.t.Fatal(err)
	}
	return found
}

func TestAComputerPairedWithAnotherAccountAfterATurnTakesItsSignIn(t *testing.T) {
	c := newPairedComputer(t)
	first := testAccount
	second := cliowner.Account{User: first.User, Identity: strings.Repeat("b", 32)}
	c.with(first, func(built NodeCLIWorker) { c.runsATurn(built, first, "c7-a") })
	c.with(second, func(built NodeCLIWorker) {
		rec := c.asks(built, second, http.MethodPost, "/logins", fmt.Sprintf(`{"user":%d,"cli":"claude","slot":""}`, second.User))
		if rec.Code != http.StatusOK {
			t.Fatalf("a sign-in of the account the computer is paired with now: %d %s", rec.Code, rec.Body)
		}
	})
}

func TestAccountsPairedInTurnShareNoLoginAndNoWorkingFolder(t *testing.T) {
	c := newPairedComputer(t)
	first := testAccount
	second := cliowner.Account{User: first.User, Identity: strings.Repeat("b", 32)}
	c.with(first, func(built NodeCLIWorker) { c.runsATurn(built, first, "c7-a") })
	before := c.folders()
	if len(before) != 1 {
		t.Fatalf("folders of conversation 7: %v", before)
	}
	kept := filepath.Join(before[0], "kept.txt")
	if err := os.WriteFile(kept, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.with(second, func(built NodeCLIWorker) {
		if got := c.signedIn(built, second); strings.Contains(got, `"logged_in":true`) {
			t.Fatalf("the second account has the first one's login: %s", got)
		}
		if rec := c.asks(built, first, http.MethodGet, fmt.Sprintf("/status/%d/claude", first.User), ""); !strings.Contains(rec.Body.String(), "unknown_account") {
			t.Fatalf("the first account is still served: %d %s", rec.Code, rec.Body)
		}
		c.runsATurn(built, second, "c7-a")
	})
	if got := c.folders(); len(got) != 2 {
		t.Fatalf("the second account's conversation 7 has no folder of its own: %v", got)
	}
	c.with(first, func(built NodeCLIWorker) {
		if got := c.signedIn(built, first); !strings.Contains(got, `"logged_in":true`) {
			t.Fatalf("the first account lost its login: %s", got)
		}
		c.runsATurn(built, first, "c7-b")
	})
	if got := c.folders(); len(got) != 2 {
		t.Fatalf("the first account's folder was not used again: %v", got)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatal(err)
	}
}

func TestTheSignInOnTheComputerIsTheOneOfTheAccountPairedNow(t *testing.T) {
	c := newPairedComputer(t)
	first := testAccount
	second := cliowner.Account{User: first.User, Identity: strings.Repeat("b", 32)}
	for _, a := range []cliowner.Account{first, second} {
		c.with(a, func(built NodeCLIWorker) {
			if _, err := built.worker.AccountDirs(a, cliworker.Claude, ""); err != nil {
				t.Fatal(err)
			}
		})
	}
	signIn := cliworker.NodeSignIn{State: c.config.State, Path: "/usr/bin:/bin", Bin: filepath.Join(c.config.Dirs[0], "claude"), CLI: cliworker.Claude, Number: 1}
	if in, err := signIn.SignedIn(t.Context()); err != nil || in {
		t.Fatalf("the sign-in on a computer paired with a second account: %t %v", in, err)
	}
}
