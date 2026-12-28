package privcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const OverrideFlag = "unsafe-privileged-agents"

type Process struct {
	UID, EUID func() int
	Path      string
	Timeout   time.Duration
	Standard  []string

	Docker      func() (bool, error)
	OwnedByRoot func(string) error
}

var escalators = []string{"sudo", "doas"}

var (
	ErrToken           = errors.New("the Windows token is privileged or could not be verified")
	ErrPolicy          = errors.New("cannot verify the Windows elevation policy")
	ErrDisabledUAC     = errors.New("the Windows UAC policy is disabled")
	ErrSilentElevation = errors.New("the Windows policy permits elevation without a prompt")
)

var errUnfinished = errors.New("the check for a passwordless `sudo` or `doas` did not finish")

func (p Process) Problems(ctx context.Context) []string {
	problems, unfinished := p.Check(ctx)
	if unfinished != nil {
		problems = append(problems, unfinished.Error()+", so it can't be ruled out; try again")
	}
	return problems
}

func (p Process) Check(ctx context.Context) (problems []string, unfinished error) {
	problems, _, unfinished = p.probe(ctx, nil, func(bin, listing string) string {
		if !passwordlessSudoListing(listing) {
			return ""
		}
		return fmt.Sprintf("`sudo -n -l` lists rules without a password (%s): some command runs as root without one; remove the NOPASSWD rules for this user", bin)
	})
	return problems, unfinished
}

type asker func(bin string, args ...string) (output string, succeeded bool, unfinished error)

func (p Process) probe(ctx context.Context, remembered func(name, bin string, ask asker) bool, judge func(bin, listing string) string) (problems []string, lasting bool, unfinished error) {
	uid, euid := os.Getuid, os.Geteuid
	if p.UID != nil {
		uid = p.UID
	}
	if p.EUID != nil {
		euid = p.EUID
	}
	path := p.Path
	if path == "" {
		path = os.Getenv("PATH")
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if uid() == 0 || euid() == 0 {
		return []string{"it runs as root (run it as an unprivileged account)"}, true, nil
	}
	ask := func(bin string, args ...string) (string, bool, error) {
		out, ok, err := run(ctx, timeout, bin, args...)
		if err != nil {
			unfinished = fmt.Errorf("%w (%s: %w)", errUnfinished, bin, err)
		}
		return out, ok, err
	}
	standard := p.Standard
	if standard == nil {
		standard = standardDirs
	}
	for _, name := range escalators {
		cached := false
		for _, bin := range candidates(name, path, standard) {
			if _, ok, _ := ask(bin, "-n", "true"); ok && !cached {
				problems = append(problems, fmt.Sprintf("`%s -n true` runs as root without a password (%s); if that is a cached password, run `%s -k`", name, bin, name))
				if remembered == nil || !remembered(name, bin, ask) {
					lasting = true
					break
				}
				cached = true
			}
			if name == "sudo" {
				if listing, ok, _ := ask(bin, "-n", "-l"); ok {
					if problem := judge(bin, listing); problem != "" {
						problems, lasting = append(problems, problem), true
						break
					}
				}
			}
			if name == "doas" && passwordlessDoas(accountNames()) {
				problems = append(problems, fmt.Sprintf("the doas rules have a rule that runs a command as root without a password for this user (%s); remove its `nopass` rules", bin))
				lasting = true
				break
			}
		}
	}
	return problems, lasting, unfinished
}

func run(ctx context.Context, timeout time.Duration, bin string, args ...string) (output string, succeeded bool, unfinished error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	var out bytes.Buffer
	cmd.Stdout, cmd.WaitDelay = &out, 100*time.Millisecond
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		return out.String(), true, nil
	case errors.As(err, &exit) && exit.Exited(), errors.Is(err, syscall.EACCES):
		return "", false, nil
	}
	return "", false, err
}

var standardDirs = []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin", "/usr/local/bin", "/usr/local/sbin", "/opt/homebrew/bin"}

func candidates(name, path string, standard []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, dir := range append(filepath.SplitList(path), standard...) {
		bin := lookPath(name, dir)
		if bin == "" {
			continue
		}
		real, err := filepath.EvalSymlinks(bin)
		if err != nil {
			real = bin
		}
		if !seen[real] {
			seen[real] = true
			out = append(out, bin)
		}
	}
	return out
}

func lookPath(name, path string) string {
	for _, dir := range filepath.SplitList(path) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		bin := filepath.Join(dir, name)
		if info, err := os.Stat(bin); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return bin
		}
	}
	return ""
}

func SetuidFiles(root string, limit int, skip ...string) (found, unreadable []string, more bool, err error) {
	info, err := os.Lstat(root)
	if err != nil {
		return nil, nil, false, err
	}
	dev, ok := deviceOf(info)
	if !ok {
		return nil, nil, false, errors.New("privcheck: no device numbers on this system")
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				unreadable = append(unreadable, path)
			}
			if d != nil && d.IsDir() && path != root {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			for _, s := range skip {
				if path == s {
					return fs.SkipDir
				}
			}
			if path != root {
				if info, err := d.Info(); err == nil {
					if dv, ok := deviceOf(info); ok && dv != dev {
						return fs.SkipDir
					}
				}
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if escalates, err := hasSetuidBit(d); err != nil {
			unreadable = append(unreadable, path)
		} else if escalates {
			if limit > 0 && len(found) >= limit {
				more = true
				return fs.SkipAll
			}
			found = append(found, path)
		}
		return nil
	})
	return found, unreadable, more, err
}

func hasSetuidBit(d fs.DirEntry) (bool, error) {
	info, err := d.Info()
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode()&(fs.ModeSetuid|fs.ModeSetgid) != 0, nil
}

func Enforce(what string, problems []string, override bool) error {
	if len(problems) == 0 {
		return nil
	}
	msg := fmt.Sprintf("%s must not be able to act as root: %s", what, strings.Join(problems, "; "))
	if override {
		slog.Warn(msg + " (allowed by -" + OverrideFlag + ", for development only)")
		return nil
	}
	return fmt.Errorf("%s. See docs/agent-safety.md, or set -%s for development only", msg, OverrideFlag)
}
