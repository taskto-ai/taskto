//go:build !taskto_ci_sip

package nodes

import "testing"

func TestTheSystemIntegrityCheckAsksTheSystemsOwnProgram(t *testing.T) {
	if csrutilPath != "/usr/bin/csrutil" {
		t.Fatalf("the check asks %q", csrutilPath)
	}
}
