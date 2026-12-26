//go:build linux || darwin

package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodes"
)

func TestTheComputerIsPausedAndResumedByCommand(t *testing.T) {
	open := openTempState(t)
	for _, step := range []struct {
		word, says string
		paused     bool
	}{{"pause", pausedText, true}, {"pause", pausedText, true}, {"resume", resumedText, false}} {
		var out bytes.Buffer
		if err := runNodePause([]string{step.word}, &out, open); err != nil || out.String() != step.says+"\n" {
			t.Fatalf("%s: %q %v", step.word, out.String(), err)
		}
		state, err := open()
		if err != nil {
			t.Fatal(err)
		}
		paused, err := nodes.NodePaused(state)
		_ = state.Close()
		if err != nil || paused != step.paused {
			t.Fatalf("after %s: %v %v", step.word, paused, err)
		}
	}
}

func TestThePauseCommandTakesNothingElse(t *testing.T) {
	open := func() (*nodes.NodeState, error) {
		t.Error("the state was opened")
		return nil, errors.New("not to be opened")
	}
	for _, args := range [][]string{nil, {"stop"}, {"pause", "now"}, {"resume", "--force"}} {
		if runNodePause(args, &bytes.Buffer{}, open) == nil {
			t.Errorf("%q was accepted", args)
		}
	}
}

func TestTheNodeTheCommandBuildsFollowsThePause(t *testing.T) {
	state := heldState(t, cliStateFixture(t, ""))
	opts, err := withNodeCLI(nodes.NodeOptions{WorkDir: t.TempDir()}, state)
	if err != nil {
		t.Fatal(err)
	}
	account := cliowner.Account{User: 7, Identity: strings.Repeat("0a1b2c3d", 4)}
	cli, err := opts.CLI(account)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	for _, paused := range []bool{false, true} {
		if err := nodes.SetNodePaused(state, paused); err != nil {
			t.Fatal(err)
		}
		if (opts.Hold.Now() == nodeactivity.Paused) != paused {
			t.Errorf("the node's switch is not %v", paused)
		}
	}
	job := `{"user":7,"job":"j` + strings.Repeat("0a1b2c3d", 4) + `","conversation":7,"command":"true","deadline":1}`
	req := httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(job))
	req.Header.Set(nodes.IdentityHeader, account.Identity)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	cli.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"paused"`) {
		t.Errorf("a job on a paused computer: %d %s", rec.Code, rec.Body)
	}
}
