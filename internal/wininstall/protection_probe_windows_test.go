package wininstall

import (
	"errors"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/winsupervisor"
)

func TestTheSupervisorsAnswerBecomesTheDoctorsLine(t *testing.T) {
	if err := protectionResult([]byte("P1")); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(protectionResult([]byte("P2")), ErrDoctor) {
		t.Fatal("a broken protection passed")
	}
	for _, reply := range []string{"P0", "P3", "P9", "", "S1", "P11"} {
		if !errors.Is(protectionResult([]byte(reply)), errNotChecked) {
			t.Errorf("%q is not not-checked", reply)
		}
	}
	if winsupervisor.ProtectionHolds != '1' {
		t.Fatal("the wire values moved")
	}
}

func TestDoctorSoftChecksNeverFailTheRunAndTheProbeIsAdminOnlyAndUnrunnableIsNotChecked(t *testing.T) {
	bad := func() error { return errors.New("untrusted text from the operating system") }
	c := checks{desktop: bad, chrome: bad, git: bad, protection: bad}
	var out strings.Builder
	if err := c.report(&out); err != nil || strings.Contains(out.String(), "failed ") || !strings.Contains(out.String(), "needs-admin process-protection\n") {
		t.Fatal(err, out.String())
	}
	for _, want := range []string{"not-checked desktop\n", "not-checked chrome\n", "not-checked git\n"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(want, out.String())
		}
	}
	c.admin = true
	out.Reset()
	if err := c.report(&out); !errors.Is(err, ErrDoctor) || !strings.Contains(out.String(), "failed process-protection\n") {
		t.Fatal(err, out.String())
	}
	c.protection = func() error { return errNotChecked }
	out.Reset()
	if err := c.report(&out); errors.Is(err, ErrDoctor) && strings.Contains(out.String(), "failed process-protection") || !strings.Contains(out.String(), "not-checked process-protection\n") {
		t.Fatal(err, out.String())
	}
	c.protection = func() error { return nil }
	out.Reset()
	_ = c.report(&out)
	if !strings.Contains(out.String(), "ok process-protection\n") || strings.Contains(out.String(), "untrusted") {
		t.Fatal(out.String())
	}
}
