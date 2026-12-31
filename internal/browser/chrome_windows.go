package browser

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/cliowner"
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
	read    *os.File
	cleanup func() error
	once    sync.Once
	err     error
}

func (b *WindowsBrowser) Close() error {
	b.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		force := context.AfterFunc(ctx, func() { _ = b.tree.Stop(0) })
		_ = b.client.Call(ctx, "", "Browser.close", nil, nil)
		force()
		b.err = b.tree.Stop(2 * time.Second)
		if b.err == nil {
			_, b.err = b.tree.Wait()
		}
		_ = b.client.Close()
		_ = b.read.Close()
		_ = b.guard.filter.Close()
		b.err = errors.Join(b.err, b.cleanup())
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
	b, err := launchWindowsChrome(ctx, state, explicit, kind, cliowner.Account{}, FilterConfig{})
	if err != nil {
		return nil, err
	}
	go func() {
		select {
		case <-ctx.Done():
		case <-b.client.Done():
		}
		_ = b.Close()
	}()
	return b, nil
}

func launchWindowsChrome(ctx context.Context, state, explicit string, kind Kind, pin cliowner.Account, rules FilterConfig) (*WindowsBrowser, error) {
	if kind == Personal && !windowsDisplay() {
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
	profile := &windowsProfile{private: private}
	var keep bool
	defer func() {
		if !keep {
			_ = profile.close()
		}
	}()
	if err := profile.prepare(state, kind, pin); err != nil {
		return nil, err
	}
	paths := profile.paths
	filter, err := StartFilter(rules)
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
	args = append([]string{"--disable-background-networking", "--disable-sync", "--disable-extensions", "--profile-directory=Default"}, args...)
	cmd := winproc.Command{
		Environment: winproc.Environment{Program: program, Temp: paths.Tmp()}, Dir: paths.Root, Args: args,
		Stdio: [3]*os.File{null, null, null}, ChromePipes: [2]*os.File{input, output},
		Limits: winproc.Limits{Memory: 2 << 30, Processes: 64},
	}
	if kind == Personal && !windowsDisplay() {
		return nil, ErrNoDisplay
	}
	if !chromePolicySafe(program, readBrowserPolicy) {
		return nil, ErrUnfiltered
	}
	if err := ctx.Err(); err != nil {
		return nil, err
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
	interrupt := context.AfterFunc(boot, func() { _ = tree.Stop(0) })
	defer interrupt()
	if err := guard.Install(boot); err != nil {
		_ = client.Close()
		return nil, errors.Join(err, tree.Stop(0))
	}
	if err := client.Call(boot, "", "Browser.setDownloadBehavior", map[string]string{"behavior": "allow", "downloadPath": profile.downloads}, nil); err != nil {
		_ = client.Close()
		return nil, errors.Join(err, tree.Stop(0))
	}
	b := &WindowsBrowser{guard: guard, client: client, tree: tree, read: read, cleanup: profile.close}
	keep = true
	return b, nil
}

func NewWindowsNodeHandler(pin cliowner.Account, state, explicit string) (http.Handler, func(), error) {
	return NewWindowsNodeHandlerChecked(pin, state, explicit, func() error { return privcheck.CheckNode(windows.GetCurrentProcessToken()) })
}

func NewWindowsNodeHandlerChecked(pin cliowner.Account, state, explicit string, allowed func() error, opts ...NodeOption) (http.Handler, func(), error) {
	if !pin.Valid() {
		return nil, nil, ErrUnavailable
	}
	if err := allowed(); err != nil {
		return nil, nil, err
	}
	sid, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		return nil, nil, err
	}
	release, err := (winsec.Private{Owner: sid}).HoldDir(state)
	if err != nil {
		return nil, nil, err
	}
	var options nodeOptions
	for _, opt := range opts {
		opt(&options)
	}
	program, err := WindowsChrome(explicit)
	detail := ChromeDetail(err)
	var m *Manager
	host := &managedDesktop{
		available: func(kind Kind) bool {
			return program != "" && (kind == Testing || kind == Personal && windowsDisplay())
		},
		open: func(ctx context.Context, account cliowner.Account, kind Kind) (*cdp, io.Closer, error) {
			if allowed() != nil {
				return nil, nil, ErrUnavailable
			}
			rules := options.filter
			rules.own = m.Own
			b, err := launchWindowsChrome(ctx, state, program, kind, account, rules)
			if err != nil {
				if errors.Is(err, ErrBrowserInUse) {
					return nil, nil, ErrBusy
				}
				return nil, nil, ErrUnavailable
			}
			return b.client, b, nil
		},
	}
	m = newManager(Config{Max: 2}, host)
	h, err := NewNodeHandler(m, pin, func(context.Context, Kind) string {
		if program == "" {
			return "no_chrome"
		}
		return "no_display"
	}, append(opts, WithChromeDetail(func(context.Context, Kind) string { return detail }))...)
	stop := sync.OnceFunc(func() {
		m.Close()
		release()
	})
	if err != nil {
		stop()
		return nil, nil, err
	}
	return h, stop, nil
}
