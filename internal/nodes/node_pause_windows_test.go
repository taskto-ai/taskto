package nodes

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/privcheck"
)

func TestWindowsPauseIsKeptBesideTheOtherSettingsAndADamagedFileIsPaused(t *testing.T) {
	state := windowsUserState(t)
	paused := PauseSwitch(state)
	if err := ChangeNodeSetting(state, "updates", UpdateOff, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		if err := SetNodePaused(state, want); err != nil || paused() != want {
			t.Fatalf("want %v: %v", want, err)
		}
		if settings, err := LoadNodeSettings(state); err != nil || settings.Updates != UpdateOff {
			t.Fatalf("%+v %v", settings, err)
		}
	}
	if _, err := parseNodeConfig([]byte(`{"paused":"yes"}`)); err == nil {
		t.Fatal("a pause that is not true or false was accepted")
	}
}

func TestWindowsNodeRefusesEveryKindOfNewWorkWhileItsSettingsSayPaused(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	e := newTunnelEnv(t, envOptions{unpaired: true})
	state := windowsUserState(t)
	opts := NewNodeOptions(state)
	opts.Program = windowsProgram(t, state, "claude.exe")
	host, seen := windowsUserHost(state)
	var unsafe atomic.Bool
	host.privileges = func() error {
		if unsafe.Load() {
			return privcheck.ErrToken
		}
		return nil
	}
	run := startWindowsHost(t, e, host, seen, opts)
	switchWindows(t, state, "powershell")
	user := strconv.FormatInt(run.node.UserID, 10)
	client := e.s.Client(run.node.UserID, run.node.NodeID)
	for _, hold := range []nodeactivity.Hold{nodeactivity.Paused, nodeactivity.UnsafeAccount} {
		if err := SetNodePaused(state, hold == nodeactivity.Paused); err != nil {
			t.Fatal(err)
		}
		unsafe.Store(hold == nodeactivity.UnsafeAccount)
		if report, err := askActivity(t.Context(), client, run.node.UserID, activityWait); err != nil || report.Paused != (hold == nodeactivity.Paused) || report.App || report.Version != NodeVersion || len(report.Running) != 0 {
			t.Errorf("an idle service with %s reported %+v: %v", hold, report, err)
		}
		for name, w := range map[string]struct{ path, body string }{
			"a sign-in": {"/logins", `{"user":` + user + `,"cli":"claude","slot":""}`},
			"a job":     {"/jobs", `{"user":` + user + `,"job":"j` + strings.Repeat("0a1b2c3d", 4) + `","conversation":7,"command":"true","deadline":1}`},
			"a shell":   {"/terminals", `{"user":` + user + `,"kind":"shell","folder":"home","cols":80,"rows":24}`},
			"a browser": {"/browser/users/" + user + "/start", `{"browser":"testing"}`},
			"a listing": {"/folders/users/" + user + "/" + strings.Repeat("a", 32) + "/list", `{"path":""}`},
		} {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://node"+w.path, strings.NewReader(w.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set(IdentityHeader, run.node.Identity)
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), `"code":"`+string(hold)+`"`) {
				t.Errorf("%s with %s: %d %s", name, hold, resp.StatusCode, body)
			}
		}
	}
	if !e.s.Online(run.node.NodeID) {
		t.Fatal("the node left when it refused work")
	}
}

func TestWindowsPausedNodeStartsNoWaitingTurnOnAnUnsafeAccount(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	e := newTunnelEnv(t, envOptions{unpaired: true})
	state := windowsUserState(t)
	opts := NewNodeOptions(state)
	opts.Program = windowsProgram(t, state, "synthetic.exe")
	host, seen := windowsUserHost(state)
	var unsafe atomic.Bool
	host.privileges = func() error {
		if unsafe.Load() {
			return privcheck.ErrToken
		}
		return nil
	}
	run := startWindowsHost(t, e, host, seen, opts)
	client := cliworker.NewRemoteWith(&http.Client{Transport: e.s.Client(run.node.UserID, run.node.NodeID)})
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	person := cliowner.Account{User: run.node.UserID, Identity: run.node.Identity}
	turn := func(conversation int64) cliworker.NodeTurnSpec {
		name := "t" + strconv.FormatInt(conversation, 10)
		return cliworker.NodeTurnSpec{ID: name, User: person.User, Identity: person.Identity, CLI: cliworker.Claude, Conversation: conversation, Session: "session-" + name, Prompt: "synthetic prompt", ToolsToken: strings.Repeat("b", 64), TTLMillis: 35000}
	}
	const places = 3
	for i := int64(1); i <= places; i++ {
		if _, err := client.StartNodeTurn(ctx, turn(i)); err != nil {
			t.Fatal(err)
		}
		awaitGate(t, "the turn to run", func() bool {
			asked, err := client.NodePermissions(ctx, person, i)
			return err == nil && len(asked) == 1
		})
	}
	last := turn(places + 1)
	if _, err := client.StartNodeTurn(ctx, last); err != nil {
		t.Fatal(err)
	}
	if err := SetNodePaused(state, true); err != nil {
		t.Fatal(err)
	}
	unsafe.Store(true)
	if opts.Hold.Now() != nodeactivity.Paused {
		t.Fatal("the pause is no longer the reason shown")
	}
	if _, err := client.StopNodeTurn(ctx, person, turn(1).ID); err != nil {
		t.Fatal(err)
	}
	guard := cliworker.NewNodeEventGuard(last.CLI, last.Session, "", nil)
	for after, done := 0, false; !done; {
		var events []cliworker.Event
		var err error
		if events, done, after, err = client.NodeEventsUpTo(ctx, person, last.ID, after, guard); err != nil {
			t.Fatal(err)
		}
		if !done {
			continue
		}
		if end := events[len(events)-1]; end.Status != cliworker.StatusFailed || end.Text != cliworker.ErrUnsafeAccount.Error() {
			t.Fatalf("the turn that waited: %+v", end)
		}
	}
}
