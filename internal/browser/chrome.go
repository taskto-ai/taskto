package browser

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

var ErrNoChrome = errors.New("no Chrome or Chromium was found on this computer")

var chromeNames = []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"}

var chromeAppPaths = []string{
	"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	"/Applications/Chromium.app/Contents/MacOS/Chromium",
}

func FindChrome(explicit, path string) (string, error) {
	if explicit != "" {
		return trustedChrome(explicit)
	}
	var refused error
	try := func(candidate string) (string, bool) {
		bin, err := trustedChrome(candidate)
		if err != nil && refused == nil && !errors.Is(err, fs.ErrNotExist) {
			refused = fmt.Errorf("%s was not used: %w", candidate, err)
		}
		return bin, err == nil
	}
	for _, name := range chromeNames {
		for _, dir := range filepath.SplitList(path) {
			if bin, ok := try(filepath.Join(dir, name)); ok {
				return bin, nil
			}
		}
	}
	for _, app := range chromeAppPaths {
		if bin, ok := try(app); ok {
			return bin, nil
		}
	}
	if refused != nil {
		return "", fmt.Errorf("%w (%w)", ErrNoChrome, refused)
	}
	return "", ErrNoChrome
}

func trustedChrome(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("the Chrome path %q is not absolute", path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	uid, known := ownerOf(fi)
	switch {
	case !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0:
		return "", fmt.Errorf("%s is not a program", real)
	case fi.Mode().Perm()&0o022 != 0:
		return "", fmt.Errorf("%s can be changed by other users", real)
	case !known || (uid != 0 && int(uid) != processUID()):
		return "", fmt.Errorf("%s belongs to neither root nor this user", real)
	case underWorkingDirectory(real):
		return "", fmt.Errorf("%s is under the working directory", real)
	}
	return real, nil
}

func underWorkingDirectory(path string) bool {
	cwd, err := os.Getwd()
	if err == nil {
		cwd, err = filepath.EvalSymlinks(cwd)
	}
	if err != nil || cwd == filepath.Dir(cwd) {
		return false
	}
	rel, err := filepath.Rel(cwd, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

const versionLimit = 128

var versionTimeout = 5 * time.Second

type capWriter struct{ buf []byte }

func (w *capWriter) Write(p []byte) (int, error) {
	if room := versionLimit - len(w.buf); room > 0 {
		w.buf = append(w.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func ChromeVersion(bin, path string) (string, error) {
	bin, err := trustedChrome(bin)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), versionTimeout)
	defer cancel()
	out := &capWriter{}
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = []string{"PATH=" + path, "LANG=C.UTF-8"}
	cmd.Dir = string(filepath.Separator)
	cmd.Stdout = out
	cmd.WaitDelay = time.Second
	NewGroup(cmd)
	if err := cmd.Run(); err != nil {
		if cmd.Process != nil {
			_ = signalGroup(cmd.Process.Pid, sigKill)
		}
		return "", fmt.Errorf("asking for the version: %w", err)
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, strings.TrimSpace(string(out.buf))), nil
}
