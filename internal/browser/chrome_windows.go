package browser

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winproc"
	"taskto.ai/taskto/internal/winsec"
)

func WindowsChrome(explicit string) (string, error) {
	sid, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		return "", ErrNoChrome
	}
	candidates := []string{explicit}
	if explicit == "" {
		candidates = nil
		for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86, windows.FOLDERID_LocalAppData} {
			if dir, err := windows.KnownFolderPath(id, 0); err == nil {
				candidates = append(candidates, filepath.Join(dir, "Google", "Chrome", "Application", "chrome.exe"))
			}
		}
	}
	for _, candidate := range candidates {
		if underWorkingDirectory(candidate) {
			continue
		}
		if err := winsec.WithProgram(candidate, sid, func() error { return nil }); err == nil {
			return candidate, nil
		}
	}
	return "", ErrNoChrome
}

type WindowsBrowser struct {
	guard   *Guard
	client  *cdp
	tree    *winproc.Tree
	lock    *os.File
	read    *os.File
	cleanup func() error
	once    sync.Once
	err     error
}

func (b *WindowsBrowser) Close() error {
	b.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = b.client.Call(ctx, "", "Browser.close", nil, nil)
		b.err = b.tree.Stop(2 * time.Second)
		if b.err == nil {
			_, b.err = b.tree.Wait()
		}
		_ = b.client.Close()
		_ = b.read.Close()
		_ = b.guard.filter.Close()
		b.err = errors.Join(b.err, b.cleanup(), b.lock.Close())
	})
	return b.err
}

func StartWindowsChrome(ctx context.Context, state, explicit string, kind Kind) (*WindowsBrowser, error) {
	if err := privcheck.CheckNode(windows.GetCurrentProcessToken()); err != nil {
		return nil, err
	}
	return startWindowsChrome(ctx, state, explicit, kind)
}

var testProfileName = regexp.MustCompile(`^test-[A-Z2-7]{26}$`)

func clearTestProfiles(root *os.Root, private winsec.Private) error {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !testProfileName.MatchString(entry.Name()) {
			continue
		}
		if err := private.CheckDir(filepath.Join(root.Name(), entry.Name())); err != nil {
			return err
		}
		if err := root.RemoveAll(entry.Name()); err != nil {
			return err
		}
	}
	return nil
}

func startWindowsChrome(ctx context.Context, state, explicit string, kind Kind) (*WindowsBrowser, error) {
	if !kind.Valid() {
		return nil, ErrUnavailable
	}
	if kind != Testing {
		return nil, ErrNoDisplay
	}
	program, err := WindowsChrome(explicit)
	if err != nil {
		return nil, err
	}
	owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		return nil, err
	}
	private := winsec.Private{Owner: owner}
	if err := private.CheckDir(state); err != nil {
		return nil, err
	}
	paths := Paths{Root: filepath.Join(state, "browser")}
	if err := private.EnsureDir(paths.Root); err != nil {
		return nil, err
	}
	lock, err := private.Lock(paths.Root, "testing.lock")
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, ErrBrowserInUse
	}
	if err != nil {
		return nil, err
	}
	var keep bool
	defer func() {
		if !keep {
			_ = lock.Close()
		}
	}()
	root, err := os.OpenRoot(paths.Root)
	if err != nil {
		return nil, err
	}
	if err := clearTestProfiles(root, private); err != nil {
		_ = root.Close()
		return nil, err
	}
	run := "test-" + rand.Text()
	paths.Root = filepath.Join(paths.Root, run)
	cleanup := func() error {
		defer root.Close()
		if err := private.CheckDir(paths.Root); err != nil {
			return err
		}
		return root.RemoveAll(run)
	}
	if err := private.EnsureDir(paths.Root); err != nil {
		_ = root.Close()
		return nil, err
	}
	defer func() {
		if !keep {
			_ = cleanup()
		}
	}()
	for _, dir := range []string{paths.Tmp(), paths.Testing()} {
		if err := private.EnsureDir(dir); err != nil {
			return nil, err
		}
	}
	filter, err := StartFilter(FilterConfig{})
	if err != nil {
		return nil, err
	}
	defer func() {
		if !keep {
			_ = filter.Close()
		}
	}()
	flags := filter.ChromeFlags()
	if !ClosedNetFlags(flags) {
		return nil, ErrUnfiltered
	}
	input, write, err := private.Pipe()
	if err != nil {
		return nil, err
	}
	defer input.Close()
	defer func() {
		if !keep {
			_ = write.Close()
		}
	}()
	read, output, err := private.Pipe()
	if err != nil {
		return nil, err
	}
	defer output.Close()
	defer func() {
		if !keep {
			_ = read.Close()
		}
	}()
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer null.Close()
	argv, _ := DesktopCommand(paths, kind, program, "", nil, flags)
	args := slices.DeleteFunc(argv[1:], func(arg string) bool { return arg == "--remote-debugging-pipe" })
	args = append([]string{"--disable-background-networking", "--disable-sync", "--disable-extensions"}, args...)
	cmd := winproc.Command{
		Environment: winproc.Environment{Program: program, Temp: paths.Tmp()}, Dir: paths.Root, Args: args,
		Stdio: [3]*os.File{null, null, null}, ChromePipes: [2]*os.File{input, output},
		Limits: winproc.Limits{Memory: 2 << 30, Processes: 64},
	}
	tree, err := cmd.Start()
	if err != nil {
		return nil, err
	}
	_ = input.Close()
	_ = output.Close()
	guard := NewGuard(filter)
	client := guard.Connect(write, read)
	boot, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := guard.Install(boot); err != nil {
		_ = client.Close()
		return nil, errors.Join(err, tree.Stop(0))
	}
	b := &WindowsBrowser{guard: guard, client: client, tree: tree, lock: lock, read: read, cleanup: cleanup}
	keep = true
	go func() {
		select {
		case <-ctx.Done():
		case <-client.Done():
		}
		_ = b.Close()
	}()
	return b, nil
}
