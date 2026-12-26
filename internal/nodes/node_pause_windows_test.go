package nodes

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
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
	run := startWindowsUser(t, e, state, opts)
	switchWindows(t, state, "powershell")
	if err := SetNodePaused(state, true); err != nil {
		t.Fatal(err)
	}
	user := strconv.FormatInt(run.node.UserID, 10)
	client := e.s.Client(run.node.UserID, run.node.NodeID)
	if report, err := askActivity(t.Context(), client, run.node.UserID, activityWait); err != nil || !report.Paused || report.App || report.Version != NodeVersion || len(report.Running) != 0 {
		t.Errorf("a paused, idle service reported %+v: %v", report, err)
	}
	for name, w := range map[string]struct{ path, body string }{
		"a sign-in": {"/logins", `{"user":` + user + `,"cli":"claude","slot":""}`},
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
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), `"code":"paused"`) {
			t.Errorf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
}
