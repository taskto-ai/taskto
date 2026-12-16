package nodes

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func addACL(t *testing.T, path, entry string) {
	t.Helper()
	if out, err := exec.Command("/bin/chmod", "+a", entry, path).CombinedOutput(); err != nil {
		t.Skipf("this volume takes no access lists: %v %s", err, out)
	}
}

func TestADirectoryWithAnAccessListThatLetsAnotherAccountInIsRefusedAndItsInheritedGrantsToo(t *testing.T) {
	state, home := newUserHome(t)
	host, _ := testUserHost(t, state, home)
	if err := refuseSharedACL(state.Path); err != nil {
		t.Fatalf("a plain directory: %v", err)
	}
	addACL(t, state.Path, "everyone allow read,list,search,file_inherit,directory_inherit")
	if err := refuseSharedACL(state.Path); !errors.Is(err, errSharedACL) {
		t.Fatalf("the directory's list: %v", err)
	}
	if _, err := host.admit(); !errors.Is(err, errSharedACL) {
		t.Fatalf("serve and pair: %v", err)
	}
	if err := serveUserMode(t.Context(), NodeOptions{Sweep: func() error { t.Error("the sweep ran"); return nil }}, host); !errors.Is(err, errSharedACL) {
		t.Fatalf("serve: %v", err)
	}
}

func TestACredentialThatInheritedAGrantStaysUnusableAfterChmod(t *testing.T) {
	state, home := newUserHome(t)
	host, _ := testUserHost(t, state, home)
	writeUserRecord(t, state, userRecord())
	credential := filepath.Join(state.Path, gateCredentialName)
	addACL(t, credential, "everyone allow read")
	if err := os.Chmod(credential, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := refuseSharedACL(state.Path); !errors.Is(err, errSharedACL) {
		t.Fatalf("the credential's list: %v", err)
	}
	if _, err := host.admit(); !errors.Is(err, errSharedACL) {
		t.Fatalf("admit: %v", err)
	}
}

func TestADenyOnlyAccessListIsAccepted(t *testing.T) {
	state, _ := newUserHome(t)
	addACL(t, state.Path, "everyone deny delete")
	if err := refuseSharedACL(state.Path); err != nil {
		t.Fatalf("a deny entry: %v", err)
	}
}
