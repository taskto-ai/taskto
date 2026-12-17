package nodes

import (
	"os/exec"
	"testing"
)

func TestDoctorFailsTheStateAndCredentialForAnAccessListThatLetsAnotherAccountIn(t *testing.T) {
	f, kit := newServiceFixture(t, launchdKit)
	h := newDoctor(t, f, kit)
	h.acl = func() error { return refuseSharedACL(h.statePath()) }
	if lines, err := doctorLines(t, h, ""); err != nil || lines["state"] != "ok" || lines["credential"] != "ok" {
		t.Fatalf("before the list: %v %v", lines, err)
	}
	if out, err := exec.Command("/bin/chmod", "+a", "everyone allow read,list,search", h.statePath()).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	lines, err := doctorLines(t, h, "")
	if err == nil || lines["state"] != "failed" || lines["credential"] != "failed" {
		t.Fatalf("with the list: %v %v", lines, err)
	}
}
