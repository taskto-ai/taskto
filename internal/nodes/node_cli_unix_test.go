//go:build linux || darwin

package nodes

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

func writeProgram(t *testing.T, dir, name string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAProgramIsTrustedOnlyWhenItsOwnerAndItsFolderAreClosedToOthers(t *testing.T) {
	good := t.TempDir()
	path := writeProgram(t, good, "claude", 0o755)
	if got, ok := trustedNodeCLI(path); !ok || got != path {
		t.Fatalf("a closed program in a closed folder: %q %v", got, ok)
	}

	for name, mode := range map[string]os.FileMode{"group writable": 0o775, "world writable": 0o757, "not executable": 0o644} {
		if _, ok := trustedNodeCLI(writeProgram(t, t.TempDir(), "claude", mode)); ok {
			t.Errorf("%s: trusted", name)
		}
	}

	open := t.TempDir()
	openProgram := writeProgram(t, open, "claude", 0o755)
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(open, 0o700) })
	if _, ok := trustedNodeCLI(openProgram); ok {
		t.Error("a program in a world-writable folder is trusted")
	}

	loose := t.TempDir()
	if err := os.Chmod(loose, 0o775); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(loose, 0o700) })
	if _, ok := trustedNodeCLI(writeProgram(t, loose, "claude", 0o755)); ok {
		t.Error("a program in a group-writable folder is trusted")
	}

	if _, ok := trustedNodeCLI(filepath.Join(good, "missing")); ok {
		t.Error("a missing program is trusted")
	}
	if _, ok := trustedNodeCLI(good); ok {
		t.Error("a folder is trusted as a program")
	}
}

func TestALinkIsTrustedByWhereItPointsNotByWhereItStands(t *testing.T) {
	closed := t.TempDir()
	target := writeProgram(t, closed, "real", 0o755)

	loose := t.TempDir()
	if err := os.Chmod(loose, 0o775); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(loose, 0o700) })
	looseTarget := writeProgram(t, loose, "real", 0o755)

	links := t.TempDir()
	toClosed := filepath.Join(links, "closed")
	toLoose := filepath.Join(links, "loose")
	if err := os.Symlink(target, toClosed); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(looseTarget, toLoose); err != nil {
		t.Fatal(err)
	}
	if got, ok := trustedNodeCLI(toClosed); !ok || got != toClosed {
		t.Errorf("a link to a closed program: %q %v", got, ok)
	}
	if _, ok := trustedNodeCLI(toLoose); ok {
		t.Error("a link into a writable folder is trusted")
	}
}

func TestTheComputersCLIsAreFoundOnlyInTheSearchedFoldersInOrder(t *testing.T) {
	first, second, loose := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.Chmod(loose, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(loose, 0o700) })
	writeProgram(t, loose, "codex", 0o755)
	writeProgram(t, second, "codex", 0o755)
	writeProgram(t, first, "claude", 0o755)
	writeProgram(t, second, "claude", 0o755)
	writeProgram(t, loose, "grok", 0o755)

	found := findNodeCLIs([]string{loose, first, second})
	if found[cliworker.Claude] != filepath.Join(first, "claude") {
		t.Errorf("claude: %q", found[cliworker.Claude])
	}
	if found[cliworker.Codex] != filepath.Join(second, "codex") {
		t.Errorf("codex: %q", found[cliworker.Codex])
	}
	if p, ok := found[cliworker.Grok]; ok {
		t.Errorf("grok found in a world-writable folder: %q", p)
	}
}

func TestTheSearchedFoldersComeFromTheAccountsHomeAndNeverFromTheEnvironment(t *testing.T) {
	account := t.TempDir()
	decoy := t.TempDir()
	t.Setenv("HOME", decoy)
	t.Setenv("PATH", decoy)
	was := lookupHome
	t.Cleanup(func() { lookupHome = was })
	lookupHome = func(int) (string, error) { return account, nil }

	dirs, err := NodeCLIConfig{}.searchDirs()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(account, ".local", "bin")
	if len(dirs) == 0 || dirs[0] != want {
		t.Fatalf("%v, want %s first", dirs, want)
	}
	for _, d := range dirs {
		if d == decoy || d == filepath.Join(decoy, ".local", "bin") {
			t.Errorf("the environment's folder %s is searched", d)
		}
	}

	for _, bad := range []string{"relative/home", "/home/../etc", "/home//x"} {
		lookupHome = func(int) (string, error) { return bad, nil }
		if _, err := (NodeCLIConfig{}).searchDirs(); err == nil {
			t.Errorf("the home %q was accepted", bad)
		}
	}

	given := []string{decoy}
	lookupHome = func(int) (string, error) { return "", os.ErrNotExist }
	if dirs, err := (NodeCLIConfig{Dirs: given}).searchDirs(); err != nil || len(dirs) != 1 || dirs[0] != decoy {
		t.Errorf("given folders: %v %v", dirs, err)
	}
}

func TestTheLinkIsGivenToTheWorkerBeforeTheFirstRequestIsServed(t *testing.T) {
	var attached atomic.Bool
	var sawAttached atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/n", func(w http.ResponseWriter, r *http.Request) {
		sawAttached.Store(attached.Load())
		_, _ = fmt.Fprint(w, "ok")
	})
	gate, node := net.Pipe()
	h := newGateHarness(t, gate)
	ended := make(chan error, 1)
	go func() {
		ended <- serveNodeTunnelsWith(t.Context(), node, mux, func(*NodeLink) {
			time.Sleep(200 * time.Millisecond)
			attached.Store(true)
		}, nil, linkLimits{})
	}()
	cc := h2Client(t, h.tunnel(1))
	if code, body := get(t, cc, "/n"); code != http.StatusOK || body != "ok" {
		t.Fatalf("%d %q", code, body)
	}
	if !sawAttached.Load() {
		t.Fatal("a request was served before the worker had the link")
	}
}

func TestTheWorkersSwitchAndFolderAreTheConfiguredOnesAndItsHealthSaysSo(t *testing.T) {
	for _, allow := range []bool{false, true} {
		state := t.TempDir()
		work := filepath.Join(t.TempDir(), "work")
		built, err := NewNodeCLIFactory(NodeCLIConfig{State: state, WorkDir: work, AllowUnprompted: allow, Dirs: []string{t.TempDir()}})(testAccount)
		if err != nil {
			t.Fatal(err)
		}
		health := built.Health(t.Context())
		if health.AllowUnprompted != allow {
			t.Errorf("the switch %v is reported as %v", allow, health.AllowUnprompted)
		}
		if health.Boot == "" {
			t.Error("the health of a built worker is empty")
		}
		if _, err := os.Stat(work); err != nil {
			t.Errorf("the configured folder was not made: %v", err)
		}
		built.Close()
	}
}

func TestTheWorkersFolderDefaultsUnderItsStateAndABadHomeRefusesTheWorker(t *testing.T) {
	state := t.TempDir()
	built, err := NewNodeCLIFactory(NodeCLIConfig{State: state, Dirs: []string{t.TempDir()}})(testAccount)
	if err != nil {
		t.Fatal(err)
	}
	defer built.Close()
	if _, err := os.Stat(filepath.Join(state, "work")); err != nil {
		t.Errorf("the default folder is not under the state directory: %v", err)
	}

	was := lookupHome
	t.Cleanup(func() { lookupHome = was })
	lookupHome = func(int) (string, error) { return "relative", nil }
	if _, err := NewNodeCLIFactory(NodeCLIConfig{State: t.TempDir()})(testAccount); err == nil {
		t.Error("a worker was built for a relative home")
	}
}

func TestAProgramReplacedAfterTheNodeStartedIsNotRunOrReported(t *testing.T) {
	dir := t.TempDir()
	program := writeProgram(t, dir, "claude", 0o755)
	built, err := NewNodeCLIFactory(NodeCLIConfig{State: t.TempDir(), Dirs: []string{dir}})(testAccount)
	if err != nil {
		t.Fatal(err)
	}
	defer built.Close()
	if !built.worker.Available(cliworker.Claude) {
		t.Fatal("a closed program in a closed folder is not available")
	}
	if err := os.Chmod(program, 0o777); err != nil {
		t.Fatal(err)
	}
	if built.worker.Available(cliworker.Claude) {
		t.Fatal("a program that became writable by others is still run")
	}
}

func TestALinkRetargetedAfterTheNodeStartedIsNotRunOrReported(t *testing.T) {
	closed := t.TempDir()
	loose := t.TempDir()
	if err := os.Chmod(loose, 0o775); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(loose, 0o700) })
	target := writeProgram(t, closed, "claude-real", 0o755)
	looseTarget := writeProgram(t, loose, "claude-real", 0o755)
	links := t.TempDir()
	link := filepath.Join(links, "claude")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	built, err := NewNodeCLIFactory(NodeCLIConfig{State: t.TempDir(), Dirs: []string{links}})(testAccount)
	if err != nil {
		t.Fatal(err)
	}
	defer built.Close()
	if !built.worker.Available(cliworker.Claude) {
		t.Fatal("a link to a closed program is not available")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(looseTarget, link); err != nil {
		t.Fatal(err)
	}
	if built.worker.Available(cliworker.Claude) {
		t.Fatal("a link retargeted into a folder others can write is still run")
	}
}

func TestAProgramOfAnotherUserIsNotTrusted(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root's own files are trusted whoever the node runs as")
	}
	path := writeProgram(t, t.TempDir(), "claude", 0o755)
	if _, ok := trustedNodeCLI(path); !ok {
		t.Fatal("the node's own program is not trusted")
	}
	was := effectiveUID
	t.Cleanup(func() { effectiveUID = was })
	effectiveUID = func() int { return os.Geteuid() + 1 }
	if _, ok := trustedNodeCLI(path); ok {
		t.Error("a program of a user who is neither root nor the node's is trusted")
	}
}

func TestTheAccountsHomeIsLookedUpByTheEffectiveUID(t *testing.T) {
	was, wasHome := effectiveUID, lookupHome
	t.Cleanup(func() { effectiveUID, lookupHome = was, wasHome })
	effectiveUID = func() int { return 4242 }
	asked := -1
	lookupHome = func(uid int) (string, error) {
		asked = uid
		return t.TempDir(), nil
	}
	if _, err := (NodeCLIConfig{}).searchDirs(); err != nil {
		t.Fatal(err)
	}
	if asked != 4242 {
		t.Errorf("the home of user %d was looked up, not the effective user's", asked)
	}
}

func TestTheProgramRunIsTheResolvedOneAndNotALinkThatCouldBeRetargeted(t *testing.T) {
	closed := t.TempDir()
	target := writeProgram(t, closed, "claude-real", 0o755)
	links := t.TempDir()
	link := filepath.Join(links, "claude")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	trust := NodeCLIConfig{State: t.TempDir(), Dirs: []string{links}}.workerConfig([]string{links}, nil).Node.Trust
	got := trust(link)
	want, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("the checked program is %q, want the resolved %q", got, want)
	}
	if info, err := os.Lstat(got); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Errorf("the program to run is still a link: %v %v", info, err)
	}
}
