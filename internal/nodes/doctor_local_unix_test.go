//go:build linux || darwin

package nodes

import "testing"

func TestTheNodesOwnDoctorGivesAReportTheServerTakes(t *testing.T) {
	newUserHome(t)
	if lines := nodeLocalDoctor(t.Context()); len(lines) == 0 || !validDoctor(lines) {
		t.Fatalf("%+v", lines)
	}
}
