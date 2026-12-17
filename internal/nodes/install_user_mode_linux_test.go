package nodes

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTheProtectedInstallRefusesAccountWithAUserModeNodeBeforeChangingAnything(t *testing.T) {
	r := newRecordingHost()
	r.host.userMode = func(login string) error {
		if login != "person" {
			t.Errorf("checked %q", login)
		}
		return errUserModeInstalled
	}
	if err := installOn(r.host, ""); !errors.Is(err, errUserModeInstalled) {
		t.Fatalf("%v", err)
	}
	if len(r.calls) != 0 {
		t.Fatalf("the install changed things first: %v", r.calls)
	}
}

func TestTheUserModeArtifactsThatBlockAProtectedInstall(t *testing.T) {
	for name, rel := range map[string]string{
		"service":    ".config/systemd/user/taskto-node.service",
		"program":    ".local/share/taskto/node/bin/taskto",
		"credential": ".local/state/taskto/node/credential",
	} {
		home := t.TempDir()
		if err := userModeArtifacts(home); err != nil {
			t.Fatalf("%s: an empty home is refused: %v", name, err)
		}
		path := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := userModeArtifacts(home); !errors.Is(err, errUserModeInstalled) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTheProductionProtectedInstallChecksForAUserModeNode(t *testing.T) {
	if productionNodeHost().userMode == nil {
		t.Fatal("the protected install does not look for a user-mode node")
	}
}
