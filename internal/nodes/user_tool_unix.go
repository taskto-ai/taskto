//go:build linux || darwin

package nodes

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var userToolDirs = []string{"/usr/bin", "/bin"}

func userToolEnv(uid int, getenv func(string) string) []string {
	env := []string{"PATH=/usr/bin:/bin", "LANG=C"}
	runtime := getenv("XDG_RUNTIME_DIR")
	if runtime == "" {
		runtime = "/run/user/" + strconv.Itoa(uid)
	}
	env = append(env, "XDG_RUNTIME_DIR="+runtime)
	if bus := getenv("DBUS_SESSION_BUS_ADDRESS"); bus != "" {
		env = append(env, "DBUS_SESSION_BUS_ADDRESS="+bus)
	}
	return env
}

func runUserTool(env []string) userTool {
	return func(name string, args ...string) (string, error) {
		var path string
		for _, dir := range userToolDirs {
			var st unix.Stat_t
			if unix.Lstat(filepath.Join(dir, name), &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFREG {
				path = filepath.Join(dir, name)
				break
			}
		}
		if path == "" {
			return "", fmt.Errorf("%s is not installed", name)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			return string(out), fmt.Errorf("%s failed: %w: %.200s", name, err, strings.TrimSpace(string(out)))
		}
		return string(out), nil
	}
}

func productionUserServiceHost(out io.Writer) (userServiceHost, error) {
	uid := effectiveUID()
	home, err := lookupHome(uid)
	if err != nil {
		return userServiceHost{}, fmt.Errorf("the account's home directory is unknown: %w", err)
	}
	return newProductionUserHost(uid, home, out), nil
}
