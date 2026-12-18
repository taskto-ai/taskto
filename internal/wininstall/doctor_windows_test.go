package wininstall

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsec"
)

func TestDoctorWindowsBuild(t *testing.T) {
	for _, tc := range []struct {
		product byte
		build   uint32
		ok      bool
	}{
		{1, 19044, false}, {1, 19045, true}, {1, 22631, true},
		{2, 26000, false}, {3, 20347, false}, {3, 20348, true}, {3, 26100, true}, {0, 26100, false},
	} {
		v := &windows.OsVersionInfoEx{MajorVersion: 10, BuildNumber: tc.build, ProductType: tc.product}
		if (supportedOS(v) == nil) != tc.ok {
			t.Fatal(tc)
		}
	}
	if supportedOS(nil) == nil {
		t.Fatal("unreadable version accepted")
	}
	must(t, supportedOS(windows.RtlGetVersion()))
}

func TestDoctorLimitsAccessAndOutput(t *testing.T) {
	var calls int
	privileged := func() error { calls++; return nil }
	good := func() error { return nil }
	c := checks{system: good, uac: good, token: good, program: good, service: privileged, records: privileged, hidden: privileged}
	var out strings.Builder
	must(t, c.report(&out))
	if calls != 0 {
		t.Fatal("ordinary run attempted privileged check")
	}
	for _, name := range []string{"service", "records", "gate-hidden", "gate-rights", "gate-state", "credential", "supervisor", "gate-process", "node-session", "node-state"} {
		if !strings.Contains(out.String(), "needs-admin "+name+"\n") {
			t.Fatal(out.String())
		}
	}
	c.admin = true
	c.token = nil
	out.Reset()
	must(t, c.report(&out))
	if calls != 3 || !strings.Contains(out.String(), "not-checked node-token\n") || !strings.Contains(out.String(), "not-checked credential\n") || strings.Contains(out.String(), "ok tunnel\n") {
		t.Fatal(out.String())
	}
	for _, item := range []struct {
		name  string
		check *func() error
	}{
		{"windows", &c.system}, {"uac", &c.uac}, {"program", &c.program}, {"service", &c.service}, {"records", &c.records}, {"gate-hidden", &c.hidden},
	} {
		before := *item.check
		*item.check = func() error { return errors.New("untrusted text from the operating system") }
		out.Reset()
		if !errors.Is(c.report(&out), ErrDoctor) || !strings.Contains(out.String(), "failed "+item.name+"\n") || strings.Count(out.String(), "failed ") != 1 || strings.Contains(out.String(), "untrusted") {
			t.Fatal(item.name, out.String())
		}
		*item.check = before
	}
}

func TestDoctorInstalledProgram(t *testing.T) {
	r, _ := fixture(t)
	must(t, r.policy.EnsureDir(r.dir))
	left := filepath.Join(r.dir, "taskto.exe")
	right := filepath.Join(r.dir, "running.exe")
	must(t, r.policy.WriteNew(r.dir, "taskto.exe", []byte("program")))
	if comparePrograms(left, right, r.policy.Owner) == nil {
		t.Fatal("accepted missing program")
	}
	must(t, r.policy.WriteNew(r.dir, "running.exe", []byte("program")))
	must(t, comparePrograms(left, right, r.policy.Owner))
	must(t, r.policy.Replace(r.dir, "taskto.exe", []byte("changed")))
	if comparePrograms(left, right, r.policy.Owner) == nil {
		t.Fatal("accepted different program")
	}
	must(t, os.Remove(left))
	must(t, os.Link(right, left))
	if comparePrograms(left, right, r.policy.Owner) == nil {
		t.Fatal("accepted linked program")
	}
}

func TestDoctorNoInstallDoesNotWrite(t *testing.T) {
	r, _ := fixture(t)
	if _, err := r.installed(); !errors.Is(err, ErrState) {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created state", err)
	}
}

func TestDoctorProbesOfTheRunningProgramsAreAdminOnlyAndFailClosed(t *testing.T) {
	good := func() error { return nil }
	bad := func() error { return errors.New("untrusted text from the operating system") }
	c := checks{admin: true, gateProcess: good, nodeSession: bad, nodeState: good}
	var out strings.Builder
	if !errors.Is(c.report(&out), ErrDoctor) {
		t.Fatal(out.String())
	}
	for _, want := range []string{"ok gate-process\n", "failed node-session\n", "ok node-state\n"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(want, out.String())
		}
	}
	if strings.Contains(out.String(), "untrusted") {
		t.Fatal(out.String())
	}
}

func TestDoctorNodeStateIsAbsentOrThePersonsAndPrivate(t *testing.T) {
	owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
	must(t, err)
	_, person := fixture(t)
	profile := filepath.Join(person.Profile.Path, "Redirected")
	must(t, winsec.Private{Owner: owner}.EnsureDir(profile))
	if err := nodeStateAt(profile, owner); err != nil {
		t.Fatal("absent state refused", err)
	}
	dir := profile
	for _, part := range []string{"taskto", "node"} {
		dir = filepath.Join(dir, part)
		must(t, winsec.Private{Owner: owner}.EnsureDir(dir))
	}
	if err := nodeStateAt(profile, owner); err != nil {
		t.Fatal(err)
	}
	other, err := windows.StringToSid("S-1-5-21-1-2-3-1001")
	must(t, err)
	if nodeStateAt(profile, other) == nil {
		t.Fatal("another owner's state accepted")
	}
}
