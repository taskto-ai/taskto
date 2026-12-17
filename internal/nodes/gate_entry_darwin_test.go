package nodes

import (
	"errors"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

type gateEntryFixture struct {
	dir      string
	metadata gateMetadata
	env      map[string]string
	served   atomic.Int32
	deps     gateEntryDeps
}

func newGateEntryFixture(t *testing.T) *gateEntryFixture {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "g")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	uid := uint32(os.Getuid() & math.MaxInt32)
	pid := int32(os.Getpid() & math.MaxInt32)
	start, err := processStartTime(pid)
	if err != nil {
		t.Fatal(err)
	}
	version, err := processPIDVersion(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	f := &gateEntryFixture{
		dir:      dir,
		metadata: gateMetadata{supervisorMetadata{GateUID: uid, GateGID: uint32(os.Getgid() & math.MaxInt32), NodeUID: uid, NodeGID: uint32(os.Getgid() & math.MaxInt32), NodeHome: "/Users/p"}, pid},
		env:      map[string]string{gateNodeStartEnv: start, gateNodeVersionEnv: strconv.FormatUint(uint64(version), 10)},
	}
	f.deps = gateEntryDeps{
		verify: func() (*os.File, gateMetadata, error) {
			file, err := os.Open(os.DevNull)
			return file, f.metadata, err
		},
		getenv: func(name string) string { return f.env[name] },
		listen: func(m gateMetadata) (*gateListener, error) { return listenGateLink(f.dir, m.GateUID) },
		accept: acceptNodePeer,
		probe:  systemPeerProbe,
		serve:  func(net.Conn, gateMetadata) error { f.served.Add(1); return nil },
		now:    func() time.Time { return time.Now().Add(-gateExchangeTimeout + 700*time.Millisecond) },
	}
	return f
}

func (f *gateEntryFixture) dialNode(t *testing.T) {
	t.Helper()
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: filepath.Join(f.dir, gateLinkSocket), Net: "unix"})
			if err != nil {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			if nodeLinkHandshake(conn, time.Now().Add(time.Second)) != nil {
				_ = conn.Close()
				return
			}
			time.Sleep(200 * time.Millisecond)
			_ = conn.Close()
			return
		}
	}()
}

func TestTheGateServesTheNodeItWasToldAboutAfterTheHandshake(t *testing.T) {
	f := newGateEntryFixture(t)
	f.deps.now = time.Now
	f.dialNode(t)
	if err := runGateEntry(f.deps); err != nil || f.served.Load() != 1 {
		t.Fatalf("served %d: %v", f.served.Load(), err)
	}
}

func TestTheGateRefusesAProcessThatIsNotTheNodeItWasToldAbout(t *testing.T) {
	other := exec.Command("/bin/sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	for name, change := range map[string]func(f *gateEntryFixture){
		"another pid":           func(f *gateEntryFixture) { f.metadata.NodePID = int32(other.Process.Pid & math.MaxInt32) },
		"another start time":    func(f *gateEntryFixture) { f.env[gateNodeStartEnv] = "1.000001" },
		"another pid version":   func(f *gateEntryFixture) { f.env[gateNodeVersionEnv] = "999999" },
		"another uid":           func(f *gateEntryFixture) { f.metadata.NodeUID++ },
		"no start time in env":  func(f *gateEntryFixture) { delete(f.env, gateNodeStartEnv) },
		"no version in the env": func(f *gateEntryFixture) { delete(f.env, gateNodeVersionEnv) },
	} {
		f := newGateEntryFixture(t)
		change(f)
		f.dialNode(t)
		if err := runGateEntry(f.deps); err == nil || f.served.Load() != 0 {
			t.Errorf("%s: served %d, err %v", name, f.served.Load(), err)
		}
	}
}

func TestTheGateDoesNotServeANodeThatCannotCompleteTheHandshake(t *testing.T) {
	f := newGateEntryFixture(t)
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: filepath.Join(f.dir, gateLinkSocket), Net: "unix"})
			if err != nil {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			_, _ = conn.Write([]byte("not the node's compatibility frame...."))
			time.Sleep(300 * time.Millisecond)
			_ = conn.Close()
			return
		}
	}()
	if err := runGateEntry(f.deps); err == nil || f.served.Load() != 0 {
		t.Fatalf("served %d: %v", f.served.Load(), err)
	}
}

func TestTheGateStopsBeforeItListensWhenItsDescriptorIsNotTheSupervisorsPair(t *testing.T) {
	f := newGateEntryFixture(t)
	f.deps.verify = func() (*os.File, gateMetadata, error) { return nil, gateMetadata{}, errGateLink }
	f.deps.listen = func(gateMetadata) (*gateListener, error) { t.Fatal("listened"); return nil, nil }
	if err := runGateEntry(f.deps); err == nil {
		t.Fatal("no error")
	}
}

func TestTheGateIsNotBootstrappedWithoutTheNodesIdentityFromTheSupervisor(t *testing.T) {
	t.Setenv(gateNodeStartEnv, "")
	t.Setenv(gateNodeVersionEnv, "")
	if err := bootstrapGate(supervisorMetadata{}, 4242); !errors.Is(err, errGateNodeIdentity) {
		t.Fatal(err)
	}
}
