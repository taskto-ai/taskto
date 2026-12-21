package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func (d *ciDaemon) daemonIdentity() (nodeIdentity, error) {
	printed, there, err := toolFunc(runLaunchctl).loaded("system/" + d.paths.label)
	if err != nil || !there {
		return nodeIdentity{}, errors.Join(errDaemonNotRunning, err)
	}
	pid, ok := systemJobProcess(printed)
	if !ok {
		return nodeIdentity{}, errDaemonNotRunning
	}
	return identifyProcess(pid)
}

func (d *ciDaemon) buildSupervisor() (*sessionSupervisor, error) {
	rec, found, err := d.paths.loadRecord()
	if err != nil || !found {
		return nil, errors.Join(errNotInstalled, err)
	}
	probe := systemBinderProbe
	probe.path = func(pid int) (string, error) {
		if pid == os.Getpid() {
			return d.paths.program, nil
		}
		return processPath(pid)
	}
	probe.cdhash = func(pid int) (string, error) {
		if pid == os.Getpid() {
			return rec.CDHash, nil
		}
		return processCDHash(pid)
	}
	binder, err := newNodeBinder(d.paths.program, d.paths.sessionPlist, probe)
	if err != nil {
		return nil, err
	}
	return &sessionSupervisor{
		job: nodeJob{
			launchctl: runLaunchctl,
			within:    launchctlWithin,
			domain:    sessionDomain(d.person.UID),
			target:    d.host.sessionTarget(d.person.UID),
			plist:     d.paths.sessionPlist,
			wait:      daemonWait{attempts: 150, interval: 200 * time.Millisecond, sleep: time.Sleep},
		},
		binder:      binder,
		record:      d.paths.loadRecord,
		watch:       watchProcessExit,
		poll:        realSuperviseClock().sleep,
		start:       processStartTime,
		verify:      func() error { return nil },
		prepareLink: func() error { return nil },
		child:       prepareGateChild,
		ready:       d.paths.saveReadiness,
		unready:     d.paths.removeReadiness,
		self:        d.daemonIdentity,
	}, nil
}

func (d *ciDaemon) supervisor(t *testing.T) *sessionSupervisor {
	t.Helper()
	if there, err := d.host.launchctl.domainExists(sessionDomain(d.person.UID)); err != nil || !there {
		t.Fatalf("the runner has no session for %s to start a node in: %v", d.login, err)
	}
	s, err := d.buildSupervisor()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.job.stop() })
	return s
}

func (d *ciDaemon) standInGate(ctx context.Context, _, _, _, _ uint32, _ string, _ *os.File, _ int) (*exec.Cmd, error) {
	return exec.CommandContext(ctx, "/bin/sleep", "3600"), nil
}

func (d *ciDaemon) standInSupervisor() func() {
	d.t.Helper()
	if there, err := d.host.launchctl.domainExists(sessionDomain(d.person.UID)); err != nil || !there {
		d.t.Fatalf("the runner has no session for %s to start a node in: %v", d.login, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	clock := superviseClock{now: time.Now, sleep: func(ctx context.Context, _ time.Duration) {
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_ = superviseLoop(ctx, clock, func(error) {}, func(ctx context.Context) error {
			s, err := d.buildSupervisor()
			if err != nil {
				return err
			}
			defer func() { _ = s.job.stop() }()
			if err = s.waitForSession(ctx); err != nil {
				return err
			}
			return s.runWith(ctx, d.person.UID, d.person.GID, 300, 300, d.person.Home, &pairRelay{}, func(ctx context.Context, gateUID, gateGID, nodeUID, nodeGID uint32, home string, socket *os.File, nodePID int) (*exec.Cmd, error) {
				if nodePID != int(s.identity.PID) {
					return nil, errSessionRefused
				}
				return d.standInGate(ctx, gateUID, gateGID, nodeUID, nodeGID, home, socket, nodePID)
			})
		})
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			<-finished
		})
	}
	d.t.Cleanup(stop)
	return stop
}

func (d *ciDaemon) awaitReady() readinessRecord {
	d.t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if ready, found, err := d.paths.loadReadiness(); err == nil && found {
			return ready
		}
		time.Sleep(200 * time.Millisecond)
	}
	d.t.Fatal("the supervisor never recorded the node as bound")
	return readinessRecord{}
}

func (d *ciDaemon) restartSessionJobWith(t *testing.T, s *sessionSupervisor, edit func(string) string) nodeJobState {
	t.Helper()
	if err := s.job.stop(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.paths.sessionPlist, []byte(edit(string(d.paths.sessionPlistBytes()))), 0644); err != nil {
		t.Fatal(err)
	}
	state, err := s.job.start(noGuard)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func bindRecorded(s *sessionSupervisor, state nodeJobState) (nodeIdentity, error) {
	rec, _, err := s.record()
	if err != nil {
		return nodeIdentity{}, err
	}
	return s.binder.bind(state, rec.CDHash)
}

func requireBindingRefused(t *testing.T, s *sessionSupervisor, state nodeJobState, reason string) {
	t.Helper()
	if _, err := bindRecorded(s, state); !errors.Is(err, errNodeBinding) || !strings.Contains(err.Error(), reason) {
		t.Fatalf("a node refused for %q was bound or refused for another reason: %v", reason, err)
	}
}

func TestPrivilegedTheNodeInThePersonsSessionIsBoundToTheInstalledProgramAndNothingElse(t *testing.T) {
	d := newCIDaemon(t)
	if err := d.install(); err != nil {
		t.Fatal(err)
	}
	s := d.supervisor(t)
	state, err := s.job.start(noGuard)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := bindRecorded(s, state)
	if err != nil {
		t.Fatalf("the node started from the installed plist was refused: %v", err)
	}
	if identity.PID != state.pid || identity.Version == 0 || identity.Start == "" || state.plist != d.paths.sessionPlist {
		t.Fatalf("%+v %+v", identity, state)
	}

	t.Run("the same program under the same label from another plist", func(t *testing.T) {
		if err := s.job.stop(); err != nil {
			t.Fatal(err)
		}
		other := filepath.Join(filepath.Dir(d.paths.nodeDir), "person.plist")
		if err := os.WriteFile(other, d.paths.sessionPlistBytes(), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := runLaunchctl("bootstrap", s.job.domain, other); err != nil {
			t.Fatal(err)
		}
		if err := retryKickstart(func() error {
			_, err := runLaunchctl("kickstart", "-k", s.job.target)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		state := waitRunning(t, s)
		if state.plist != other {
			t.Fatalf("launchctl print names %q, not the plist the job was loaded from", state.plist)
		}
		requireBindingRefused(t, s, state, "plist path")
		started, err := s.job.start(noGuard)
		if err != nil {
			t.Fatal(err)
		}
		if started.plist != d.paths.sessionPlist {
			t.Fatalf("start left the job of another plist in place: %q", started.plist)
		}
		if _, err := bindRecorded(s, started); err != nil {
			t.Fatalf("the replacement of the job by the installed plist's was refused: %v", err)
		}
	})

	t.Run("the installed program with other arguments", func(t *testing.T) {
		state := d.restartSessionJobWith(t, s, func(plist string) string {
			return strings.Replace(plist, "<string>run</string>", "<string>supervise</string>", 1)
		})
		requireBindingRefused(t, s, state, "arguments")
	})

	t.Run("a copy of the program at another path", func(t *testing.T) {
		copied := filepath.Join(filepath.Dir(d.paths.nodeDir), "copy-of-taskto")
		data, err := os.ReadFile(d.paths.program)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(copied, data, 0755); err != nil {
			t.Fatal(err)
		}
		state := d.restartSessionJobWith(t, s, func(plist string) string {
			return strings.ReplaceAll(plist, "<string>"+d.paths.program+"</string>", "<string>"+copied+"</string>")
		})
		requireBindingRefused(t, s, state, "executable path")
	})

	t.Run("a program that replaced the installed one", func(t *testing.T) {
		replacement := d.paths.program + ".replacement"
		data, err := os.ReadFile(d.two)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(replacement, data, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replacement, d.paths.program); err != nil {
			t.Fatal(err)
		}
		state := d.restartSessionJobWith(t, s, func(plist string) string { return plist })
		requireBindingRefused(t, s, state, "code directory hash")
	})
}

func waitRunning(t *testing.T, s *sessionSupervisor) nodeJobState {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		printed, there, err := s.job.printed()
		if err != nil {
			t.Fatal(err)
		}
		if there {
			if state, err := parseSessionJob(printed); err == nil {
				return state
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	printed, _, _ := s.job.printed()
	t.Fatalf("the job does not run:\n%s", printed)
	return nodeJobState{}
}

func fakeGatePID(t *testing.T, marker string) int {
	t.Helper()
	out, err := exec.Command("/usr/bin/pgrep", "-f", "sleep "+marker).Output()
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(out))
	if len(fields) != 1 {
		t.Fatalf("more than one gate: %q", out)
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func TestPrivilegedTheSupervisorStartsTheNodeAndTheGateAndStartsThemAgainWhenTheNodeIsKilled(t *testing.T) {
	d := newCIDaemon(t)
	if err := d.install(); err != nil {
		t.Fatal(err)
	}
	s := d.supervisor(t)
	marker := "6" + d.paths.label[len(d.paths.label)-7:]
	marker = strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return '1'
	}, marker)
	prepare := func(ctx context.Context, _, _, _, _ uint32, _ string, _ *os.File, nodePID int) (*exec.Cmd, error) {
		if nodePID != int(s.identity.PID) {
			return nil, errSessionRefused
		}
		return exec.CommandContext(ctx, "/bin/sleep", marker), nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clock := superviseClock{now: time.Now, sleep: func(ctx context.Context, _ time.Duration) {
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}}
	finished := make(chan error, 1)
	go func() {
		finished <- superviseLoop(ctx, clock, func(error) {}, func(ctx context.Context) error {
			if err := s.waitForSession(ctx); err != nil {
				return err
			}
			return runNodePairWith(ctx, d.person.UID, d.person.GID, 300, 300, d.person.Home, s.startNode, prepare, &pairRelay{})
		})
	}()
	first := waitForNodeAndGate(t, s, marker, 0, 0)
	if err := unix.Kill(first.node, unix.SIGKILL); err != nil {
		t.Fatal(err)
	}
	second := waitForNodeAndGate(t, s, marker, first.node, first.gate)
	if err := unix.Kill(first.gate, 0); !errors.Is(err, unix.ESRCH) {
		t.Fatalf("the gate of the node that was killed still runs: %v", err)
	}
	cancel()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the supervisor did not stop")
	}
	if _, there, err := s.job.printed(); err != nil || there {
		t.Fatalf("the node's job is still loaded after the supervisor stopped: %v", err)
	}
	if err := unix.Kill(second.gate, 0); !errors.Is(err, unix.ESRCH) {
		t.Fatalf("the gate still runs after the supervisor stopped: %v", err)
	}
}

type runningPair struct{ node, gate int }

func waitForNodeAndGate(t *testing.T, s *sessionSupervisor, marker string, notNode, notGate int) runningPair {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if printed, there, err := s.job.printed(); err == nil && there {
			if state, err := parseSessionJob(printed); err == nil && int(state.pid) != notNode {
				if gate := fakeGatePID(t, marker); gate != 0 && gate != notGate {
					if _, err := bindRecorded(s, state); err == nil {
						return runningPair{node: int(state.pid), gate: gate}
					}
				}
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("no new node and gate came up (not %d, %d)", notNode, notGate)
	return runningPair{}
}

func TestPrivilegedTheSupervisorRefusesAccountsThatAreNotTheInstalledOnes(t *testing.T) {
	d := newCIDaemon(t)
	if err := d.install(); err != nil {
		t.Fatal(err)
	}
	witnessPath := filepath.Join(d.paths.nodeDir, filepath.Base(accountWitnessPath))
	accounts := directoryAccounts{run: runDscl, account: d.paths.account}
	if _, err := verifyInstalledAccountsAt(d.paths.metadata(), witnessPath, accounts); err != nil {
		t.Fatalf("the installed accounts were refused: %v", err)
	}
	witnessData, err := os.ReadFile(witnessPath)
	if err != nil {
		t.Fatal(err)
	}
	metadataData, err := os.ReadFile(d.paths.metadata())
	if err != nil {
		t.Fatal(err)
	}
	restore := func() {
		_ = os.WriteFile(witnessPath, witnessData, 0600)
		_ = os.WriteFile(d.paths.metadata(), metadataData, 0600)
	}
	t.Cleanup(restore)
	const other = "00000000-0000-4000-8000-000000000000"
	for name, tamper := range map[string]func(w *accountWitness, m *supervisorMetadata){
		"the person's record replaced": func(w *accountWitness, _ *supervisorMetadata) { w.NodeGeneratedUID = other },
		"the gate's record replaced":   func(w *accountWitness, _ *supervisorMetadata) { w.GateGeneratedUID = other },
		"the gate's id changed":        func(_ *accountWitness, m *supervisorMetadata) { m.GateUID++ },
		"the person's id changed":      func(w *accountWitness, m *supervisorMetadata) { m.NodeUID++; w.NodeUID++ },
		"the person's home changed": func(w *accountWitness, m *supervisorMetadata) {
			m.NodeHome = "/Users/other"
			w.NodeHome = "/Users/other"
		},
		"the person's home replaced": func(w *accountWitness, _ *supervisorMetadata) { w.HomeIno++ },
	} {
		restore()
		var w accountWitness
		var m supervisorMetadata
		if err := json.Unmarshal(witnessData, &w); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(metadataData, &m); err != nil {
			t.Fatal(err)
		}
		tamper(&w, &m)
		wBytes, _ := json.Marshal(w)
		mBytes, _ := json.Marshal(m)
		if err := os.WriteFile(witnessPath, wBytes, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(d.paths.metadata(), mBytes, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := verifyInstalledAccountsAt(d.paths.metadata(), witnessPath, accounts); !errors.Is(err, errAccountReplaced) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPrivilegedNewsyslogRotatesTheLogAndTheSupervisorWritesToTheNewOne(t *testing.T) {
	d := newCIDaemon(t)
	if err := d.install(); err != nil {
		t.Fatal(err)
	}
	var outputs []*os.File
	var fds []int
	for range 2 {
		out, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = out.Close() })
		outputs = append(outputs, out)
		fds = append(fds, int(out.Fd()))
	}
	h := housekeeping{log: d.paths.log, owner: 0, outputs: fds, interval: 100 * time.Millisecond, report: func(err error) { t.Errorf("housekeeping: %v", err) }}
	stop, err := h.start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	for _, out := range outputs {
		if _, err := unix.Write(int(out.Fd()), []byte("before the rotation\n")); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("/usr/sbin/newsyslog", "-f", d.paths.newsyslog, "-F", "-v").CombinedOutput(); err != nil {
		t.Fatalf("newsyslog: %v\n%s", err, out)
	}
	rotated := d.paths.log + ".0.bz2"
	if _, err := os.Stat(rotated); err != nil {
		t.Fatalf("the log was not rotated: %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		for _, out := range outputs {
			_, _ = unix.Write(int(out.Fd()), []byte("after the rotation\n"))
		}
		if data, err := os.ReadFile(d.paths.log); err == nil && strings.Contains(string(data), "after the rotation") {
			if strings.Contains(string(data), "before the rotation") {
				t.Fatal("the new log holds what was written before the rotation")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the supervisor kept writing to the rotated log")
		}
		time.Sleep(100 * time.Millisecond)
	}
	var st unix.Stat_t
	if err := unix.Lstat(d.paths.log, &st); err != nil || st.Mode&0777 != 0600 || st.Uid != 0 {
		t.Fatalf("the new log is not root's, mode 600: %o %d %v", st.Mode, st.Uid, err)
	}
}
