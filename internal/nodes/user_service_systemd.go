//go:build linux || darwin

package nodes

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	systemdServiceName = "taskto-node"
	systemdUnit        = `[Unit]
Description=taskto paired computer

[Service]
ExecStart=%h/.local/share/taskto/node/bin/taskto node serve
Restart=always
RestartSec=5
UMask=0077

[Install]
WantedBy=default.target
`
)

type userTool func(name string, args ...string) (string, error)

type systemdBackend struct {
	tool       userTool
	login      string
	lingerFile string
	hasSystemd func() bool
	dropIns    []string
}

func (systemdBackend) programSteps() []nodeStateStep {
	return []nodeStateStep{{".local", ownedNotWritable}, {"share", ownedNotWritable}, {"taskto", ownedNotWritable}, {"node", ownedNotWritable}, {"bin", ownedNotWritable}}
}

func (systemdBackend) programPrune() int { return 3 }

func (systemdBackend) unitSteps() []nodeStateStep {
	return []nodeStateStep{{".config", ownedNotWritable}, {"systemd", ownedNotWritable}, {"user", ownedNotWritable}}
}

func (systemdBackend) unitName() string { return systemdServiceName + ".service" }

func (systemdBackend) unit(string) []byte { return []byte(systemdUnit) }

func (b systemdBackend) ready() error {
	if !b.hasSystemd() {
		return errUserNoSystemd
	}
	return nil
}

func (b systemdBackend) start(out io.Writer) error {
	for _, args := range [][]string{{"--user", "daemon-reload"}, {"--user", "enable", systemdServiceName}, {"--user", "restart", systemdServiceName}} {
		if _, err := b.tool("systemctl", args...); err != nil {
			_, _ = b.tool("systemctl", "--user", "disable", "--now", systemdServiceName)
			return err
		}
	}
	return b.linger(out)
}

func (b systemdBackend) linger(out io.Writer) error {
	if b.lingerOn() {
		return nil
	}
	if _, err := b.tool("loginctl", "enable-linger"); err != nil {
		_, err = fmt.Fprintf(out, "The node will run only while you are signed in. To keep it running when you are signed out, run: sudo loginctl enable-linger %s\n", b.login)
		return err
	}
	return nil
}

func (b systemdBackend) lingerOn() bool {
	_, err := os.Lstat(b.lingerFile)
	return err == nil
}

func (b systemdBackend) stop() error {
	_, err := b.tool("systemctl", "--user", "disable", "--now", systemdServiceName)
	return err
}

func (b systemdBackend) reload() error {
	_, err := b.tool("systemctl", "--user", "daemon-reload")
	return err
}

func (b systemdBackend) inspect() serviceFacts {
	facts := serviceFacts{lingerApplies: true, lingerOn: b.lingerOn()}
	enabled, _ := b.tool("systemctl", "--user", "is-enabled", systemdServiceName)
	facts.loaded = firstWord(enabled) == "enabled"
	active, _ := b.tool("systemctl", "--user", "is-active", systemdServiceName)
	facts.active = firstWord(active) == "active"
	for _, dir := range b.dropIns {
		if _, err := os.Lstat(filepath.Join(dir, systemdServiceName+".service.d")); err == nil || (!errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR)) {
			facts.dropIn = true
		}
	}
	return facts
}

func firstWord(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func userUnitSearchDirs(home string) []string {
	return []string{
		filepath.Join(home, ".config", "systemd", "user.control"),
		"/run/user/systemd/user.control",
		"/run/systemd/transient",
		"/run/systemd/generator.early",
		filepath.Join(home, ".config", "systemd", "user"),
		"/etc/systemd/user",
		"/run/systemd/user",
		"/run/systemd/generator",
		filepath.Join(home, ".local", "share", "systemd", "user"),
		"/usr/local/lib/systemd/user",
		"/usr/lib/systemd/user",
		"/run/systemd/generator.late",
	}
}
