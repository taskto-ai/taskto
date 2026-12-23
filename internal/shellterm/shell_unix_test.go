//go:build linux || darwin

package shellterm

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/ptyio"
)

func TestTheShellHasExactlyTheClosedEnvironment(t *testing.T) {
	for _, name := range []string{"TASKTO_TEST_SECRET", "ANTHROPIC_API_KEY", "CLAUDE_CONFIG_DIR", "LD_PRELOAD_NOT", "SSH_AUTH_SOCK"} {
		t.Setenv(name, "planted")
	}
	shell := probeShell(t)
	e := newEngine(t, func(c *Config) { c.Account.Shell = shell })
	report := probed(t, openHome(t, e))
	want := []string{
		"HOME=" + e.cfg.Account.Home, "USER=person", "LOGNAME=person", "SHELL=" + shell,
		"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "TERM=xterm-256color", "TMPDIR=/tmp",
	}
	slices.Sort(want)
	slices.Sort(report.Env)
	if !slices.Equal(report.Env, want) {
		t.Fatalf("the shell's environment is\n%q\nwant\n%q", report.Env, want)
	}
	if !slices.Equal(report.Argv, []string{"-probe"}) {
		t.Fatalf("the shell was started as %q, not as a login shell with no argument", report.Argv)
	}
}

func TestTheShellInheritsNoDescriptor(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	planted, err := unix.FcntlInt(r.Fd(), unix.F_DUPFD, plantedFD)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(planted)
	e := newEngine(t, func(c *Config) { c.Account.Shell = probeShell(t) })
	if report := probed(t, openHome(t, e)); len(report.Descriptors) != 0 {
		t.Fatalf("the shell has the descriptors %v besides its terminal (%d was planted)", report.Descriptors, planted)
	}
}

func TestRootIsRefused(t *testing.T) {
	t.Parallel()
	for _, ids := range [][2]int{{0, 0}, {0, 1000}, {1000, 0}} {
		if err := refuseRoot(ids[0], ids[1]); !errors.Is(err, ErrRoot) {
			t.Errorf("user %d acting as %d: %v", ids[0], ids[1], err)
		}
	}
	if err := refuseRoot(1000, 1000); err != nil {
		t.Fatal(err)
	}
	e := newEngine(t, nil)
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	e.guard = func() error { return refuseRoot(1000, 0) }
	if _, err := e.Open(t.Context(), folder, Command{}, testSize); !errors.Is(err, ErrRoot) {
		t.Fatalf("an engine running as root: %v", err)
	}
}

func TestAShellThatExitsAtOnceStillStartedAndEnded(t *testing.T) {
	t.Parallel()
	for _, shell := range []string{"/usr/bin/true", "/usr/bin/false"} {
		e := newEngine(t, func(c *Config) { c.Account.Shell = shell })
		for range 10 {
			term := openHome(t, e)
			<-term.Done()
			if term.Reason() != Exited {
				t.Fatalf("%s: %q", shell, term.Reason())
			}
		}
	}
}

func TestAProgramThatIsNotThereIsAFailedStart(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*Config){
		"shell":  func(c *Config) { c.Account.Shell = "/none/sh" },
		"helper": func(c *Config) { c.Exe = "/none/taskto" },
	} {
		e := newEngine(t, change)
		folder, err := OpenHome(e.cfg.Account)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Open(t.Context(), folder, Command{}, testSize); !errors.Is(err, ErrStart) || e.open != 0 {
			t.Errorf("no %s: %v, %d places taken", name, err, e.open)
		}
		_ = folder.Close()
	}
}

func TestTheShellMakesFilesAsALoginDoes(t *testing.T) {
	before := unix.Umask(0o077)
	defer unix.Umask(before)
	e := newEngine(t, func(c *Config) { c.Account.Shell = probeShell(t) })
	if report := probed(t, openHome(t, e)); report.Umask != 0o022 {
		t.Fatalf("the shell's umask is %#o", report.Umask)
	}
}

func TestTheShellStartsInTheFolderAndCanLeaveIt(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	path := filepath.Join(realDir(t), "work")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(path, func(*os.Root) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	term := openIn(t, e, folder)
	typeIn(t, term, `echo "in=$(pwd -P)="; cd ..; echo "out=$(pwd -P)="; exit`)
	out := readAll(t, term)
	if !strings.Contains(out, "in="+path+"=") || !strings.Contains(out, "out="+filepath.Dir(path)+"=") {
		t.Fatalf("output %q", out)
	}
}

func TestAFolderSwappedAfterItWasAdmittedIsNeverReplacedByAnother(t *testing.T) {
	t.Parallel()
	e := newEngine(t, func(c *Config) { c.Account.Shell = probeShell(t) })
	base := realDir(t)
	path, moved := filepath.Join(base, "work"), filepath.Join(base, "moved")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(path, func(*os.Root) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	if err := errors.Join(os.Rename(path, moved), os.Mkdir(path, 0o700)); err != nil {
		t.Fatal(err)
	}
	if report := probed(t, openIn(t, e, folder)); report.Dir != moved {
		t.Fatalf("the shell started in %q, not in the admitted folder, now %q", report.Dir, moved)
	}
}

func TestAMissingFolderIsRefusedAndStartsNothing(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	base := realDir(t)
	allow := func(*os.Root) error { return nil }
	if _, err := OpenFolder(filepath.Join(base, "none"), allow); !errors.Is(err, ErrFolderGone) {
		t.Fatalf("a folder that never was: %v", err)
	}
	path := filepath.Join(base, "work")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(path, allow)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]*Folder{"removed after it was opened, with another in its place": folder, "none": nil, "empty": {}} {
		if _, err := e.Open(t.Context(), f, Command{}, testSize); !errors.Is(err, ErrFolderGone) {
			t.Errorf("a folder %s: %v", name, err)
		}
	}
	if running := e.Running(); len(running) != 0 || e.open != 0 {
		t.Fatalf("%d terminals run and %d places are taken", len(running), e.open)
	}
}

func TestAFolderNobodyAdmittedIsRefused(t *testing.T) {
	t.Parallel()
	dir := realDir(t)
	if _, err := OpenFolder(dir, nil); !errors.Is(err, ErrFolderGone) {
		t.Fatalf("with no check: %v", err)
	}
	if _, err := OpenFolder(dir, func(*os.Root) error { return errors.New("no") }); !errors.Is(err, ErrFolderGone) {
		t.Fatalf("refused by the check: %v", err)
	}
}

func TestAHomeOfAnotherAccountIsRefused(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("everything here belongs to root")
	}
	if _, err := OpenHome(Account{Name: "person", Home: "/usr", Shell: "/bin/sh"}); !errors.Is(err, ErrFolderGone) {
		t.Fatal(err)
	}
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func clocked(t *testing.T) (*Engine, *fakeClock) {
	t.Helper()
	clock := &fakeClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	return newEngine(t, func(c *Config) { c.Now, c.Check = clock.Now, 5*time.Millisecond }), clock
}

func endsFor(t *testing.T, term *Terminal, want Reason) {
	t.Helper()
	select {
	case <-term.Done():
	case <-time.After(15 * time.Second):
		t.Fatalf("the terminal did not end, want %q", want)
	}
	if got := term.Reason(); got != want {
		t.Fatalf("the terminal ended for %q, want %q", got, want)
	}
	if _, _, err := term.Read(t.Context(), 0); !errors.Is(err, ErrEnded) {
		t.Fatalf("its output can still be read: %v", err)
	}
	if alive(term.shellForTest(t)) {
		t.Fatal("its shell still runs")
	}
}

func staysOpen(t *testing.T, term *Terminal) {
	t.Helper()
	select {
	case <-term.Done():
		t.Fatalf("the terminal ended for %q", term.Reason())
	case <-time.After(100 * time.Millisecond):
	}
}

func (t *Terminal) shellForTest(tb testing.TB) int {
	tb.Helper()
	pid, ok := shells.Load(t.id)
	if !ok {
		tb.Fatal("the shell's number was not learnt")
	}
	return pid.(int)
}

var shells sync.Map

func learnShell(t *testing.T, term *Terminal) {
	t.Helper()
	path := filepath.Join(realDir(t), "shell")
	typeIn(t, term, "echo $$ > "+path+".tmp; tr -d '\\n' < "+path+".tmp > "+path+".pid; mv "+path+".pid "+path)
	shells.Store(term.id, pidIn(t, path))
}

func TestATerminalWithNoInputEndsAfterThirtyMinutes(t *testing.T) {
	t.Parallel()
	e, clock := clocked(t)
	term := openHome(t, e)
	learnShell(t, term)
	clock.add(IdleLimit - time.Second)
	staysOpen(t, term)
	typeIn(t, term, "echo still here")
	clock.add(IdleLimit - time.Second)
	staysOpen(t, term)
	clock.add(time.Second)
	endsFor(t, term, Idle)
}

func TestATerminalInUseEndsAfterEightHours(t *testing.T) {
	t.Parallel()
	e, clock := clocked(t)
	term := openHome(t, e)
	learnShell(t, term)
	step := IdleLimit / 2
	for used := time.Duration(0); used < TotalLimit-step; used += step {
		clock.add(step)
		typeIn(t, term, ":")
	}
	staysOpen(t, term)
	clock.add(step)
	endsFor(t, term, Expired)
}

func TestTimeASleepingComputerDidNotCountStillEndsATerminal(t *testing.T) {
	t.Parallel()
	opened := at(time.Now())
	if strings.Contains(opened.wall.String(), "m=") {
		t.Fatal("the wall time also carries the clock that stops while the computer sleeps")
	}
	slept := moment{awake: opened.awake.Add(time.Minute), wall: opened.wall.Add(TotalLimit)}
	setBack := moment{awake: opened.awake.Add(TotalLimit), wall: opened.wall.Add(-time.Hour)}
	for name, now := range map[string]moment{"a sleep": slept, "a clock set back": setBack} {
		if got := now.since(opened); got != TotalLimit {
			t.Errorf("after %s %v counts as %v", name, TotalLimit, got)
		}
	}
}

func TestOnlyFourTerminalsAreOpenAtOnce(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	var open []*Terminal
	for range MaxOpen {
		open = append(open, openHome(t, e))
	}
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	if _, err := e.Open(t.Context(), folder, Command{}, testSize); !errors.Is(err, ErrLimit) {
		t.Fatalf("a fifth terminal: %v", err)
	}
	if len(e.Running()) != MaxOpen {
		t.Fatalf("%d terminals run", len(e.Running()))
	}
	open[0].End(Closed)
	openIn(t, e, folder)
}

func TestATerminalThatEndsByItselfKeepsItsLastOutputForAWhile(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	term := openHome(t, e)
	typeIn(t, term, "printf 'last-%s\\n' words; exit 3")
	if out := readAll(t, term); !strings.Contains(out, "last-words") {
		t.Fatalf("output %q", out)
	}
	<-term.Done()
	if term.Reason() != Exited {
		t.Fatalf("reason %q", term.Reason())
	}
	if kept, ok := e.Get(term.ID()); !ok || kept != term || len(e.Running()) != 0 {
		t.Fatal("the ended terminal can't be asked about")
	}
	if _, err := term.Input([]byte("x")); !errors.Is(err, ErrEnded) {
		t.Fatalf("typing into it: %v", err)
	}
	if err := term.Resize(testSize); !errors.Is(err, ErrEnded) {
		t.Fatalf("resizing it: %v", err)
	}
	term.End(Closed)
	if _, _, err := term.Read(t.Context(), 0); !errors.Is(err, ErrEnded) || term.Reason() != Exited {
		t.Fatalf("after it was closed: %v, %q", err, term.Reason())
	}
	e.forget(term)
	if _, ok := e.Get(term.ID()); ok {
		t.Fatal("it was not forgotten")
	}
}

func TestOnlyAFewEndedTerminalsAreKept(t *testing.T) {
	t.Parallel()
	e := newEngine(t, func(c *Config) { c.Account.Shell = probeShell(t) })
	for range MaxOpen + 2 {
		<-openHome(t, e).Done()
	}
	if len(e.terminals) != MaxOpen || len(e.ended) != MaxOpen {
		t.Fatalf("%d terminals and %d ended ones are kept", len(e.terminals), len(e.ended))
	}
}

func TestAnEndedTerminalShowsNothingMoreAndWakesItsReader(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	term := openHome(t, e)
	typeIn(t, term, "printf 'shown-%s\\n' once")
	readUntil(t, term, "shown-once")
	term.mu.Lock()
	end := term.end
	term.mu.Unlock()
	waiting := make(chan error, 1)
	go func() {
		pos := end
		for {
			start, data, err := term.Read(context.Background(), pos)
			if err != nil {
				waiting <- err
				return
			}
			pos = start + int64(len(data))
		}
	}()
	term.End("revoked")
	if err := <-waiting; !errors.Is(err, ErrEnded) {
		t.Fatalf("the waiting reader got %v", err)
	}
	if term.Reason() != "revoked" {
		t.Fatalf("reason %q", term.Reason())
	}
	if len(bytes.Trim(term.history, "\x00")) != 0 {
		t.Fatal("what was shown is still in memory")
	}
}

func TestAResizeReachesTheShellAndBadSizesAreRefused(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	term := openHome(t, e)
	if err := term.Resize(ptyio.Size{Cols: 1001, Rows: 1}); !errors.Is(err, ptyio.ErrSize) {
		t.Fatal(err)
	}
	if err := term.Resize(ptyio.Size{Cols: 123, Rows: 45}); err != nil {
		t.Fatal(err)
	}
	typeIn(t, term, "stty size")
	readUntil(t, term, "45 123")
}

func TestInputHasALimit(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	term := openHome(t, e)
	for _, size := range []int{0, ptyio.Chunk + 1} {
		if _, err := term.Input(make([]byte, size)); !errors.Is(err, ErrInput) {
			t.Errorf("%d bytes: %v", size, err)
		}
	}
}

func TestNothingTypedOrShownIsLogged(t *testing.T) {
	var log lockedBuffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(before)
	e := newEngine(t, func(c *Config) { c.Scope = "/bin/false" })
	term := openHome(t, e)
	typeIn(t, term, "printf 'shown-%s\\n' marker; : typed-marker")
	readUntil(t, term, "shown-marker")
	term.End(Closed)
	if _, err := e.Open(t.Context(), nil, Command{}, testSize); err == nil || strings.Contains(err.Error(), "marker") {
		t.Fatalf("err %v", err)
	}
	text := log.String()
	if text == "" {
		t.Fatal("the log was not captured: the refused scope is not in it")
	}
	for _, secret := range []string{"marker", e.cfg.Account.Home, "printf"} {
		if strings.Contains(text, secret) {
			t.Fatalf("%q is in the log:\n%s", secret, text)
		}
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestAClosedEngineOpensNothingAndLeavesNothing(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	var opening sync.WaitGroup
	for range MaxOpen {
		opening.Go(func() {
			if term, err := e.Open(context.Background(), folder, Command{}, testSize); err == nil {
				<-term.Done()
			} else if !errors.Is(err, ErrClosed) {
				t.Errorf("open: %v", err)
			}
		})
	}
	time.Sleep(5 * time.Millisecond)
	e.Close()
	opening.Wait()
	if len(e.Running()) != 0 || e.open != 0 {
		t.Fatalf("%d run, %d places taken", len(e.Running()), e.open)
	}
	if _, err := e.Open(t.Context(), folder, Command{}, testSize); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

func TestEndingAllReachesATerminalThatIsStillOpeningAndOnesThatEnded(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	past := openHome(t, e)
	typeIn(t, past, "printf 'shown-%s\\n' once; exit")
	readUntil(t, past, "shown-once")
	<-past.Done()
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	for i := range 10 {
		opened := make(chan *Terminal, 1)
		go func() {
			term, err := e.Open(context.Background(), folder, Command{}, testSize)
			if err != nil && !errors.Is(err, ErrClosed) {
				t.Errorf("open: %v", err)
			}
			opened <- term
		}()
		eventually(t, "the opening to begin", func() bool {
			e.mu.Lock()
			defer e.mu.Unlock()
			return e.open == 1
		})
		time.Sleep(time.Duration(i) * time.Millisecond)
		e.EndAll("off")
		if running := e.Running(); len(running) != 0 {
			t.Fatal("a terminal that was opening outlived the end of all")
		}
		if term := <-opened; term != nil {
			<-term.Done()
		}
	}
	if _, _, err := past.Read(t.Context(), 0); !errors.Is(err, ErrEnded) {
		t.Fatalf("an ended terminal's output is still readable: %v", err)
	}
	openIn(t, e, folder)
}

func TestInputThatWasOnlyPartlyTakenSaysHowMuch(t *testing.T) {
	t.Parallel()
	master, err := ptyio.OpenMaster()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	peer, err := ptyio.OpenPeer(master)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if out, err := rawMode(peer); err != nil {
		t.Fatalf("stty: %v %s", err, out)
	}
	term := &Terminal{engine: newEngine(t, nil), process: &process{screen: tty{master}}}
	total := 0
	for range 8 {
		n, err := term.Input(make([]byte, ptyio.Chunk))
		total += n
		if err != nil {
			if n == ptyio.Chunk || total == 0 {
				t.Fatalf("%d bytes were taken of %d, with %v", n, ptyio.Chunk, err)
			}
			return
		}
	}
	t.Fatal("a terminal nobody reads took everything")
}

func rawMode(peer *os.File) ([]byte, error) {
	cmd := exec.Command("stty", "raw", "-echo")
	cmd.Stdin = peer
	return cmd.CombinedOutput()
}

func TestTheAccountComesFromTheSystem(t *testing.T) {
	t.Parallel()
	a, err := LookupAccount(t.Context())
	if err != nil {
		t.Skipf("this account is not in the user database: %v", err)
	}
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != u.Username || a.Home != u.HomeDir || !filepath.IsAbs(a.Shell) {
		t.Fatalf("account %+v, user %+v", a, u)
	}
}

func TestAnAccountsEntryIsReadStrictly(t *testing.T) {
	t.Parallel()
	uid := 501
	for entry, want := range map[string]Account{
		"ana:x:501:20:Ana:/home/ana:/bin/zsh\n":                              {"ana", "/home/ana", "/bin/zsh"},
		"bo:x:500:20::/home/bo:/bin/sh\nana:x:501:20::/home/ana:\n":          {"ana", "/home/ana", "/bin/sh"},
		"ana:********:501:20::0:0:Ana Silva:/Users/ana:/opt/homebrew/fish\n": {"ana", "/Users/ana", "/opt/homebrew/fish"},
	} {
		if got, err := parseAccount(entry, uid); err != nil || got != want {
			t.Errorf("%q: %+v, %v", entry, got, err)
		}
	}
	for _, entry := range []string{"", "ana:x:501\n", "ana:x:1501:20::/home/ana:/bin/sh\n", "ana:x:501:20::home:/bin/sh\n", "ana:x:501:20::/home/ana:sh\n", ":x:" + strconv.Itoa(uid) + ":20::/home/ana:/bin/sh\n"} {
		if got, err := parseAccount(entry, uid); !errors.Is(err, ErrAccount) {
			t.Errorf("%q: %+v, %v", entry, got, err)
		}
	}
}
