//go:build linux || darwin

package nodes

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
)

type openingBrowsers struct{ *countedBrowsers }

func (openingBrowsers) Start(context.Context, cliowner.Account, browser.Kind, ...browser.StartOption) error {
	return nil
}

func TestTheServedNodeRefusesEveryKindOfNewWorkWhileItsSettingsSayPaused(t *testing.T) {
	state, home := newUserHome(t)
	if err := adoptPairing(state.Root, testMark); err != nil {
		t.Fatal(err)
	}
	if err := SetNodeTerminals(state.Root, true); err != nil {
		t.Fatal(err)
	}
	folder, err := AddNodeFolder(state.Root, state.Path, realTempDir(t), "", true)
	if err != nil {
		t.Fatal(err)
	}
	clis := realTempDir(t)
	if err := os.WriteFile(filepath.Join(clis, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	pause := PauseSwitch(state)
	probe := &factoryProbe{}
	opts := NodeOptions{
		Account: testAccount, pairing: testMark, Paused: pause, State: state.Path, StateRoot: state.Root, HomeState: state.Root,
		Folders:   NewFolderSource(state.Root, state.Path),
		Terminals: testTerminals(t, state, home),
		CLI:       NewNodeCLIFactory(NodeCLIConfig{State: state.Path, WorkDir: filepath.Join(state.Path, "work"), Dirs: []string{clis}, Paused: pause}),
		Browsers:  probe.factory(openingBrowsers{&countedBrowsers{personal: true, testing: true}}),
		Display:   func() ([]string, error) { return nil, nil },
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
	served := framedNode{harness, h2Client(t, harness.tunnel(1)), func() {}}
	work := map[string]struct{ path, body string }{
		"a sign-in": {"/logins", `{"user":7,"cli":"claude","slot":""}`},
		"a shell":   {"/terminals", `{"user":7,"kind":"shell","folder":"home","cols":80,"rows":24}`},
		"a browser": {"/browser/users/7/start", `{"browser":"testing"}`},
		"a listing": {"/folders/users/7/" + folder.ID + "/list", `{"path":""}`},
	}
	for _, paused := range []bool{true, false} {
		if err := SetNodePaused(state, paused); err != nil {
			t.Fatal(err)
		}
		for name, w := range work {
			status, body := served.do(t, http.MethodPost, w.path, w.body)
			if refused := status == http.StatusConflict && strings.Contains(body, `"code":"paused"`); refused != paused {
				t.Errorf("%s with paused %v: %d %s", name, paused, status, body)
			}
		}
		if home, err := opts.homeConnection(); err != nil || home.paused() != paused {
			t.Errorf("the home connection with paused %v: %v", paused, err)
		}
	}
}
