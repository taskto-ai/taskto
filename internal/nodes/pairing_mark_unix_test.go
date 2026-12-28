//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodeterminals"
)

const pairingTestCode = "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH"

func switchOnWithWorkDir(t *testing.T, state *os.Root) {
	t.Helper()
	if err := ChangeNodeSetting(state, "cli.workdir", "/srv/work", false); err != nil {
		t.Fatal(err)
	}
	if err := SetNodeTerminals(state, true); err != nil {
		t.Fatal(err)
	}
	if err := SetNodeModel(&NodeState{Root: state}, testModel(t)); err != nil {
		t.Fatal(err)
	}
}

func wantTerminals(t *testing.T, state *os.Root, want bool, when string) {
	t.Helper()
	settings, err := LoadNodeSettings(state)
	if err != nil || settings.Terminals != want {
		t.Fatalf("%s: terminals %v, want %v, %v", when, settings.Terminals, want, err)
	}
	if _, on, err := NodeModel(state); err != nil || on != want {
		t.Fatalf("%s: the model %v, want %v, %v", when, on, want, err)
	}
	if _, err := state.Lstat(nodeModelKeyFile); (err == nil) != want {
		t.Fatalf("%s: the model's key: %v", when, err)
	}
	if settings.CLI.WorkDir != "/srv/work" {
		t.Fatalf("%s: the other settings changed: %+v", when, settings)
	}
}

func breakNodeConfig(t *testing.T, state *os.Root) {
	t.Helper()
	if err := state.WriteFile(nodeConfigFile, []byte(`{"terminal":{"on":true},"nonsense":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func pairWith(t *testing.T, host userHost, credential string) {
	t.Helper()
	redeem := func(context.Context, pairRequest) (pairedNode, error) {
		return pairedNode{credential: credential, phrase: "one two three", account: testAccount}, nil
	}
	if err := pairUserOn(t.Context(), host, "https://taskto.example", pairingTestCode, "laptop", func(string) {}, redeem); err != nil {
		t.Fatal(err)
	}
}

func serveGateRecord(t *testing.T, record gateRecord, factory NodeTerminalsFactory) {
	t.Helper()
	gateEnd, nodeEnd := net.Pipe()
	link := newGateLink(gateEnd, 0, linkLimits{})
	done := make(chan error, 1)
	built := make(chan struct{})
	opts := NodeOptions{Terminals: func(account cliowner.Account, mark pairingMark) (*nodeterminals.Terminals, error) {
		defer close(built)
		return factory(account, mark)
	}}
	go func() { done <- serveHandshaken(t.Context(), opts, nodeEnd) }()
	if err := link.sendPin(pinOf(record)); err != nil {
		t.Fatal(err)
	}
	<-built
	_ = gateEnd.Close()
	if err := <-done; err != nil {
		t.Logf("the node ended with its link: %v", err)
	}
}

func TestTheProtectedNodeSwitchesTerminalsOffForAPairingItHasNotSeen(t *testing.T) {
	state, _ := newUserHome(t)
	factory := testTerminals(t, state, realTempDir(t))
	first := gateRecord{credential: testCredential(), server: "https://taskto.example", account: testAccount}
	again := first
	again.credential = strings.Repeat("A", pairCredentialLength)

	switchOnWithWorkDir(t, state.Root)
	serveGateRecord(t, first, factory)
	wantTerminals(t, state.Root, false, "switched on before the first pairing")

	switchOnWithWorkDir(t, state.Root)
	serveGateRecord(t, first, factory)
	wantTerminals(t, state.Root, true, "the same pairing after a restart")

	serveGateRecord(t, again, factory)
	wantTerminals(t, state.Root, false, "the same account and server, paired again")
}

func TestTerminalsDoNotStartWhenThePairingCannotBeChecked(t *testing.T) {
	state, _ := newUserHome(t)
	factory := testTerminals(t, state, realTempDir(t))
	if terminals, err := factory(testAccount, pairingMark{}); !errors.Is(err, errNoPairingMark) || terminals != nil {
		t.Fatalf("with no mark: %v %v", terminals, err)
	}
	breakNodeConfig(t, state.Root)
	if terminals, err := factory(testAccount, testMark); err == nil || terminals != nil {
		t.Fatalf("with settings that can't be read: %v %v", terminals, err)
	}
	if _, err := state.Root.Lstat(nodePairingFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the pairing counts as seen with the switch still on: %v", err)
	}
}

func TestUnpairSwitchesTerminalsOff(t *testing.T) {
	state, home := newUserHome(t)
	host, seen := testUserHost(t, state, home)
	writeUserRecord(t, state, userRecord())
	switchOnWithWorkDir(t, state.Root)
	if err := unpairUserOn(host, func(string) {}); err != nil {
		t.Fatal(err)
	}
	wantTerminals(t, state.Root, false, "after unpair")

	writeUserRecord(t, state, userRecord())
	breakNodeConfig(t, state.Root)
	if err := unpairUserOn(host, func(string) {}); err != nil {
		t.Fatalf("broken settings keep the computer paired: %v", err)
	}
	if _, got := readUser(t, state); got != recordUnpaired || !strings.Contains(strings.Join(seen.all(), "\n"), "could not be switched off") {
		t.Fatalf("%v, said %q", got, seen.all())
	}
}

func TestANewPairingStartsWithTerminalsOffHoweverTheLastOneEnded(t *testing.T) {
	state, home := newUserHome(t)
	host, _ := testUserHost(t, state, home)
	switchOnWithWorkDir(t, state.Root)
	pairWith(t, host, testCredential())
	wantTerminals(t, state.Root, false, "switched on while unpaired")

	switchOnWithWorkDir(t, state.Root)
	if err := os.Remove(filepath.Join(state.Path, gateCredentialName)); err != nil {
		t.Fatal(err)
	}
	pairWith(t, host, strings.Repeat("A", pairCredentialLength))
	wantTerminals(t, state.Root, false, "the credential removed by hand")

	switchOnWithWorkDir(t, state.Root)
	if err := adoptPairing(state.Root, pairingMarkOf(strings.Repeat("A", pairCredentialLength))); err != nil {
		t.Fatal(err)
	}
	wantTerminals(t, state.Root, true, "switched on after pairing, before the node first connects")
}

func TestARefusedPairingLeavesTheSwitchOfTheOneThereIs(t *testing.T) {
	state, home := newUserHome(t)
	host, _ := testUserHost(t, state, home)
	writeUserRecord(t, state, userRecord())
	switchOnWithWorkDir(t, state.Root)
	redeem := func(context.Context, pairRequest) (pairedNode, error) {
		t.Error("the code was sent")
		return pairedNode{}, errPairServerRefused
	}
	if err := pairUserOn(t.Context(), host, "https://taskto.example", pairingTestCode, "laptop", func(string) {}, redeem); err == nil {
		t.Fatal("paired over a pairing")
	}
	wantTerminals(t, state.Root, true, "after a refused pairing")
}

func TestUninstallThatKeepsTheFilesSwitchesTerminalsOff(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		switchOnWithWorkDir(t, f.state.Root)
		if err := uninstallUserOn(f.host, false); err != nil {
			t.Fatal(err)
		}
		wantTerminals(t, f.state.Root, false, "after uninstall")
	})
}

func TestUninstallFinishesWithSettingsItCannotRead(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		breakNodeConfig(t, f.state.Root)
		if err := uninstallUserOn(f.host, false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(f.host.programPath()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the program is still there: %v", err)
		}
	})
}
