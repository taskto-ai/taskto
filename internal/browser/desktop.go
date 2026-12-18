package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	DesktopPersonalIdle = 30 * time.Minute
	defaultDesktopPath  = "/usr/local/bin:/usr/bin:/bin"
)

var (
	ErrNoLiveView = errors.New("this browser runs on the person's own screen: there is no live view")
	ErrNoDisplay  = errors.New("no desktop session was found on this computer")
	ErrRoot       = errors.New("a browser is never started as root")
	ErrUnfiltered = errors.New("this browser starts only behind the network filter")
)

func elevatedCredentials(uid, euid int) bool { return uid == 0 || euid == 0 || uid != euid }

var credentialIDs = func() (int, int) { return os.Getuid(), os.Geteuid() }

func elevatedNow() bool { return elevatedCredentials(credentialIDs()) }

var runningAsRoot = elevatedNow

var displayVariables = []string{"DISPLAY", "XAUTHORITY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR"}

var displaySelectors = []string{"DISPLAY", "WAYLAND_DISPLAY"}

type DesktopHost struct {
	State     string
	StateRoot *os.Root
	Chrome    string
	Locate    func() string
	Path      string
	Grace     time.Duration
	Display   func() ([]string, error)
	Filtered  bool

	located sync.Once
	found   string

	mu   sync.Mutex
	held map[Kind]*launch
}

func (d *DesktopHost) path() string {
	if d.Path != "" {
		return d.Path
	}
	return defaultDesktopPath
}

func (d *DesktopHost) chrome() string {
	if d.Chrome == "" && d.Locate != nil {
		d.located.Do(func() { d.found = d.Locate() })
		return d.found
	}
	return d.Chrome
}

func (d *DesktopHost) VerifyAllowance() time.Duration { return chromeVerifyAllowance }

func (d *DesktopHost) Bin(prog Program) string {
	if prog == Chromium {
		return d.chrome()
	}
	return ""
}

func (d *DesktopHost) CanShow() bool {
	_, err := d.displayEnv()
	return err == nil
}

func (d *DesktopHost) displayEnv() ([]string, error) {
	if d.Display == nil {
		return nil, ErrNoDisplay
	}
	env, err := d.Display()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoDisplay, err)
	}
	if len(env) == 0 {
		if displayNeedsVariable {
			return nil, ErrNoDisplay
		}
		return env, nil
	}
	selected := false
	for _, kv := range env {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || !slices.Contains(displayVariables, name) || value == "" || strings.ContainsRune(value, 0) {
			return nil, fmt.Errorf("%w: unexpected variable", ErrNoDisplay)
		}
		selected = selected || slices.Contains(displaySelectors, name)
	}
	if !selected {
		return nil, fmt.Errorf("%w: no display is named", ErrNoDisplay)
	}
	return env, nil
}

func DesktopCommand(p Paths, kind Kind, bin, path string, display, netFlags []string) (argv, env []string) {
	profile := p.Profile()
	if kind == Testing {
		profile = p.Testing()
	}
	env = []string{"PATH=" + path, "HOME=" + p.Home(), "TMPDIR=" + p.Tmp(), "LANG=C.UTF-8"}
	argv = []string{bin,
		"--user-data-dir=" + profile,
		"--remote-debugging-pipe",
		"--no-first-run",
		"--no-default-browser-check",
		fmt.Sprintf("--window-size=%d,%d", ScreenWidth, ScreenHeight),
	}
	if kind == Testing {
		argv = append(argv, "--password-store=basic", "--headless")
	} else {
		argv = append(argv, "--window-position=0,0")
		env = append(env, display...)
	}
	argv = append(argv, platformChromeFlags...)
	argv = append(argv, netFlags...)
	return append(argv, "about:blank"), env
}

func (d *DesktopHost) prepare(kind Kind) (*os.Root, Paths, error) {
	br, p, err := d.openState(kind)
	if err != nil {
		return nil, p, err
	}
	if err := requireNamed(br, p); err != nil {
		br.Close()
		return nil, p, err
	}
	if kind == Testing {
		if err = privateDir(br, "testing"); err == nil {
			if err = clearProfileLocks(br, "testing"); err == nil {
				if err = br.RemoveAll("testing"); err == nil {
					err = privateDir(br, "testing/Default")
				}
			}
		}
	} else {
		err = clearProfileLocks(br, "profile")
	}
	if err == nil {
		profile := "profile"
		if kind == Testing {
			profile = "testing"
		}
		var root *os.Root
		if root, err = br.OpenRoot(profile); err == nil {
			err = writePreferences(root)
			root.Close()
		}
	}
	if err != nil {
		br.Close()
		return nil, p, err
	}
	return br, p, nil
}

func (d *DesktopHost) Start(a cliowner.Account, spec ProcSpec, extra []*os.File) (*exec.Cmd, error) {
	switch {
	case spec.Program != Chromium || !spec.Kind.Valid() || d.chrome() == "":
		return nil, ErrUnavailable
	case !a.Valid():
		return nil, errors.New("invalid account")
	case runningAsRoot():
		return nil, ErrRoot
	case d.Filtered && !ClosedNetFlags(spec.NetFlags):
		return nil, ErrUnfiltered
	}
	var display []string
	if spec.Kind == Personal {
		var err error
		if display, err = d.displayEnv(); err != nil {
			return nil, err
		}
	}
	l, err := d.claim(spec.Kind)
	if err != nil {
		return nil, err
	}
	cmd, err := d.launch(l, spec.Kind, display, spec.NetFlags, extra)
	if err != nil {
		d.release(spec.Kind)
	}
	return cmd, err
}

func (d *DesktopHost) launch(l *launch, kind Kind, display, netFlags []string, extra []*os.File) (*exec.Cmd, error) {
	br, p, err := d.prepare(kind)
	if err != nil {
		return nil, err
	}
	defer br.Close()
	chrome, err := trustedChrome(d.chrome())
	if err != nil {
		return nil, err
	}
	if strings.Contains(chrome, "=") {
		return nil, fmt.Errorf("%s has an equals sign in its path", chrome)
	}
	argv, env := DesktopCommand(p, kind, chrome, d.path(), display, netFlags)
	return d.run(l, kind, p, argv, env, extra, func() error { return requireNamed(br, p) })
}

func (d *DesktopHost) DialVNC(context.Context, cliowner.Account) (io.ReadWriteCloser, error) {
	return nil, ErrNoLiveView
}

func (d *DesktopHost) Purge(cliowner.Account) error { return nil }
