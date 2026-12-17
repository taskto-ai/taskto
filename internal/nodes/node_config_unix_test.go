//go:build unix

package nodes

import (
	"os"
	"testing"
)

func TestAMisspelledSettingKeyIsRefusedBeforeTheOldFilesAreMigrated(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := root.WriteFile(nodeSettingsFile, []byte(`{"chrome":"/usr/bin/chrome"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, unset := range []bool{false, true} {
		if err := ChangeNodeSetting(root, "typo", "x", unset); err == nil {
			t.Fatalf("a misspelled key was accepted (unset %v)", unset)
		}
	}
	if _, err := root.Lstat(nodeConfigFile); err == nil {
		t.Error("a refused key migrated the old files into node.json")
	}
	if _, err := root.Lstat(nodeSettingsFile); err != nil {
		t.Errorf("a refused key removed the old file: %v", err)
	}
	if _, err := root.Lstat(nodeConfigLockFile); err == nil {
		t.Error("a refused key took the settings lock")
	}
}
