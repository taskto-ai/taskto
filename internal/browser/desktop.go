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
)

var runningAsRoot = func() bool { return os.Getuid() == 0 }

var displayVariables = []string{"DISPLAY", "XAUTHORITY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR"}

var displaySelectors = []string{"DISPLAY", "WAYLAND_DISPLAY"}

type DesktopHost struct {
	State   string
	Chrome  string
	Path    string
	Display func() ([]string, error)
}

func (d *DesktopHost) path() string {
	if d.Path != "" {
		return d.Path
	}
	return defaultDesktopPath
}

func (d *DesktopHost) Bin(prog Program) string {
	if prog == Chromium {
		return d.Chrome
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
		return nil, ErrNoDisplay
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

func DesktopCommand(p Paths, kind Kind, bin, path string, display []string) (argv, env []string) {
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
	return append(argv, "about:blank"), env
}

func (d *DesktopHost) prepare(kind Kind) (*os.Root, Paths, error) {
	br, p, err := d.openState(kind)
	if err != nil {
		return nil, p, err
	}
	if kind == Testing {
		if err = privateDir(br, "testing"); err == nil {
			if err = br.RemoveAll("testing"); err == nil {
				err = privateDir(br, "testing/Default")
			}
		}
	} else {
		for _, name := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie"} {
			if err = br.Remove("profile/" + name); err != nil && !errors.Is(err, os.ErrNotExist) {
				break
			}
			err = nil
		}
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
	case spec.Program != Chromium || !spec.Kind.Valid() || d.Chrome == "":
		return nil, ErrUnavailable
	case !a.Valid():
		return nil, errors.New("invalid account")
	case runningAsRoot():
		return nil, ErrRoot
	}
	var display []string
	if spec.Kind == Personal {
		var err error
		if display, err = d.displayEnv(); err != nil {
			return nil, err
		}
	}
	br, p, err := d.prepare(spec.Kind)
	if err != nil {
		return nil, err
	}
	defer br.Close()
	chrome, err := trustedChrome(d.Chrome)
	if err != nil {
		return nil, err
	}
	argv, env := DesktopCommand(p, spec.Kind, chrome, d.path(), display)
	cmd := exec.CommandContext(context.Background(), argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Dir = p.Home()
	cmd.ExtraFiles = extra
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	NewGroup(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

func (d *DesktopHost) DialVNC(context.Context, cliowner.Account) (io.ReadWriteCloser, error) {
	return nil, ErrNoLiveView
}

func (d *DesktopHost) Clean(cliowner.Account) error {
	br, _, err := d.openState(Testing)
	if err != nil {
		return err
	}
	defer br.Close()
	if err := privateDir(br, "testing"); err != nil {
		return err
	}
	return br.RemoveAll("testing")
}

func (d *DesktopHost) Purge(cliowner.Account) error { return nil }
