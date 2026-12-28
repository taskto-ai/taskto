//go:build linux || darwin

package nodes

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/nodereport"
)

func newDoctor(t *testing.T, f *serviceFixture, kit serviceKit) userDoctorHost {
	t.Helper()
	installedFixture(t, f, kit)
	kit.tool.reply = kit.healthy
	return userDoctorHost{
		userServiceHost: f.host,
		uid:             os.Getuid(),
		reach:           func(string) error { return nil },
		now:             time.Now,
		clis:            func() int { return 1 },
		chrome:          func() error { return nil },
		display:         func() error { return nil },
		awake:           func() bool { return true },
		acl:             func() error { return nil },
	}
}

func doctorLines(t *testing.T, h userDoctorHost, server string) (map[string]string, error) {
	t.Helper()
	var out bytes.Buffer
	err := userDoctorOn(h, server, false, &out)
	lines := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		status, rest, _ := strings.Cut(line, " ")
		id, _, _ := strings.Cut(rest, ":")
		lines[id] = status
	}
	return lines, err
}

func TestDoctorSaysOkForAHealthyUserInstallAndExitsClean(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		h := newDoctor(t, f, kit)
		lines, err := doctorLines(t, h, "https://taskto.example")
		if err != nil {
			t.Fatalf("%v %v", err, lines)
		}
		for id, status := range lines {
			if status != "ok" && (id != "update" || status != "not-checked") {
				t.Errorf("%s: %s", id, status)
			}
		}
		for _, id := range []string{"kind", "privileges", "program", "service", "state", "credential", "tunnel", "server"} {
			if lines[id] != "ok" {
				t.Errorf("%s is %q", id, lines[id])
			}
		}
	})
}

func TestDoctorLinesHoldNoPathNameAddressOrTextFromAFile(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		h := newDoctor(t, f, kit)
		if err := os.WriteFile(h.statePath()+"/"+gateStatusName, []byte(`{"server":"https://secret.example","tunnel":"connected","written":"`+time.Now().UTC().Format(time.RFC3339)+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		_ = userDoctorOn(h, "", false, &out)
		for _, leaked := range []string{h.home, "secret.example", testCredential(), "person"} {
			if strings.Contains(out.String(), leaked) {
				t.Errorf("the output holds %q:\n%s", leaked, out.String())
			}
		}
	})
}

func TestDoctorPrintsOneFixedLinePerCheckWithAClosedStatus(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		h := newDoctor(t, f, kit)
		var out bytes.Buffer
		_ = userDoctorOn(h, "", false, &out)
		var ids []string
		for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			status, rest, _ := strings.Cut(line, " ")
			if status != "ok" && status != "failed" && status != "not-checked" {
				t.Errorf("status %q in %q", status, line)
			}
			id, _, _ := strings.Cut(rest, ":")
			ids = append(ids, id)
		}
		want := "kind privileges program service linger state credential tunnel clis chrome display awake update terminal model server"
		if strings.Join(ids, " ") != want {
			t.Fatalf("checks: %v", ids)
		}
	})
}

func TestDoctorJSONHasTheChecksAndTheTunnelStatus(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		h := newDoctor(t, f, kit)
		var out bytes.Buffer
		if err := userDoctorOn(h, "", true, &out); err != nil {
			t.Fatal(err)
		}
		var report nodereport.Doctor
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || !report.OK || len(report.Checks) != 16 {
			t.Fatalf("%v %+v", err, report)
		}
		if report.Status.State != string(StatusCurrent) || report.Status.Tunnel != string(TunnelConnected) {
			t.Fatalf("status: %+v", report.Status)
		}
	})
}

func TestDoctorFailsForEachCauseAndNamesTheCheck(t *testing.T) {
	type cause struct {
		check  string
		want   string
		change func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit)
	}
	causes := map[string]cause{
		"a protected install": {"kind", "failed", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			if err := os.WriteFile(h.marker, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		"privileges": {"privileges", "failed", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			h.privileges = func() error { return errors.New("sudo") }
		}},
		"no program": {"program", "failed", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			if err := os.Remove(h.programPath()); err != nil {
				t.Fatal(err)
			}
		}},
		"a program others can write": {"program", "failed", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			if err := os.Chmod(h.programPath(), 0o722); err != nil {
				t.Fatal(err)
			}
		}},
		"a program that is a link": {"program", "failed", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			if err := os.Remove(h.programPath()); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(f.program, h.programPath()); err != nil {
				t.Fatal(err)
			}
		}},
		"a changed service file": {"service", "failed", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			dir, err := h.openSteps(h.backend.unitSteps(), false)
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()
			if err := os.WriteFile(filepath.Join(dir.Name(), h.backend.unitName()), []byte("[Service]\nEnvironment=X=1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		"a service that is not running": {"service", "failed", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			kit.tool.reply = func(call string) (string, error) {
				if strings.Contains(call, "is-active") || strings.HasPrefix(call, "launchctl print gui/501/") {
					return "inactive\n", errors.New("exit 3")
				}
				return kit.healthy(call)
			}
		}},
		"a bad state directory": {"state", "failed", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			if err := os.Chmod(h.statePath(), 0o750); err != nil {
				t.Fatal(err)
			}
		}},
		"a credential with another mode": {"credential", "failed", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			if err := os.Chmod(filepath.Join(h.statePath(), gateCredentialName), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		"a credential that is a link": {"credential", "failed", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			path := filepath.Join(h.statePath(), gateCredentialName)
			if err := os.Rename(path, path+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path+".real", path); err != nil {
				t.Fatal(err)
			}
		}},
		"a status file with another mode": {"tunnel", "failed", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			if err := os.Chmod(filepath.Join(h.statePath(), gateStatusName), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		"a revoked tunnel": {"tunnel", "failed", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			writeStatus(t, h, TunnelRevoked, time.Now())
		}},
		"a server that does not answer": {"server", "failed", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			h.reach = func(string) error { return errDoctorServer }
		}},
		"no credential": {"credential", "not-checked", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			if err := os.Remove(filepath.Join(h.statePath(), gateCredentialName)); err != nil {
				t.Fatal(err)
			}
		}},
		"a stale status": {"tunnel", "not-checked", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			writeStatus(t, h, TunnelConnected, time.Now().Add(-time.Hour))
		}},
		"a tunnel that is retrying": {"tunnel", "not-checked", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			writeStatus(t, h, TunnelRetrying, time.Now())
		}},
		"a computer that waits to be accepted": {"tunnel", "not-checked", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			writeStatus(t, h, TunnelNoWorkspaces, time.Now())
		}},
		"no CLI": {"clis", "not-checked", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			h.clis = func() int { return 0 }
		}},
		"no Chrome": {"chrome", "not-checked", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			h.chrome = func() error { return errors.New("none") }
		}},
		"no display": {"display", "not-checked", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			h.display = func() error { return errors.New("none") }
		}},
		"no keep-awake tool": {"awake", "not-checked", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			h.awake = func() bool { return false }
		}},
		"no service file": {"service", "not-checked", func(t *testing.T, h *userDoctorHost, f *serviceFixture, kit serviceKit) {
			if err := h.removeUnit(); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for name, c := range causes {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
				h := newDoctor(t, f, kit)
				c.change(t, &h, f, kit)
				lines, err := doctorLines(t, h, "https://taskto.example")
				if lines[c.check] != c.want {
					t.Fatalf("%s is %q, want %q (%v)", c.check, lines[c.check], c.want, lines)
				}
				if (c.want == "failed") != (err != nil) {
					t.Fatalf("the exit error is %v for %q", err, c.want)
				}
				for id, status := range lines {
					if id != c.check && status == "failed" {
						t.Errorf("%s also failed", id)
					}
				}
			})
		})
	}
}

func writeStatus(t *testing.T, h *userDoctorHost, tunnel TunnelCode, written time.Time) {
	t.Helper()
	dir := mustOpen(t, h.statePath())
	if err := writeGateStatus(dir, GateStatus{Server: "https://taskto.example", Tunnel: tunnel, Written: written}); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorReportsASwitchedOffLaunchAgentAsDisabledByYouNotFailed(t *testing.T) {
	f, kit := newServiceFixture(t, launchdKit)
	h := newDoctor(t, f, kit)
	kit.tool.reply = func(call string) (string, error) {
		if call == "launchctl print-disabled gui/501" {
			return "\"ai.taskto.node\" => disabled\n", nil
		}
		return "", errors.New("not loaded")
	}
	var out bytes.Buffer
	if err := userDoctorOn(h, "", false, &out); err != nil {
		t.Fatalf("a switched-off agent failed the doctor: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "not-checked service:") || !strings.Contains(out.String(), "disabled by you") {
		t.Fatalf("%s", out.String())
	}
}

func TestDoctorReportsLingerOffAsAWarningAndNotAFailure(t *testing.T) {
	f, kit := newServiceFixture(t, func(t *testing.T, home string) serviceKit { return systemdKit(t, home, false) })
	h := newDoctor(t, f, kit)
	var out bytes.Buffer
	if err := userDoctorOn(h, "", false, &out); err != nil {
		t.Fatalf("linger off failed the doctor: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "not-checked linger:") || !strings.Contains(out.String(), "linger off") {
		t.Fatalf("%s", out.String())
	}
}

func TestDoctorReportsAnEffectiveDropInEvenATypeWideOneAsAFailureOfTheService(t *testing.T) {
	f, kit := newServiceFixture(t, func(t *testing.T, home string) serviceKit { return systemdKit(t, home, true) })
	h := newDoctor(t, f, kit)
	kit.tool.reply = func(call string) (string, error) {
		if call == "systemctl --user show -p DropInPaths --value taskto-node" {
			return "/home/person/.config/systemd/user/service.d/override.conf\n", nil
		}
		return kit.healthy(call)
	}
	lines, err := doctorLines(t, h, "")
	if lines["service"] != "failed" || err == nil {
		t.Fatalf("%v %v", lines, err)
	}
}

func TestDoctorJSONCarriesNoServerAddress(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		h := newDoctor(t, f, kit)
		writeStatus(t, &h, TunnelConnected, time.Now())
		var out bytes.Buffer
		if err := userDoctorOn(h, "", true, &out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "taskto.example") || strings.Contains(out.String(), `"server":"`) {
			t.Fatalf("the JSON holds the address: %s", out.String())
		}
	})
}

func TestDoctorDoesNotBlockOnAFifoOrTrustALinkAsTheServiceFile(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		h := newDoctor(t, f, kit)
		dir, err := h.openSteps(h.backend.unitSteps(), false)
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		path := filepath.Join(dir.Name(), h.backend.unitName())
		real := path + ".real"
		if err := os.Rename(path, real); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, path); err != nil {
			t.Fatal(err)
		}
		if lines, _ := doctorLines(t, h, ""); lines["service"] != "failed" {
			t.Fatalf("a link was accepted: %v", lines)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := unix.Mkfifo(path, 0o644); err != nil {
			t.Fatal(err)
		}
		done := make(chan map[string]string, 1)
		go func() { lines, _ := doctorLines(t, h, ""); done <- lines }()
		select {
		case lines := <-done:
			if lines["service"] != "failed" {
				t.Fatalf("a FIFO was accepted: %v", lines)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("doctor blocked on a FIFO")
		}
	})
}

func TestDoctorFailsTheStateAndCredentialWhenTheNodeWouldRefuseTheAccessList(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		h := newDoctor(t, f, kit)
		h.acl = func() error { return errSharedACL }
		lines, err := doctorLines(t, h, "")
		if lines["state"] != "failed" || lines["credential"] != "failed" || err == nil {
			t.Fatalf("%v %v", lines, err)
		}
	})
}

func TestDoctorChangesNothingOnTheComputer(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		h := newDoctor(t, f, kit)
		before := listTree(t, f.home)
		kit.tool.calls = nil
		_ = userDoctorOn(h, "", false, &bytes.Buffer{})
		if after := listTree(t, f.home); strings.Join(before, "\n") != strings.Join(after, "\n") {
			t.Fatalf("doctor changed files:\n%v\n%v", before, after)
		}
		for _, call := range kit.tool.calls {
			if !strings.HasPrefix(call, "systemctl --user is-enabled ") && !strings.HasPrefix(call, "systemctl --user is-active ") && !strings.HasPrefix(call, "systemctl --user show ") && !strings.HasPrefix(call, "launchctl print") {
				t.Errorf("doctor ran %s", call)
			}
		}
	})
}

func TestDoctorWithNoInstallSaysTheAppRunsTheNode(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		h := newDoctor(t, f, kit)
		if err := errors.Join(os.Remove(h.programPath()), h.removeUnit()); err != nil {
			t.Fatal(err)
		}
		var text, answer bytes.Buffer
		if err := errors.Join(userDoctorOn(h, "", false, &text), userDoctorOn(h, "", true, &answer)); err != nil {
			t.Fatalf("%v\n%s", err, text.String())
		}
		report, err := nodereport.Read[nodereport.Doctor](answer.String())
		if err != nil || !report.OK {
			t.Fatalf("%+v %v", report, err)
		}
		said := 0
		for _, check := range report.Checks {
			if check.Code == "program" || check.Code == "service" {
				said++
				if check.Result != "not-checked" || check.Note != userDoctorAbsent || !strings.Contains(text.String(), "not-checked "+check.Code+": "+check.What+"; "+userDoctorAbsent+"\n") {
					t.Errorf("%+v\n%s", check, text.String())
				}
			}
		}
		if said != 2 {
			t.Fatalf("%+v", report.Checks)
		}
	})
}

func TestDoctorFailsForAProgramItCannotSayIsAbsent(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		h := newDoctor(t, f, kit)
		if err := errors.Join(os.Remove(h.programPath()), h.removeUnit()); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Dir(h.programPath())
		if err := errors.Join(os.Remove(dir), os.Symlink(t.TempDir(), dir)); err != nil {
			t.Fatal(err)
		}
		if lines, err := doctorLines(t, h, ""); err == nil || lines["program"] != "failed" {
			t.Fatalf("a program directory that is a link: %v %v", lines, err)
		}
	})
}

func TestDoctorOnAnEmptyAccountFailsWithoutCreatingAnything(t *testing.T) {
	other, err := os.MkdirTemp("/tmp", "ud")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(other)
	h := userDoctorHost{
		userServiceHost: userServiceHost{privileges: func() error { return nil }, marker: filepath.Join(other, "none"), home: other, backend: systemdBackend{tool: (&fakeTool{}).run, lingerFile: filepath.Join(other, "l"), hasSystemd: func() bool { return true }}},
		uid:             os.Getuid(), reach: func(string) error { return nil }, now: time.Now,
		acl: func() error { return nil }, clis: func() int { return 0 }, chrome: func() error { return errors.New("x") }, display: func() error { return errors.New("x") }, awake: func() bool { return false },
	}
	lines, err := doctorLines(t, h, "")
	if err == nil || lines["program"] != "not-checked" || lines["service"] != "not-checked" || lines["state"] != "failed" || lines["credential"] != "not-checked" {
		t.Fatalf("%v %v", lines, err)
	}
	if entries, _ := os.ReadDir(other); len(entries) != 0 {
		t.Fatalf("doctor made %v", entries)
	}
}

func listTree(t *testing.T, root string) []string {
	t.Helper()
	var all []string
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil {
			all = append(all, path+" "+info.Mode().String()+" "+info.ModTime().String())
		}
		return nil
	})
	return all
}
