package nodes

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

var doctorRecorded = supervisorMetadata{GateUID: 990, GateGID: 990, NodeUID: 1000, NodeGID: 1000, NodeHome: "/home/person"}

type doctorFake struct {
	host        doctorHost
	calls       []string
	fail        map[string]error
	root        bool
	statusState StatusState
}

func newDoctorFake() *doctorFake {
	f := &doctorFake{fail: map[string]error{}, root: true, statusState: StatusCurrent}
	call := func(name string) error {
		f.calls = append(f.calls, name)
		return f.fail[name]
	}
	f.host = doctorHost{
		nodeHost: nodeHost{
			root:    func() bool { return f.root },
			systemd: func() bool { return call("systemd") == nil },
			kernel:  func() error { return call("kernel") },
			policy:  func() error { return call("handoff") },
			accounts: func() (map[string]installerAccount, error) {
				return map[string]installerAccount{
					"person":             {uid: 1000, gid: 1000, home: "/home/person"},
					installerGateAccount: {uid: 990, gid: 990, home: "/nonexistent"},
				}, nil
			},
			tool: func(name string, args ...string) error { return call(args[0]) },
		},
		uid:               func() int { return 1000 },
		initIsSystemd:     func() bool { return call("init") == nil },
		supervisorReplies: func() bool { return call("supervisor") == nil },
		program:           func() error { return call("program") },
		unit:              func() error { return call("unit") },
		records:           func() (supervisorMetadata, error) { return doctorRecorded, call("records") },
		stateDir:          func(supervisorMetadata) error { return call("state") },
		credential:        func(supervisorMetadata) error { return call("credential") },
		reach:             func(string) error { return call("server") },
		status: func(supervisorMetadata) (GateStatus, StatusState) {
			_ = call("status")
			return GateStatus{Server: "https://taskto.example", Tunnel: TunnelConnected, Written: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}, f.statusState
		},
	}
	return f
}

func (f *doctorFake) run(server string) (string, error) {
	var out strings.Builder
	err := doctorOn(f.host, server, &out)
	return out.String(), err
}

const allOKAsRoot = `ok systemd: systemd runs on this computer
ok kernel: the kernel is Linux 5.11 or later
ok handoff: the protected handoff policy is on (Yama ptrace_scope of 1 or more)
ok program: the installed program is root's, unchangeable by others and this program
ok unit: the service file is the one this version writes, with no drop-in
ok account: the gate account exists, is not root and is not this account
ok service: the service is enabled and running
ok records: the recorded accounts match the accounts now
ok state: the gate's state directory is the gate account's and private
ok credential: the gate holds a credential
ok supervisor: the supervisor answers on its control socket
ok server: the server answers through the egress rules
not-checked tunnel: the last tunnel state; the gate keeps none that doctor can read: see journalctl -u taskto-node
`

func TestDoctorSaysOkForEveryCheckAndSucceeds(t *testing.T) {
	f := newDoctorFake()
	out, err := f.run("https://taskto.example")
	if err != nil || out != allOKAsRoot {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestDoctorWithoutAServerAddressDoesNotProbeAndSaysSo(t *testing.T) {
	f := newDoctorFake()
	out, err := f.run("")
	want := strings.Replace(allOKAsRoot, "ok server: the server answers through the egress rules\n", "not-checked server: the server answers through the egress rules; pass --server <url> to check\n", 1)
	if err != nil || out != want {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, call := range f.calls {
		if call == "server" {
			t.Fatal("probed with no address")
		}
	}
}

func TestDoctorNamesEachFailureWithItsFixAndExitsWithAnError(t *testing.T) {
	for _, row := range []struct{ id, want string }{
		{"systemd", "failed systemd: systemd runs on this computer; this computer needs systemd"},
		{"kernel", "failed kernel: the kernel is Linux 5.11 or later; this needs Linux 5.11 or later"},
		{"handoff", "failed handoff: the protected handoff policy is on (Yama ptrace_scope of 1 or more); set kernel.yama.ptrace_scope to 1 or more"},
		{"init", "failed systemd: systemd runs on this computer; this computer needs systemd"},
		{"program", "failed program: the installed program is root's, unchangeable by others and this program; " + doctorInstall},
		{"unit", "failed unit: the service file is the one this version writes, with no drop-in; remove the taskto-node.service.d directory from systemd's unit directories if there is one, then " + doctorInstall},
		{"records", "failed records: the recorded accounts match the accounts now; " + doctorInstall},
		{"state", "failed state: the gate's state directory is the gate account's and private; " + doctorInstall},
		{"credential", "failed credential: the gate holds a credential; pair this computer with sudo taskto node pair"},
		{"supervisor", "failed supervisor: the supervisor answers on its control socket; the service is not running: see journalctl -u taskto-node"},
		{"server", "failed server: the server answers through the egress rules; check the address and this computer's network"},
	} {
		id, want := row.id, row.want
		f := newDoctorFake()
		f.fail[id] = errors.New("injected SECRETVALUE /home/person 1000 https://taskto.example")
		out, err := f.run("https://taskto.example")
		if !errors.Is(err, errDoctorFailed) || !strings.Contains(out, want+"\n") || strings.Count(out, "failed ") != 1 {
			t.Errorf("%s: %v\n%s", id, err, out)
		}
		for _, leak := range []string{"SECRETVALUE", "/home/person", "1000", "taskto.example"} {
			if strings.Contains(out, leak) {
				t.Errorf("%s: the output carries %q", id, leak)
			}
		}
	}
}

func TestDoctorSaysTheServiceAndTheAccountFailedWhenSystemctlOrThePasswdSay(t *testing.T) {
	f := newDoctorFake()
	f.fail["is-enabled"] = errors.New("disabled")
	if out, err := f.run(""); err == nil || !strings.Contains(out, "failed service: the service is enabled and running; run sudo systemctl enable --now taskto-node, or see journalctl -u taskto-node\n") {
		t.Fatalf("%v\n%s", err, out)
	}
	f = newDoctorFake()
	f.fail["is-active"] = errors.New("inactive")
	if _, err := f.run(""); err == nil {
		t.Fatal("an enabled but stopped service passed")
	}
}

func TestDoctorRefusesAGateAccountThatIsRootOrThePersonOrMissingOrUnreadable(t *testing.T) {
	for name, accounts := range map[string]func() (map[string]installerAccount, error){
		"missing": func() (map[string]installerAccount, error) { return map[string]installerAccount{}, nil },
		"root": func() (map[string]installerAccount, error) {
			return map[string]installerAccount{installerGateAccount: {uid: 0, gid: 0}}, nil
		},
		"root user": func() (map[string]installerAccount, error) {
			return map[string]installerAccount{installerGateAccount: {uid: 0, gid: 990}}, nil
		},
		"root group": func() (map[string]installerAccount, error) {
			return map[string]installerAccount{installerGateAccount: {uid: 990, gid: 0}}, nil
		},
		"the person": func() (map[string]installerAccount, error) {
			return map[string]installerAccount{installerGateAccount: {uid: 1000, gid: 990}}, nil
		},
		"unreadable": func() (map[string]installerAccount, error) {
			return map[string]installerAccount{installerGateAccount: {uid: 990, gid: 990}}, errors.New("no passwd")
		},
	} {
		f := newDoctorFake()
		f.host.accounts = accounts
		if out, err := f.run(""); err == nil || !strings.Contains(out, "failed account:") {
			t.Errorf("%s passed: %v\n%s", name, err, out)
		}
	}
}

func TestDoctorChecksOnlyWhatARootRunCanAndNeverReportsTheRestOk(t *testing.T) {
	f := newDoctorFake()
	f.root = false
	out, err := f.run("")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, id := range []string{"records", "state", "credential", "supervisor"} {
		if !strings.Contains(out, "needs-root "+id+": ") || !strings.Contains(out, "; run with sudo to check\n") || strings.Contains(out, "ok "+id+":") {
			t.Errorf("%s:\n%s", id, out)
		}
	}
	for _, call := range f.calls {
		if call == "records" || call == "state" || call == "credential" || call == "supervisor" {
			t.Errorf("a root-only check ran without root: %s", call)
		}
	}
}

func TestDoctorFailsWhileUnpairedEvenIfNothingElseIsWrong(t *testing.T) {
	f := newDoctorFake()
	f.fail["credential"] = errDoctorState
	if _, err := f.run(""); !errors.Is(err, errDoctorFailed) {
		t.Fatalf("%v", err)
	}
}

func TestDoctorChecksTheGateStateOnlyAfterTheRecordedAccountsAreUsable(t *testing.T) {
	f := newDoctorFake()
	f.fail["records"] = errors.New("bad")
	out, err := f.run("")
	if err == nil || !strings.Contains(out, "not-checked state: the gate's state directory is the gate account's and private; fix the recorded accounts first\n") || !strings.Contains(out, "not-checked credential: ") {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, call := range f.calls {
		if call == "state" || call == "credential" {
			t.Fatalf("%s ran on unusable records", call)
		}
	}
}

func TestDoctorDoesNotTrustRecordsThatDoNotMatchThePasswdNow(t *testing.T) {
	f := newDoctorFake()
	f.host.accounts = func() (map[string]installerAccount, error) {
		return map[string]installerAccount{
			"person":             {uid: 1000, gid: 1000, home: "/home/person"},
			installerGateAccount: {uid: 991, gid: 990, home: "/nonexistent"},
		}, nil
	}
	out, err := f.run("")
	if !errors.Is(err, errDoctorFailed) || !strings.Contains(out, "failed records: ") || !strings.Contains(out, "not-checked state: ") || !strings.Contains(out, "not-checked credential: ") {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, call := range f.calls {
		if call == "state" || call == "credential" {
			t.Fatalf("%s ran on records that do not match", call)
		}
	}
}

func TestDoctorChangesNothingItCannotRead(t *testing.T) {
	f := newDoctorFake()
	var tools []string
	f.host.tool = func(name string, args ...string) error {
		tools = append(tools, name+" "+args[0])
		return nil
	}
	if _, err := f.run("https://taskto.example"); err != nil {
		t.Fatal(err)
	}
	for _, line := range tools {
		if line != "systemctl is-enabled" && line != "systemctl is-active" {
			t.Errorf("a command that is not a query ran: %s", line)
		}
	}
}

func TestTheRecordedAccountsMustMatchThePasswdNow(t *testing.T) {
	good := newDoctorFake().host
	if err := good.recordsMatch(doctorRecorded); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*supervisorMetadata){
		"gate uid":  func(m *supervisorMetadata) { m.GateUID++ },
		"gate gid":  func(m *supervisorMetadata) { m.GateGID++ },
		"node uid":  func(m *supervisorMetadata) { m.NodeUID++ },
		"node gid":  func(m *supervisorMetadata) { m.NodeGID++ },
		"node home": func(m *supervisorMetadata) { m.NodeHome = "/home/other" },
	} {
		m := doctorRecorded
		change(&m)
		if err := good.recordsMatch(m); !errors.Is(err, errDoctorRecords) {
			t.Errorf("%s: %v", name, err)
		}
	}
	unrecorded := supervisorMetadata{NodeUID: doctorRecorded.NodeUID, NodeGID: doctorRecorded.NodeGID, NodeHome: doctorRecorded.NodeHome}
	empty := newDoctorFake().host
	empty.accounts = func() (map[string]installerAccount, error) {
		return map[string]installerAccount{"person": {uid: 1000, gid: 1000, home: "/home/person"}}, nil
	}
	if err := empty.recordsMatch(unrecorded); !errors.Is(err, errDoctorRecords) {
		t.Errorf("a missing gate account matched a record of zeros: %v", err)
	}
}

func chown(t *testing.T, path string, uid, gid uint32) {
	t.Helper()
	if err := unix.Lchown(path, int(uid), int(gid)); err != nil {
		t.Skipf("cannot chown: %v", err)
	}
}

func TestTheGateStateEntryMustBeTheGateAccountsAndPrivate(t *testing.T) {
	dir := t.TempDir()
	var own unix.Stat_t
	if err := unix.Stat(dir, &own); err != nil {
		t.Fatal(err)
	}
	me, gid := own.Uid, own.Gid
	m := supervisorMetadata{GateUID: me, GateGID: gid}
	dirKind, fileKind := uint32(unix.S_IFDIR), uint32(unix.S_IFREG)
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	check := func(path string, mm supervisorMetadata, kind, mode uint32) error {
		return checkGateStateEntryWith(path, mm, kind, mode, func(string) error { return nil })
	}
	if err := check(state, m, dirKind, 0700); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"another owner": check(state, supervisorMetadata{GateUID: me + 1, GateGID: gid}, dirKind, 0700),
		"another group": check(state, supervisorMetadata{GateUID: me, GateGID: gid + 1}, dirKind, 0700),
		"missing":       check(filepath.Join(dir, "absent"), m, dirKind, 0700),
		"a file":        check(filepath.Join(dir, "plain"), m, dirKind, 0700),
	} {
		if name == "a file" {
			if werr := os.WriteFile(filepath.Join(dir, "plain"), []byte("x"), 0600); werr != nil {
				t.Fatal(werr)
			}
			err = check(filepath.Join(dir, "plain"), m, dirKind, 0700)
		}
		if !errors.Is(err, errDoctorState) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := os.Chmod(state, 0750); err != nil {
		t.Fatal(err)
	}
	if err := check(state, m, dirKind, 0700); !errors.Is(err, errDoctorState) {
		t.Errorf("a group-readable directory: %v", err)
	}
	if err := check(state, m, fileKind, 0700); !errors.Is(err, errDoctorState) {
		t.Errorf("a directory where a file is wanted: %v", err)
	}
	refused := errors.New("ancestors refused")
	if err := checkGateStateEntryWith(state, m, dirKind, 0700, func(string) error { return refused }); !errors.Is(err, refused) {
		t.Errorf("the directories above are not checked: %v", err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(state, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(state, 0700); err != nil {
		t.Fatal(err)
	}
	if err := check(link, m, dirKind, 0700); !errors.Is(err, errDoctorState) {
		t.Errorf("a link to a good directory: %v", err)
	}
	credential := filepath.Join(state, gateCredentialName)
	if err := os.WriteFile(credential, []byte("not a record at all"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := check(credential, m, fileKind, 0600); err != nil {
		t.Fatalf("a credential's content is never read, so a damaged one is the gate's to refuse: %v", err)
	}
	if err := check(credential, m, dirKind, 0600); !errors.Is(err, errDoctorState) {
		t.Errorf("a file where a directory is wanted: %v", err)
	}
	for name, setup := range map[string]func(){
		"mode":     func() { _ = os.Chmod(credential, 0640) },
		"hardlink": func() { _ = os.Link(credential, filepath.Join(state, "second")) },
		"empty":    func() { _ = os.Truncate(credential, 0) },
		"too big":  func() { _ = os.WriteFile(credential, make([]byte, gateRecordLimit+1), 0600) },
		"link":     func() { _ = os.Remove(credential); _ = os.Symlink("elsewhere", credential) },
	} {
		_ = os.Remove(filepath.Join(state, "second"))
		_ = os.Remove(credential)
		_ = os.WriteFile(credential, []byte("x"), 0600)
		_ = os.Chmod(credential, 0600)
		setup()
		if err := check(credential, m, fileKind, 0600); !errors.Is(err, errDoctorState) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEveryDirectoryAboveAnInstalledPathMustBeRootsAndUnwritableByOthers(t *testing.T) {
	dir := t.TempDir()
	if os.Geteuid() == 0 {
		if err := os.Chmod(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := checkRootDirectories(dir); err != nil {
			t.Fatalf("root's own directory: %v", err)
		}
		if err := os.Chmod(dir, 0775); err != nil {
			t.Fatal(err)
		}
		if err := checkRootDirectories(dir); err == nil {
			t.Fatal("a group-writable directory passed")
		}
		chown(t, dir, 1234, 0)
		if err := os.Chmod(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := checkRootDirectories(dir); err == nil {
			t.Fatal("another owner's directory passed")
		}
		return
	}
	if err := checkRootDirectories(dir); err == nil {
		t.Fatal("a directory of the person's passed as root's")
	}
}

func TestAnInstalledFileMustBeARegularRootFileNobodyElseCanWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if _, err := openRootFileWith(path, func(string) error { return nil }); err == nil {
			t.Fatal("a file of the person's passed as root's")
		}
		return
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	file, err := openRootFileWith(path, func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	for name, setup := range map[string]func(){
		"group writable": func() { _ = os.Chmod(path, 0664) },
		"other writable": func() { _ = os.Chmod(path, 0646) },
		"not root's":     func() { _ = os.Chmod(path, 0644); chown(t, path, 1234, 0) },
		"a link":         func() { _ = os.Remove(path); _ = os.Symlink("/etc/hostname", path) },
		"a directory":    func() { _ = os.Remove(path); _ = os.Mkdir(path, 0755) },
	} {
		_ = os.RemoveAll(path)
		_ = os.WriteFile(path, []byte("x"), 0644)
		_ = os.Chown(path, 0, 0)
		setup()
		if f, err := openRootFileWith(path, func(string) error { return nil }); err == nil {
			_ = f.Close()
			t.Errorf("%s passed", name)
		}
	}
}

func TestTheInstalledProgramMustHaveTheRunningProgramsBytes(t *testing.T) {
	if err := sameContent(strings.NewReader("one"), strings.NewReader("one")); err != nil {
		t.Fatal(err)
	}
	if err := sameContent(strings.NewReader("one"), strings.NewReader("two")); !errors.Is(err, errDoctorProgram) {
		t.Fatalf("%v", err)
	}
	if err := sameContent(strings.NewReader("one"), doctorFailingReader{}); err == nil {
		t.Fatal("an unreadable program passed")
	}
}

type doctorFailingReader struct{}

func (doctorFailingReader) Read([]byte) (int, error) { return 0, errors.New("injected") }

func TestTheInstalledUnitMustBeExactlyTheOneThisVersionWrites(t *testing.T) {
	if err := unitMatches(strings.NewReader(nodeUnit)); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"a confining line":  nodeUnit + "ProtectHome=yes\n",
		"another command":   strings.Replace(nodeUnit, "supervise", "supervise --x", 1),
		"empty":             "",
		"a shorter unit":    nodeUnit[:len(nodeUnit)-1],
		"a different start": strings.Replace(nodeUnit, "ExecStart=/usr/local", "ExecStart=/opt/local", 1),
	} {
		if err := unitMatches(strings.NewReader(text)); !errors.Is(err, errDoctorUnit) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func healthServer(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.URL
}

func TestTheServerProbeAsksOnlyForHealthzAndAcceptsOnlyAnOK(t *testing.T) {
	var paths []string
	var auth atomic.Bool
	url := healthServer(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			auth.Store(true)
		}
		if r.URL.Path != "/healthz" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	if err := probeServer(url); err != nil || len(paths) != 1 || paths[0] != "GET /healthz" || auth.Load() {
		t.Fatalf("%v %v", err, paths)
	}
	if err := probeServer(url + "/"); err != nil || len(paths) != 2 || paths[1] != "GET /healthz" {
		t.Fatalf("a trailing slash: %v %v", err, paths)
	}
	for _, status := range []int{http.StatusNotFound, http.StatusServiceUnavailable, http.StatusNoContent} {
		failing := healthServer(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })
		if err := probeServer(failing); !errors.Is(err, errDoctorServer) {
			t.Errorf("%d: %v", status, err)
		}
	}
}

func TestTheServerProbeDoesNotFollowARedirect(t *testing.T) {
	var followed atomic.Bool
	target := healthServer(t, func(w http.ResponseWriter, r *http.Request) { followed.Store(true) })
	redirect := healthServer(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target, http.StatusFound) })
	if err := probeServer(redirect); !errors.Is(err, errDoctorServer) || followed.Load() {
		t.Fatalf("%v followed %v", err, followed.Load())
	}
}

func TestTheServerProbeUsesTheEgressRulesOfTheGate(t *testing.T) {
	for _, server := range []string{"https://10.255.255.1", "https://192.168.1.1", "https://169.254.169.254"} {
		if err := probeServer(server); !errors.Is(err, errDoctorServer) {
			t.Errorf("%s: %v", server, err)
		}
	}
	var used []string
	restore := [2]*http.Client{pairHTTPSClient, pairLoopbackClient}
	t.Cleanup(func() { pairHTTPSClient, pairLoopbackClient = restore[0], restore[1] })
	pairHTTPSClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		used = append(used, "gate https")
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
	pairLoopbackClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		used = append(used, "gate loopback")
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
	if probeServer("https://taskto.example") != nil || probeServer("http://127.0.0.1:1") != nil || !slices.Equal(used, []string{"gate https", "gate loopback"}) {
		t.Fatalf("the probe does not use the gate's own clients: %v", used)
	}
	pairHTTPSClient, pairLoopbackClient = restore[0], restore[1]
	reached := false
	secure := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		reached = true
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
	loopback := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("loopback client used")
	})}
	if err := probeServerWith(secure, loopback, "https://taskto.example"); err != nil || !reached {
		t.Fatalf("https goes through the public client: %v", err)
	}
	if err := probeServerWith(secure, loopback, "http://127.0.0.1:1"); !errors.Is(err, errDoctorServer) {
		t.Fatalf("http goes through the loopback client: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTheServerProbeRefusesAnAddressTheGateWouldRefuse(t *testing.T) {
	for _, server := range []string{"", "ftp://taskto.example", "http://taskto.example", "https://user@taskto.example", "https://taskto.example/path", "https://taskto.example?x=1", "https://taskto.example#x"} {
		if err := probeServer(server); !errors.Is(err, errPairRequest) {
			t.Errorf("%q: %v", server, err)
		}
	}
}

func TestTheServerAddressIsNeverPrinted(t *testing.T) {
	f := newDoctorFake()
	f.fail["server"] = errors.New("https://private.example answered badly")
	out, _ := f.run("https://private.example")
	if strings.Contains(out, "private.example") {
		t.Fatal(out)
	}
}

func (f *doctorFake) runJSON(server string) (string, error) {
	var out strings.Builder
	err := doctorJSONOn(f.host, server, &out)
	return out.String(), err
}

const allOKJSON = `{"ok":true,"checks":[{"code":"systemd","result":"ok"},{"code":"kernel","result":"ok"},{"code":"handoff","result":"ok"},{"code":"program","result":"ok"},{"code":"unit","result":"ok"},{"code":"account","result":"ok"},{"code":"service","result":"ok"},{"code":"records","result":"ok"},{"code":"state","result":"ok"},{"code":"credential","result":"ok"},{"code":"supervisor","result":"ok"},{"code":"server","result":"ok"},{"code":"tunnel","result":"not-checked"}],"status":{"state":"current","server":"https://taskto.example","tunnel":"connected","written":"2026-01-02T03:04:05Z"}}
`

func TestDoctorJSONHasAStableClosedShape(t *testing.T) {
	f := newDoctorFake()
	out, err := f.runJSON("https://taskto.example")
	if err != nil || out != allOKJSON {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestDoctorJSONNamesTheSameChecksAsTheTextInTheSameOrder(t *testing.T) {
	f := newDoctorFake()
	text, _ := f.run("")
	var want []string
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		want = append(want, strings.SplitN(strings.SplitN(line, ": ", 2)[0], " ", 2)[1])
	}
	out, _ := newDoctorFake().runJSON("")
	var got []string
	for _, part := range strings.Split(out, `{"code":"`)[1:] {
		got = append(got, part[:strings.Index(part, `"`)])
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

func TestDoctorJSONReportsAFailureAndExitsWithAnErrorAndLeaksNothing(t *testing.T) {
	f := newDoctorFake()
	f.fail["credential"] = errors.New("injected SECRETVALUE /home/person 1000 https://taskto.example")
	out, err := f.runJSON("https://taskto.example")
	if !errors.Is(err, errDoctorFailed) || !strings.HasPrefix(out, `{"ok":false,`) || !strings.Contains(out, `{"code":"credential","result":"failed"}`) || strings.Count(out, `"failed"`) != 1 {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, leak := range []string{"SECRETVALUE", "/home/person", "1000", "journalctl", "sudo"} {
		if strings.Contains(out, leak) {
			t.Errorf("the output carries %q", leak)
		}
	}
}

func TestDoctorJSONSaysEachStateOfTheStatus(t *testing.T) {
	for _, row := range []struct {
		state StatusState
		want  string
	}{
		{StatusCurrent, `"status":{"state":"current","server":"https://taskto.example","tunnel":"connected","written":"2026-01-02T03:04:05Z"}`},
		{StatusStale, `"status":{"state":"stale","server":"https://taskto.example","tunnel":"connected","written":"2026-01-02T03:04:05Z"}`},
		{StatusMissing, `"status":{"state":"missing"}`},
		{StatusInvalid, `"status":{"state":"invalid"}`},
	} {
		f := newDoctorFake()
		f.statusState = row.state
		out, err := f.runJSON("")
		if err != nil || !strings.HasSuffix(out, row.want+"}\n") {
			t.Errorf("%s: %v\n%s", row.state, err, out)
		}
	}
}

func TestDoctorJSONKeepsTheEmptyServerOfAnUnpairedGate(t *testing.T) {
	for _, state := range []StatusState{StatusCurrent, StatusStale} {
		f := newDoctorFake()
		f.host.status = func(supervisorMetadata) (GateStatus, StatusState) {
			return GateStatus{Tunnel: TunnelUnpaired, Written: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}, state
		}
		out, err := f.runJSON("")
		want := `"status":{"state":"` + string(state) + `","server":"","tunnel":"unpaired","written":"2026-01-02T03:04:05Z"}}` + "\n"
		if err != nil || !strings.HasSuffix(out, want) {
			t.Errorf("%s: %v\n%s", state, err, out)
		}
	}
}

func TestDoctorJSONNeedsRootForTheStatusAndReadsNothingWithoutIt(t *testing.T) {
	f := newDoctorFake()
	f.root = false
	out, err := f.runJSON("")
	if !strings.Contains(out, `"records","result":"needs-root"`) {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.HasSuffix(out, `"status":{"state":"needs-root"}}`+"\n") || slices.Contains(f.calls, "status") {
		t.Fatalf("%v\n%s", f.calls, out)
	}
}

func TestDoctorJSONDoesNotReadTheStatusWhenTheRecordedAccountsAreNotUsable(t *testing.T) {
	f := newDoctorFake()
	f.fail["records"] = errors.New("bad")
	out, _ := f.runJSON("")
	if !strings.HasSuffix(out, `"status":{"state":"not-checked"}}`+"\n") || slices.Contains(f.calls, "status") {
		t.Fatalf("%v\n%s", f.calls, out)
	}
}

func TestDoctorTextOutputIsTheSameWhateverTheStatusSays(t *testing.T) {
	for _, state := range []StatusState{StatusCurrent, StatusStale, StatusMissing, StatusInvalid} {
		f := newDoctorFake()
		f.statusState = state
		if out, err := f.run("https://taskto.example"); err != nil || out != allOKAsRoot {
			t.Errorf("%s: %v\n%s", state, err, out)
		}
	}
}
