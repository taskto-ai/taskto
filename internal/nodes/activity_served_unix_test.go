//go:build linux || darwin

package nodes

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/nodeactivity"
)

func decodeActivity(t *testing.T, body string) activityReply {
	t.Helper()
	var reply activityReply
	if err := json.Unmarshal([]byte(body), &reply); err != nil || !reply.valid() {
		t.Fatalf("%s is not a report: %v", body, err)
	}
	return reply
}

func TestANodeRunAsAServiceReportsWhatItRunsToItsPersonOnly(t *testing.T) {
	state, home := newUserHome(t)
	if err := adoptPairing(state.Root, testMark); err != nil {
		t.Fatal(err)
	}
	if err := SetNodeTerminals(state.Root, true); err != nil {
		t.Fatal(err)
	}
	var unsafe atomic.Bool
	state.work.use(func() error {
		if unsafe.Load() {
			return errNodeRoot
		}
		return nil
	}, func(string) {})
	hold := WorkSwitch(state)
	opts := NodeOptions{
		Account: testAccount, pairing: testMark, Hold: hold, State: state.Path, StateRoot: state.Root, HomeState: state.Root,
		Terminals: testTerminals(t, state, home),
		CLI:       NewNodeCLIFactory(NodeCLIConfig{State: state.Path, WorkDir: filepath.Join(state.Path, "work"), Dirs: []string{realTempDir(t)}, Hold: hold}),
	}
	gate, node := tcpPair(t)
	ended := make(chan error, 1)
	go func() { ended <- opts.serve(t.Context(), node) }()
	t.Cleanup(func() {
		_ = gate.Close()
		if err := <-ended; err != nil {
			t.Log("the node ended:", err)
		}
	})
	harness := newGateHarness(t, gate)
	client := h2Client(t, harness.tunnel(1))
	served := framedNode{harness, client, func() {}}
	const mine = "/activity/users/7"
	idle := `{"paused":false,"running":[],"app":false,"version":"` + NodeVersion + `"}` + "\n"
	if status, body := served.do(t, http.MethodGet, mine, ""); status != http.StatusOK || body != idle {
		t.Fatalf("an idle node: %d %s", status, body)
	}
	if status, body := served.do(t, http.MethodPost, "/terminals", `{"user":7,"kind":"shell","folder":"home","cols":80,"rows":24}`); status != http.StatusOK {
		t.Fatalf("open a shell: %d %s", status, body)
	}
	if err := SetNodePaused(state, true); err != nil {
		t.Fatal(err)
	}
	status, body := served.do(t, http.MethodGet, mine, "")
	reply := decodeActivity(t, body)
	if status != http.StatusOK || !*reply.Paused || *reply.App || len(*reply.Running) != 1 {
		t.Fatalf("a paused node with a shell: %d %s", status, body)
	}
	if item := (*reply.Running)[0]; item.Kind != nodeactivity.Terminal || item.Name != "shell" || item.Since == 0 {
		t.Fatalf("the shell is reported as %+v", item)
	}
	unsafe.Store(true)
	for _, paused := range []bool{false, true} {
		if err := SetNodePaused(state, paused); err != nil {
			t.Fatal(err)
		}
		status, body := served.do(t, http.MethodGet, mine, "")
		if reply := decodeActivity(t, body); status != http.StatusOK || *reply.Paused != paused || len(*reply.Running) != 1 {
			t.Fatalf("on an unsafe account, paused %v: %d %s", paused, status, body)
		} else if reply.Refuses != nil {
			t.Fatalf("a server that did not ask for the refusal would not read %s", body)
		}
	}
	for _, path := range []string{"/activity/users/8", "/activity/users/07", mine + "?all=1", "/activity", "/activity/users/"} {
		if status, body := served.do(t, http.MethodGet, path, ""); status != http.StatusNotFound {
			t.Errorf("%s: %d %s", path, status, body)
		}
	}
	if status, body := served.do(t, http.MethodPost, mine, `{"paused":false}`); status == http.StatusOK || !hold.Paused() {
		t.Errorf("a write to the route: %d %s", status, body)
	}
}
