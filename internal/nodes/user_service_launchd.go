//go:build linux || darwin

package nodes

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const launchdLabel = "ai.taskto.node"

type launchdBackend struct {
	tool    userTool
	uid     int
	plist   string
	label   string
	log     string
	version func() (string, error)
	arch    string
}

func (launchdBackend) programSteps() []nodeStateStep {
	return []nodeStateStep{{"Library", ownedNotWritable}, {"Application Support", ownedNotWritable}, {"taskto", ownedNotWritable}, {"node", ownedNotWritable}, {"bin", ownedNotWritable}}
}

func (launchdBackend) programPrune() int { return 1 }

func (launchdBackend) unitSteps() []nodeStateStep {
	return []nodeStateStep{{"Library", ownedNotWritable}, {"LaunchAgents", ownedNotWritable}}
}

func (b launchdBackend) name() string {
	if b.label == "" {
		return launchdLabel
	}
	return b.label
}

func (b launchdBackend) unitName() string { return b.name() + ".plist" }

func (b launchdBackend) prepare(state *os.Root) error {
	if err := state.Mkdir("logs", 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	logs, err := state.OpenRoot("logs")
	if err != nil {
		return err
	}
	defer func() { _ = logs.Close() }()
	info, err := logs.Lstat(".")
	if err != nil || !privateOfThisUser(info) {
		return errors.New("the logs directory is not a private directory of this account")
	}
	file, err := logs.OpenFile(nodeLogName, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	return file.Chmod(0o600)
}

func (b launchdBackend) unit(program string) []byte {
	escape := func(text string) string {
		var escaped bytes.Buffer
		_ = xml.EscapeText(&escaped, []byte(text))
		return escaped.String()
	}
	return []byte(strings.NewReplacer("PROGRAM", escape(program), "LABEL", escape(b.name()), "LOGFILE", escape(b.log)).Replace(launchdPlist))
}

const launchdPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>LABEL</string>
	<key>ProgramArguments</key>
	<array>
		<string>PROGRAM</string>
		<string>node</string>
		<string>serve</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ThrottleInterval</key>
	<integer>10</integer>
	<key>ProcessType</key>
	<string>Interactive</string>
	<key>Umask</key>
	<integer>63</integer>
	<key>StandardOutPath</key>
	<string>LOGFILE</string>
	<key>StandardErrorPath</key>
	<string>LOGFILE</string>
</dict>
</plist>
`

func (b launchdBackend) domain() string { return "gui/" + strconv.Itoa(b.uid) }

func (b launchdBackend) target() string { return b.domain() + "/" + b.name() }

func (b launchdBackend) ready() error {
	if b.arch != "arm64" {
		return errUserOldMacOS
	}
	version, err := b.version()
	if err != nil {
		return errUserOldMacOS
	}
	major, _, _ := strings.Cut(version, ".")
	if n, err := strconv.Atoi(major); err != nil || n < 13 {
		return errUserOldMacOS
	}
	return nil
}

func (b launchdBackend) start(out io.Writer) error {
	facts := b.inspect()
	if facts.disabled {
		_, err := fmt.Fprintln(out, "The agent is switched off in System Settings, under Login Items: switch it on, then run taskto node install again.")
		return err
	}
	if facts.loaded {
		if _, err := b.tool("launchctl", "bootout", b.target()); err != nil {
			return err
		}
	}
	if _, err := b.tool("launchctl", "bootstrap", b.domain(), b.plist); err != nil {
		return err
	}
	return retryKickstart(func() error {
		_, err := b.tool("launchctl", "kickstart", "-k", b.target())
		return err
	})
}

const kickstartAttempts = 20

var kickstartPause = 250 * time.Millisecond

func kickstartRefusedForNow(err error) bool {
	text := err.Error()
	return strings.Contains(text, "Could not kickstart service") && strings.Contains(text, "Operation not permitted")
}

func retryKickstart(kickstart func() error) error {
	var err error
	for range kickstartAttempts {
		if err = kickstart(); err == nil || !kickstartRefusedForNow(err) {
			return err
		}
		time.Sleep(kickstartPause)
	}
	return err
}

func (b launchdBackend) stop() error {
	if !b.inspect().loaded {
		return nil
	}
	_, err := b.tool("launchctl", "bootout", b.target())
	return err
}

func (launchdBackend) reload() error { return nil }

var (
	launchdState    = regexp.MustCompile(`(?m)^\s*state = (\w+)\s*$`)
	launchdDisabled = regexp.MustCompile(`(?m)^\s*"([^"]+)"\s*=>\s*(\w+)\s*$`)
)

func (b launchdBackend) inspect() serviceFacts {
	var facts serviceFacts
	printed, err := b.tool("launchctl", "print", b.target())
	if err == nil {
		facts.loaded = true
		if m := launchdState.FindStringSubmatch(printed); m != nil {
			facts.active = m[1] == "running"
		}
	}
	listed, _ := b.tool("launchctl", "print-disabled", b.domain())
	for _, m := range launchdDisabled.FindAllStringSubmatch(listed, -1) {
		if m[1] == b.name() {
			facts.disabled = m[2] == "disabled" || m[2] == "true"
		}
	}
	return facts
}
