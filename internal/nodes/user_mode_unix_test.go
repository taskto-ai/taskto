//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/privcheck"
)

const userTestIdentity = "0123456789abcdef0123456789abcdef"

func waitUserEnd(t *testing.T, ended <-chan error) error {
	t.Helper()
	select {
	case err := <-ended:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the node kept serving")
		return nil
	}
}

func newUserHome(t *testing.T) (*NodeState, string) {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "un")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	saved := lookupHome
	lookupHome = func(int) (string, error) { return home, nil }
	t.Cleanup(func() { lookupHome = saved })
	state, err := OpenNodeState()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = state.Close() })
	return state, home
}

func scratchNodeState(t *testing.T) *NodeState {
	t.Helper()
	state, _ := newUserHome(t)
	return state
}

func testUserHost(t *testing.T, state *NodeState, home string) (userHost, *reports) {
	t.Helper()
	seen := &reports{}
	return userHost{
		state:      state,
		marker:     filepath.Join(home, "no-protected-install"),
		privileges: func() error { return nil },
		identity:   func() error { return nil },
		probeAfter: func(time.Duration) <-chan time.Time { return nil },
		endpoint:   productionTunnelEndpoint(),
		report:     seen.add,
	}, seen
}

func (a *activation) openUserState() string {
	a.t.Helper()
	state, home := newUserHome(a.t)
	a.home = home
	a.host, a.reports = testUserHost(a.t, state, home)
	return state.Path
}

func (a *activation) startUser(opts NodeOptions) {
	a.t.Helper()
	go func() { a.ended <- serveUserMode(a.t.Context(), opts, a.host) }()
	var phrases []string
	err := pairUserOn(a.t.Context(), a.host, a.srv.URL, a.code(1), "laptop", func(line string) { phrases = append(phrases, line) }, redeemUserPairing)
	if err != nil {
		a.t.Fatal(err)
	}
	var id int64
	if err := a.s.db.QueryRow(`SELECT id FROM nodes ORDER BY id DESC LIMIT 1`).Scan(&id); err != nil {
		a.t.Fatal(err)
	}
	var phrase, identity string
	if err := a.s.db.QueryRow(`SELECT phrase FROM nodes WHERE id=?`, id).Scan(&phrase); err != nil || len(phrases) == 0 || !strings.Contains(phrases[0], phrase) {
		a.t.Fatalf("the check phrase %q was not shown: %v %v", phrase, phrases, err)
	}
	if err := a.s.db.QueryRow(`SELECT cli_identity FROM users WHERE id=1`).Scan(&identity); err != nil {
		a.t.Fatal(err)
	}
	body := `{"password":"` + testPassword + `","workspaces":[1,3]}`
	if w := a.request("POST", "/api/me/nodes/"+strconv.FormatInt(id, 10)+"/confirm", body, 1, owner); w.Code != 204 {
		a.t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	a.node = PairedNode{NodeID: id, UserID: 1, Identity: identity}
	a.account = cliowner.Account{User: 1, Identity: identity}
	a.addCLIAccount()
}

func writeUserRecord(t *testing.T, state *NodeState, record gateRecord) {
	t.Helper()
	dir, err := state.Root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := (gateCredentials{dir}).write(record.encode()); err != nil {
		t.Fatal(err)
	}
}

func userRecord() gateRecord {
	return gateRecord{credential: testCredential(), server: "https://taskto.example", account: cliowner.Account{User: 1, Identity: userTestIdentity}}
}

func readUser(t *testing.T, state *NodeState) (gateRecord, recordState) {
	t.Helper()
	dir, err := state.Root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	return readUserRecord(dir, uint32(int64(os.Getuid())&math.MaxUint32))
}

func TestTheUserRecordIsReadFromAPrivateFileOfThePerson(t *testing.T) {
	state, _ := newUserHome(t)
	if _, got := readUser(t, state); got != recordUnpaired {
		t.Fatalf("before pairing: %v", got)
	}
	want := userRecord()
	writeUserRecord(t, state, want)
	record, got := readUser(t, state)
	if got != recordPaired || record != want {
		t.Fatalf("after pairing: %v %+v", got, record)
	}
	info, err := os.Lstat(filepath.Join(state.Path, gateCredentialName))
	if err != nil || info.Mode().Perm() != 0o600 || !info.Mode().IsRegular() {
		t.Fatalf("credential file: %v %v", info, err)
	}
}

func TestTheUserRecordIsUnknownWhenTheFileIsNotThePersonsPrivateFile(t *testing.T) {
	breakers := map[string]func(t *testing.T, state *NodeState){
		"another mode": func(t *testing.T, s *NodeState) {
			if err := os.Chmod(filepath.Join(s.Path, gateCredentialName), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"group readable": func(t *testing.T, s *NodeState) {
			if err := os.Chmod(filepath.Join(s.Path, gateCredentialName), 0o640); err != nil {
				t.Fatal(err)
			}
		},
		"a link": func(t *testing.T, s *NodeState) {
			path := filepath.Join(s.Path, gateCredentialName)
			target := filepath.Join(s.Path, "elsewhere")
			if err := os.Rename(path, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		},
		"a second hard link": func(t *testing.T, s *NodeState) {
			if err := os.Link(filepath.Join(s.Path, gateCredentialName), filepath.Join(s.Path, "copy")); err != nil {
				t.Fatal(err)
			}
		},
		"a directory": func(t *testing.T, s *NodeState) {
			path := filepath.Join(s.Path, gateCredentialName)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"an open state directory": func(t *testing.T, s *NodeState) {
			if err := os.Chmod(s.Path, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"damaged content": func(t *testing.T, s *NodeState) {
			if err := os.WriteFile(filepath.Join(s.Path, gateCredentialName), []byte("not a record\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, breakIt := range breakers {
		t.Run(name, func(t *testing.T) {
			state, _ := newUserHome(t)
			writeUserRecord(t, state, userRecord())
			breakIt(t, state)
			if record, got := readUser(t, state); got != recordUnknown || record != (gateRecord{}) {
				t.Fatalf("state %v, record %+v", got, record)
			}
		})
	}
}

func TestNothingIsDialledWhenTheCredentialIsNotUsable(t *testing.T) {
	f := newFakeServer(t, false)
	state, home := newUserHome(t)
	record := f.record0()
	writeUserRecord(t, state, record)
	if err := os.Chmod(filepath.Join(state.Path, gateCredentialName), 0o644); err != nil {
		t.Fatal(err)
	}
	host, seen := testUserHost(t, state, home)
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- serveUserMode(ctx, NodeOptions{}, host) }()
	eventually(t, "the node to say the record is not usable", func() bool { return len(seen.all()) > 0 })
	time.Sleep(200 * time.Millisecond)
	cancel()
	if err := waitUserEnd(t, ended); err != nil {
		t.Fatalf("a stop should end cleanly: %v", err)
	}
	if got := f.seen(); len(got) != 0 {
		t.Fatalf("the server was called: %+v", got)
	}
	if !strings.Contains(seen.all()[0], "not usable") || !strings.Contains(seen.all()[0], "taskto node unpair") || strings.Contains(seen.all()[0], "uninstall") {
		t.Fatalf("report %q", seen.all())
	}
}

func TestAnAccountWithSupplementaryGroupsPairsAndReadsItsRecord(t *testing.T) {
	groups, err := unix.Getgroups()
	if err != nil || len(groups) == 0 {
		t.Skip("this account has no supplementary groups")
	}
	state, _ := newUserHome(t)
	writeUserRecord(t, state, userRecord())
	if _, got := readUser(t, state); got != recordPaired {
		t.Fatalf("the user adapter refused an ordinary account: %v", got)
	}
	dir, err := state.Root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if _, err := openGateCredential(dir, uint32(int64(os.Getuid())&math.MaxUint32), uint32(int64(os.Getgid())&math.MaxUint32)); err == nil {
		t.Fatal("the protected reader accepted a process with supplementary groups")
	}
}

func TestServeAndPairRefuseWhenThePrivilegeCheckFails(t *testing.T) {
	f := newFakeServer(t, false)
	state, home := newUserHome(t)
	host, _ := testUserHost(t, state, home)
	host.privileges = func() error { return errNodeRoot }
	if err := serveUserMode(t.Context(), NodeOptions{Sweep: func() error { t.Error("the sweep ran"); return nil }}, host); !errors.Is(err, errNodeRoot) {
		t.Fatalf("serve: %v", err)
	}
	err := pairUserOn(t.Context(), host, f.server.URL, "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH", "laptop", func(string) {}, redeemUserPairing)
	if !errors.Is(err, errNodeRoot) {
		t.Fatalf("pair: %v", err)
	}
	if got := f.seen(); len(got) != 0 {
		t.Fatalf("the server was called: %+v", got)
	}
	if _, err := os.Lstat(filepath.Join(state.Path, serveLockName)); err == nil {
		t.Fatal("serve took its lock before the privilege check")
	}
}

func TestServeAndPairRefuseWhenAProtectedInstallExists(t *testing.T) {
	f := newFakeServer(t, false)
	state, home := newUserHome(t)
	host, _ := testUserHost(t, state, home)
	if err := os.Mkdir(host.marker, 0o700); err != nil {
		t.Fatal(err)
	}
	swept := false
	if err := serveUserMode(t.Context(), NodeOptions{Sweep: func() error { swept = true; return nil }}, host); !errors.Is(err, errUserModeProtected) || swept {
		t.Fatalf("serve: %v, swept %v", err, swept)
	}
	err := pairUserOn(t.Context(), host, f.server.URL, "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH", "laptop", func(string) {}, redeemUserPairing)
	if !errors.Is(err, errUserModeProtected) {
		t.Fatalf("pair: %v", err)
	}
	if got := f.seen(); len(got) != 0 {
		t.Fatalf("the server was called: %+v", got)
	}
	if _, got := readUser(t, state); got != recordUnpaired {
		t.Fatalf("a credential was kept: %v", got)
	}
}

func TestTheProductionHostUsesTheRealPrivilegeCheckAndTheProtectedInstallsDirectory(t *testing.T) {
	state, _ := newUserHome(t)
	host := productionUserHost(state)
	if host.rules == nil || reflect.ValueOf(host.rules.inspect).Pointer() != reflect.ValueOf(inspectAccount).Pointer() || reflect.ValueOf(host.rules.stamps).Pointer() != reflect.ValueOf(accountStamps).Pointer() || reflect.ValueOf(host.privileges).Pointer() != reflect.ValueOf(host.rules.check).Pointer() {
		t.Fatal("the production host does not check the account and its accepted list of sudo rules")
	}
	if reflect.ValueOf(host.identity).Pointer() != reflect.ValueOf(checkNodeIdentity).Pointer() || host.probeAfter == nil {
		t.Fatal("the production host does not check its identity, or never asks sudo again")
	}
	if host.marker != filepath.Dir(supervisorMetadataPath) {
		t.Fatalf("marker %q", host.marker)
	}
}

func TestTheRealPrivilegeCheckRefusesAnAccountThatCouldBecomeRoot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), nodePrivilegeBudget)
	defer cancel()
	problems := privcheck.Process{Timeout: nodePrivilegeBudget}.Problems(ctx)
	if os.Geteuid() != 0 && len(problems) == 0 {
		t.Skip("this account has no way to become root, so there is nothing to refuse here")
	}
	if err := checkNodePrivileges(); err == nil {
		t.Fatalf("the real check admitted an account with these problems: %v", problems)
	}
}

func TestASecondServeExitsOnTheInstanceLockWithoutTouchingTheFirst(t *testing.T) {
	state, home := newUserHome(t)
	first, _ := testUserHost(t, state, home)
	second, _ := testUserHost(t, state, home)
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	var firstSweeps atomic.Int32
	go func() {
		ended <- serveUserMode(ctx, NodeOptions{Sweep: func() error { firstSweeps.Add(1); return nil }}, first)
	}()
	eventually(t, "the first serve to sweep", func() bool { return firstSweeps.Load() == 1 })
	secondSweeps := 0
	err := serveUserMode(t.Context(), NodeOptions{Sweep: func() error { secondSweeps++; return nil }}, second)
	if !errors.Is(err, errServeRunning) || secondSweeps != 0 {
		t.Fatalf("second serve: %v, sweeps %d", err, secondSweeps)
	}
	select {
	case err := <-ended:
		t.Fatalf("the first serve ended: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	if err := waitUserEnd(t, ended); err != nil {
		t.Fatal(err)
	}
	third := make(chan error, 1)
	ctx3, cancel3 := context.WithCancel(t.Context())
	var thirdSweeps atomic.Int32
	go func() {
		third <- serveUserMode(ctx3, NodeOptions{Sweep: func() error { thirdSweeps.Add(1); return nil }}, second)
	}()
	eventually(t, "the lock to be free again once the first serve ended", func() bool { return thirdSweeps.Load() == 1 })
	cancel3()
	if err := waitUserEnd(t, third); err != nil {
		t.Fatal(err)
	}
}

func TestTheInstanceLockIsNotInheritedByChildren(t *testing.T) {
	state, _ := newUserHome(t)
	dir, err := state.Root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	release, err := lockServe(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var found bool
	for fd := 3; fd < 64; fd++ {
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC != 0 {
			continue
		}
		var st unix.Stat_t
		if unix.Fstat(fd, &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFREG {
			var lock unix.Stat_t
			if unix.Stat(filepath.Join(state.Path, serveLockName), &lock) == nil && lock.Ino == st.Ino {
				found = true
			}
		}
	}
	if found {
		t.Fatal("the lock descriptor survives an exec")
	}
}

func TestAProtectedStartThatTakesTheNodeStateLockRefusesWhileServeRunsAndServeRefusesWhileItIsHeld(t *testing.T) {
	state, home := newUserHome(t)
	host, _ := testUserHost(t, state, home)
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	var swept atomic.Int32
	go func() {
		ended <- serveUserMode(ctx, NodeOptions{Sweep: func() error { swept.Add(1); return nil }}, host)
	}()
	eventually(t, "serve to hold the lock", func() bool { return swept.Load() == 1 })
	if _, err := LockNodeState(state); !errors.Is(err, errServeRunning) {
		t.Fatalf("a second starter took the lock: %v", err)
	}
	cancel()
	if err := waitUserEnd(t, ended); err != nil {
		t.Fatal(err)
	}
	release, err := LockNodeState(state)
	if err != nil {
		t.Fatalf("the lock was not free after serve ended: %v", err)
	}
	later := 0
	err = serveUserMode(t.Context(), NodeOptions{Sweep: func() error { later++; return nil }}, host)
	if !errors.Is(err, errServeRunning) || later != 0 {
		t.Fatalf("serve beside the protected node: %v, sweeps %d", err, later)
	}
	release()
	if release, err = LockNodeState(state); err != nil {
		t.Fatalf("the lock was not released: %v", err)
	}
	release()
}

func TestUnpairRemovesARejectedOrRevokedPairingSoANewOneIsAccepted(t *testing.T) {
	f := newFakeServer(t, false)
	state, home := newUserHome(t)
	host, _ := testUserHost(t, state, home)
	writeUserRecord(t, state, f.record0())
	if _, got := readUser(t, state); got != recordPaired {
		t.Fatalf("setup: %v", got)
	}
	again := func() error {
		return pairUserOn(t.Context(), host, f.server.URL, "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH", "laptop", func(string) {}, redeemUserPairing)
	}
	if err := again(); err == nil || !strings.Contains(err.Error(), "taskto node unpair") {
		t.Fatalf("the refusal does not say how to pair again: %v", err)
	}
	var said []string
	if err := unpairUserOn(host, func(line string) { said = append(said, line) }); err != nil || len(said) != 1 {
		t.Fatalf("unpair: %v %v", err, said)
	}
	if _, got := readUser(t, state); got != recordUnpaired {
		t.Fatalf("the credential is still there: %v", got)
	}
	if err := unpairUserOn(host, func(string) {}); err != nil {
		t.Fatalf("unpair twice: %v", err)
	}
	if len(f.seen()) != 0 {
		t.Fatalf("unpair called the server: %+v", f.seen())
	}
}

func TestUnpairRefusesWhileServeRuns(t *testing.T) {
	state, home := newUserHome(t)
	host, _ := testUserHost(t, state, home)
	writeUserRecord(t, state, userRecord())
	release, err := LockNodeState(state)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := unpairUserOn(host, func(string) {}); !errors.Is(err, errServeRunning) {
		t.Fatalf("unpair: %v", err)
	}
	if _, got := readUser(t, state); got != recordPaired {
		t.Fatalf("the credential was removed: %v", got)
	}
}
