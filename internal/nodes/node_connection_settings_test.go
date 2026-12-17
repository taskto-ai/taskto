//go:build unix

package nodes

import (
	"os"
	"testing"
)

func openState(t *testing.T) *os.Root {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "g")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func TestTheTunnelGraceIsWholeMinutesFromOneToThirty(t *testing.T) {
	root := openState(t)
	for _, good := range []string{"1", "10", "30"} {
		if err := ChangeNodeSetting(root, "cli.tunnel_grace", good, false); err != nil {
			t.Fatalf("%s: %v", good, err)
		}
	}
	for _, bad := range []string{"0", "31", "-1", "100", "ten", "1.5", "", "010", "1e1", " 5"} {
		if err := ChangeNodeSetting(root, "cli.tunnel_grace", bad, false); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	settings, err := LoadNodeSettings(root)
	if err != nil || settings.CLI.TunnelGrace != 30 {
		t.Fatalf("after refusals the grace is %d (%v), want the last good 30", settings.CLI.TunnelGrace, err)
	}
	if err := ChangeNodeSetting(root, "cli.tunnel_grace", "", true); err != nil {
		t.Fatal(err)
	}
	if settings, _ = LoadNodeSettings(root); settings.CLI.TunnelGrace != 0 {
		t.Fatalf("unset left %d", settings.CLI.TunnelGrace)
	}
}

func TestKeepAwakeIsOnUnlessTheFileSaysOff(t *testing.T) {
	root := openState(t)
	settings, err := LoadNodeSettings(root)
	if err != nil || settings.CLI.KeepAwakeOff {
		t.Fatalf("by default keep-awake is off: %+v %v", settings, err)
	}
	if err := ChangeNodeSetting(root, "cli.keep_awake", "off", false); err != nil {
		t.Fatal(err)
	}
	if settings, _ = LoadNodeSettings(root); !settings.CLI.KeepAwakeOff {
		t.Fatal("off was not kept")
	}
	for _, bad := range []string{"", "true", "ON", "yes", "1"} {
		if err := ChangeNodeSetting(root, "cli.keep_awake", bad, false); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if err := ChangeNodeSetting(root, "cli.keep_awake", "on", false); err != nil {
		t.Fatal(err)
	}
	if settings, _ = LoadNodeSettings(root); settings.CLI.KeepAwakeOff {
		t.Fatal("on was not kept")
	}
	shown := map[string]string{}
	for _, line := range settings.Lines() {
		shown[line.Key] = line.Value
	}
	if shown["cli.keep_awake"] != "on" || shown["cli.tunnel_grace"] != "10 (default)" {
		t.Fatalf("the settings show %v", shown)
	}
}

func TestAFileWithABadGraceOrKeepAwakeIsRefusedWhole(t *testing.T) {
	for name, doc := range map[string]string{
		"a grace of zero":      `{"cli":{"tunnel_grace":0}}`,
		"a grace above thirty": `{"cli":{"tunnel_grace":31}}`,
		"a grace as text":      `{"cli":{"tunnel_grace":"10"}}`,
		"a fractional grace":   `{"cli":{"tunnel_grace":1.5}}`,
		"keep-awake as a bool": `{"cli":{"keep_awake":true}}`,
		"keep-awake as maybe":  `{"cli":{"keep_awake":"maybe"}}`,
	} {
		if _, err := parseNodeConfig([]byte(doc)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	got, err := parseNodeConfig([]byte(`{"cli":{"tunnel_grace":20,"keep_awake":"off"}}`))
	if err != nil || got.CLI.TunnelGrace != 20 || !got.CLI.KeepAwakeOff {
		t.Fatalf("%+v %v", got, err)
	}
}
