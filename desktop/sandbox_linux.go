//go:build linux && gtk3

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

const (
	sandboxProbeLimit = 10 * time.Second
	sandboxOffSwitch  = "WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS"
)

var errSandbox = errors.New("the system's sandbox for web pages doesn't start. Install bubblewrap and xdg-dbus-proxy, and let bubblewrap use user namespaces (Ubuntu needs an AppArmor profile for it)")

func sandboxStarts() error {
	if err := os.Unsetenv(sandboxOffSwitch); err != nil {
		return errSandbox
	}
	ctx, cancel := context.WithTimeout(context.Background(), sandboxProbeLimit)
	defer cancel()
	if _, err := exec.LookPath("xdg-dbus-proxy"); err != nil {
		return errSandbox
	}
	if exec.CommandContext(ctx, "bwrap", "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--unshare-pid", "--unshare-uts", "--unshare-net", "--die-with-parent", "true").Run() != nil {
		return errSandbox
	}
	return nil
}
