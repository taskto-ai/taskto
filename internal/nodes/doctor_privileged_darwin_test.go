package nodes

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const doctorDseditgroup = "/usr/sbin/dseditgroup"

type ciDoctor struct {
	*ciDaemon
	host           macDoctorHost
	disabled       string
	meta           supervisorMetadata
	stopSupervisor func()
}

func (d *ciDoctor) startSupervisor() {
	d.t.Helper()
	d.stopSupervisor = d.standInSupervisor()
	d.awaitReady()
}

func newCIDoctor(t *testing.T) *ciDoctor {
	t.Helper()
	d := &ciDoctor{ciDaemon: newCIDaemon(t)}
	if err := d.install(); err != nil {
		t.Fatal(err)
	}
	d.startSupervisor()
	meta, err := readSupervisorMetadataAt(d.paths.metadata())
	if err != nil {
		t.Fatal(err)
	}
	d.meta = meta
	d.requireReSignedCopy()
	d.host = newMacDoctorHost(d.paths)
	d.host.sip = func() error { return nil }
	d.host.launchctl = func(args ...string) (string, error) {
		if args[0] == "print-disabled" && d.disabled != "" {
			return d.disabled, nil
		}
		return runLaunchctl(args...)
	}
	d.host.reach = func(string) error { return nil }
	d.host.sandbox = func() (bool, bool) { return true, true }
	return d
}

func (d *ciDoctor) giveGateACredential() {
	d.t.Helper()
	path := filepath.Join(d.paths.state, gateCredentialName)
	if err := os.WriteFile(path, []byte("credential"), 0600); err != nil {
		d.t.Fatal(err)
	}
	if err := os.Chown(path, int(d.meta.GateUID), int(d.meta.GateGID)); err != nil {
		d.t.Fatal(err)
	}
}

func (d *ciDoctor) results() map[string]string {
	d.t.Helper()
	results, _ := d.host.results("https://example.invalid")
	got := map[string]string{}
	for _, r := range results {
		got[r.check.id] = r.result
	}
	return got
}

func (d *ciDoctor) requireReSignedCopy() {
	d.t.Helper()
	original, err := inspectProgram(runCodesign, d.one)
	if err == nil && original.check() == nil {
		d.t.Log("the original program already carries the runtime, so the install kept its signature")
		return
	}
	if err == nil && original.cdhash == d.record().CDHash {
		d.t.Fatal("the original program lacks the runtime and the installed copy has the same code directory hash: it was not re-signed")
	}
}

func (d *ciDoctor) requireOnly(id, result string) {
	d.t.Helper()
	d.requireResults(map[string]string{id: result})
}

func (d *ciDoctor) requireResults(causes map[string]string) {
	d.t.Helper()
	const server = "https://example.invalid"
	var out bytes.Buffer
	err := doctorOnMac(d.host, server, false, &out)
	checks := d.host.checks(server)
	failed := false
	text := "\n" + out.String()
	if lines := strings.Count(out.String(), "\n"); lines != len(checks) {
		d.t.Errorf("%d lines for %d checks:\n%s", lines, len(checks), out.String())
	}
	for _, check := range checks {
		want, caused := causes[check.id]
		switch {
		case caused && want != "":
		case check.id == "tunnel":
			want = doctorNotCheckedText
		default:
			want = doctorOKResult
		}
		note := ""
		switch want {
		case doctorFailedResult:
			note, failed = check.fix, true
		case doctorDisabledResult, doctorNotCheckedText:
			note = check.hint
		}
		line := want + " " + check.id + ": " + check.what
		if note != "" {
			line += "; " + note
		}
		if count := strings.Count(text, "\n"+line+"\n"); count != 1 {
			d.t.Errorf("the line %q is in the report %d times, want once (the causes %v):\n%s", line, count, causes, out.String())
		}
	}
	if (err != nil) != failed {
		d.t.Errorf("the doctor returned %v for failed=%v", err, failed)
	}
	d.requireClean(out.String())
}

func (d *ciDoctor) requireClean(output string) {
	d.t.Helper()
	for _, secret := range []string{d.paths.nodeDir, d.paths.account, d.paths.label, d.login, d.person.Home, d.paths.log, "/"} {
		if strings.Contains(output, secret) {
			d.t.Fatalf("the output holds %q:\n%s", secret, output)
		}
	}
}

func TestPrivilegedDoctorPassesEveryCheckOnAGoodInstall(t *testing.T) {
	d := newCIDoctor(t)
	d.giveGateACredential()
	d.requireOnly("", "")
	var out bytes.Buffer
	if err := doctorOnMac(d.host, "https://example.invalid", false, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	d.requireClean(out.String())
}

func TestPrivilegedDoctorFailsWithItsOneFixedLineWhenItsCauseIsMade(t *testing.T) {
	d := newCIDoctor(t)
	d.giveGateACredential()
	d.requireOnly("", "")

	t.Run("a changed plist", func(t *testing.T) {
		original := d.paths.daemonPlistBytes()
		if err := os.WriteFile(d.paths.daemonPlist, append(append([]byte{}, original...), '\n'), 0644); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.WriteFile(d.paths.daemonPlist, original, 0644) }()
		d.requireResults(map[string]string{
			"records": doctorFailedResult, "service": doctorNotCheckedText, "unit": doctorNotCheckedText, "program": doctorNotCheckedText,
			"accounts": doctorNotCheckedText, "gate-state": doctorNotCheckedText, "session": doctorNotCheckedText,
		})
	})
	t.Run("a quarantined copy", func(t *testing.T) {
		if err := unix.Setxattr(d.paths.program, doctorQuarantine, []byte("0083;00000000;taskto-ci;"), 0); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = unix.Removexattr(d.paths.program, doctorQuarantine) }()
		d.requireOnly("program", doctorFailedResult)
	})
	t.Run("an account in a group", func(t *testing.T) {
		if out, err := exec.Command(doctorDseditgroup, "-o", "edit", "-a", d.paths.account, "-t", "user", "admin").CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		defer func() {
			_ = exec.Command(doctorDseditgroup, "-o", "edit", "-d", d.paths.account, "-t", "user", "admin").Run()
		}()
		d.requireOnly("accounts", doctorFailedResult)
	})
	t.Run("a sudo rule", func(t *testing.T) {
		rule := "/private/etc/sudoers.d/" + d.paths.label
		if err := os.WriteFile(rule, []byte(d.paths.account+" ALL=(ALL) NOPASSWD: ALL\n"), 0440); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Remove(rule) }()
		d.requireOnly("accounts", doctorFailedResult)
	})
	t.Run("the Time Machine exclusion removed", func(t *testing.T) {
		if err := unix.Removexattr(d.paths.state, backupExclusionAttribute); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if fd, err := unix.Open(d.paths.state, unix.O_RDONLY|unix.O_DIRECTORY, 0); err == nil {
				_ = excludeFromBackup(fd)
				_ = unix.Close(fd)
			}
		}()
		d.requireOnly("gate-state", doctorFailedResult)
	})
	t.Run("Background Items disabled in a fake print-disabled", func(t *testing.T) {
		d.disabled = "disabled services = {\n\t\"" + d.paths.label + "\" => disabled\n}\n"
		defer func() { d.disabled = "" }()
		d.requireResults(map[string]string{"service": doctorDisabledResult, "session": doctorDisabledResult, "background-items": doctorDisabledResult})
	})
	t.Run("another job running the program", func(t *testing.T) {
		stray := exec.Command(d.paths.program, "node", "run")
		if err := stray.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			_ = stray.Process.Kill()
			_ = stray.Wait()
		}()
		own := d.host.own
		d.host.own = func() int { return 1 << 30 }
		defer func() { d.host.own = own }()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if d.results()["unit"] == doctorFailedResult {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		d.requireOnly("unit", doctorFailedResult)
	})
	t.Run("a session plist where launchd loads it for everyone", func(t *testing.T) {
		stray := filepath.Join(doctorLaunchAgents, d.paths.sessionLabel()+".plist")
		if err := os.WriteFile(stray, d.paths.sessionPlistBytes(), 0644); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Remove(stray) }()
		d.requireOnly("unit", doctorFailedResult)
	})
	t.Run("the node stopped in the person's session", func(t *testing.T) {
		d.stopSupervisor()
		d.requireNoJob(d.ciDaemon.host.sessionTarget(d.person.UID))
		defer d.startSupervisor()
		d.requireOnly("session", doctorFailedResult)
	})
	t.Run("the daemon stopped", func(t *testing.T) {
		if _, err := runLaunchctl("bootout", "system/"+d.paths.label); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := runLaunchctl("bootstrap", systemDomain, d.paths.daemonPlist); err != nil {
				t.Error(err)
			}
			if err := d.ciDaemon.host.awaitProgram("system/"+d.paths.label, d.record().CDHash); err != nil {
				t.Error(err)
			}
		}()
		d.requireOnly("service", doctorFailedResult)
	})
	t.Run("an access list on the log", func(t *testing.T) {
		if out, err := exec.Command("/bin/chmod", "+a", "everyone allow read", d.paths.log).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		defer func() { _ = exec.Command("/bin/chmod", "-N", d.paths.log).Run() }()
		d.requireOnly("log", doctorFailedResult)
	})
	t.Run("an access list on the credential", func(t *testing.T) {
		credential := filepath.Join(d.paths.state, gateCredentialName)
		if out, err := exec.Command("/bin/chmod", "+a", "everyone allow read", credential).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		defer func() { _ = exec.Command("/bin/chmod", "-N", credential).Run() }()
		d.requireOnly("gate-state", doctorFailedResult)
	})
	t.Run("a job file of the person that runs the program", func(t *testing.T) {
		stray := filepath.Join(d.person.Home, "Library", "LaunchAgents", d.paths.label+".stray.plist")
		if err := os.MkdirAll(filepath.Dir(stray), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stray, jobPlist(argumentsKey(d.paths.program, "node", "run")), 0644); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Remove(stray) }()
		d.requireOnly("unit", doctorFailedResult)
	})
	t.Run("a daemon plist with the same bytes and mode and a write entry", func(t *testing.T) {
		if out, err := exec.Command("/bin/chmod", "+a", "everyone allow write", d.paths.daemonPlist).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		defer func() { _ = exec.Command("/bin/chmod", "-N", d.paths.daemonPlist).Run() }()
		d.requireOnly("unit", doctorFailedResult)
	})
	t.Run("a session plist with the same bytes and mode and a write entry", func(t *testing.T) {
		if out, err := exec.Command("/bin/chmod", "+a", "everyone allow write", d.paths.sessionPlist).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		defer func() { _ = exec.Command("/bin/chmod", "-N", d.paths.sessionPlist).Run() }()
		d.requireOnly("unit", doctorFailedResult)
	})
	t.Run("a setuid program", func(t *testing.T) {
		if err := os.Chmod(d.paths.program, os.ModeSetuid|0755); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(d.paths.program, 0755) }()
		d.requireResults(map[string]string{"program": doctorFailedResult, "service": doctorFailedResult})
	})
	t.Run("a log that others can read", func(t *testing.T) {
		if err := os.Chmod(d.paths.log, 0644); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(d.paths.log, 0600) }()
		d.requireOnly("log", doctorFailedResult)
	})

	d.requireOnly("", "")
	var out bytes.Buffer
	d.host.sip = func() error { return errors.New("off") }
	if err := doctorOnMac(d.host, "https://example.invalid", false, &out); !errors.Is(err, errDoctorFailed) {
		t.Fatalf("%v", err)
	}
	if !strings.Contains(out.String(), "failed sip: ") {
		t.Fatal(out.String())
	}
	d.requireClean(out.String())
}
