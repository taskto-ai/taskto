//go:build linux || darwin

package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/deskterm"
)

const testSignInFile = "sign-in-of-the-test.json"

type testSignIn struct {
	State string
	Dirs  []string
}

func runTestSignIn(args []string) int {
	var where testSignIn
	raw, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), testSignInFile))
	number, bad := strconv.Atoi(args[2])
	if err != nil || bad != nil || args[1] != "--account" || json.Unmarshal(raw, &where) != nil {
		return 2
	}
	err = SignInOnNode(NodeCLIConfig{State: where.State, Dirs: where.Dirs}, cliworker.CLI(args[0]), number,
		SignInTerminal{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Term: os.Getenv("TERM")})
	if err != nil {
		fmt.Println("sign-in:", err)
		return 1
	}
	return 0
}

const curiousClaude = `#!/bin/sh
if [ "$2" = status ]; then
	if [ -e "$CLAUDE_CONFIG_DIR/answered" ]; then echo '{"loggedIn":true,"authMethod":"claude.ai"}'; exit 0; fi
	echo '{"loggedIn":false}'
	exit 1
fi
if [ "$2" = login ]; then
	printf 'Which theme do you want? '
	read theme
	[ "$theme" = dark ] || exit 0
	: > "$CLAUDE_CONFIG_DIR/answered"
	echo 'Done.'
fi
`

type watchedSignIns struct {
	SignIns
	checks chan error
}

func (w watchedSignIns) SignInOn(ctx context.Context, user, node int64, account string) (cliworker.CLI, int, func(context.Context) error, error) {
	cli, number, check, err := w.SignIns.SignInOn(ctx, user, node, account)
	return cli, number, func(ctx context.Context) error {
		err := check(ctx)
		w.checks <- err
		return err
	}, err
}

func newSignInDesk(t *testing.T) (*terminalRig, <-chan error) {
	t.Helper()
	a := newActivationWith(t, clitest.Scenario{}, activationOptions{user: true, terminals: true})
	a.connect()
	a.s.enableTerminals(true, usualTerminalWaits, deskterm.Options{})
	checks := make(chan error, 8)
	a.s.SetSignIns(watchedSignIns{SignIns: a.cli, checks: checks})
	for _, dir := range a.dirs {
		bin := filepath.Join(dir, "claude")
		if _, err := os.Lstat(bin); err != nil {
			continue
		}
		if err := os.Remove(bin); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bin, []byte(curiousClaude), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.Marshal(testSignIn{State: a.host.state.Path, Dirs: a.dirs})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.terminalHome, testSignInFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	a.switchTerminals(true)
	r := &terminalRig{fixture: a.fixture, node: a.node.NodeID, server: a.srv}
	r.turn(true)
	return r, checks
}

func (r *terminalRig) signInTo(account, password string) string {
	r.t.Helper()
	w := r.as(laptopLogin, "POST", r.path(""), fmt.Sprintf(`{"kind":"sign_in","account":%q,"cols":80,"rows":24,"password":%q}`, account, password))
	var out OpenedTerminal
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		r.t.Fatalf("open: %d %s", w.Code, w.Body)
	}
	return out.ID
}

func (r *terminalRig) savedAs(account int) string {
	r.t.Helper()
	var state string
	_ = r.raw.QueryRow(`SELECT state FROM cli_accounts WHERE user_id=1 AND cli='claude' AND slot=? AND node_id=?`, account, r.node).Scan(&state)
	return state
}

func TestAnAgentThatAsksAnUnexpectedQuestionIsSignedInFromTheDesk(t *testing.T) {
	r, checks := newSignInDesk(t)
	answer := func(id, text string) {
		t.Helper()
		ws := r.attach(laptopLogin, id, 0)
		shown := ""
		for !strings.Contains(shown, "Which theme do you want?") {
			e := r.hear(ws, "")
			if e.Type == "ended" {
				t.Fatalf("ended as %s after %q", e.Reason, shown)
			}
			shown += string(e.Data)
		}
		r.say(ws, map[string]any{"op": "input", "data": text})
		for {
			if e := r.hear(ws, ""); e.Type == "ended" {
				if e.Reason != deskterm.Exited {
					t.Fatalf("ended as %s", e.Reason)
				}
				return
			}
		}
	}
	answer(r.signInTo("claude-2", testPassword), "no idea\n")
	if err := <-checks; err != nil {
		t.Fatal(err)
	}
	if state := r.savedAs(2); state != "" {
		t.Fatalf("a command that ended without a sign-in made the account %s", state)
	}
	answer(r.signInTo("claude-2", ""), "dark\n")
	if err := <-checks; err != nil || r.savedAs(2) != "connected" {
		t.Fatalf("after the sign-in: %v, the account is %q", err, r.savedAs(2))
	}
	var saved int
	if err := r.raw.QueryRow(`SELECT count(*) FROM cli_accounts`).Scan(&saved); err != nil || saved != 2 {
		t.Fatalf("%d accounts, %v: want the one that was there and the new one", saved, err)
	}
}
