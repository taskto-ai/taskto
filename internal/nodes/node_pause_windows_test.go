package nodes

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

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
