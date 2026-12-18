package nodes

import (
	"strings"
	"testing"
)

func TestTheWindowsDoctorsLinesBecomeClosedCodes(t *testing.T) {
	out := strings.Join([]string{
		"ok install-kind", "ok not-privileged", "failed program", "ok service", "ok state", "not-checked credential",
		"ok tunnel", "not-checked chrome", "not-checked keep-awake", "not-checked update", "not-checked server",
		"needs-admin installation", "ok install-complete", "failed install-prepared", "failed uninstall-pending",
		"ok windows", "ok node-token", "needs-admin gate-state", "warning: you are an administrator",
		"ok C:\\Users\\a\\secret",
	}, "\n")
	lines := doctorLinesOf(windowsDoctorPairs(strings.NewReader(out)))
	if !validDoctor(lines) {
		t.Fatal(lines)
	}
	got := map[DoctorCheck]DoctorState{}
	for _, line := range lines {
		got[line.Check] = line.State
	}
	for check, want := range map[DoctorCheck]DoctorState{
		"install-kind": DoctorOK, "privileges": DoctorOK, "program": DoctorFailed, "credential": DoctorNotChecked,
		"chrome": DoctorNotChecked, "awake": DoctorNotChecked, "install": DoctorNeedsAdmin, "platform": DoctorOK,
		"node-token": DoctorOK, "gate-state": DoctorNeedsAdmin,
	} {
		if got[check] != want {
			t.Errorf("%s is %q, want %q", check, got[check], want)
		}
	}
	for _, left := range []DoctorCheck{"tunnel", "update", "server"} {
		if _, ok := got[left]; ok {
			t.Errorf("%s is reported", left)
		}
	}
}
