//go:build linux || darwin

package nodes

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

const launchdLabel = "ai.taskto.node"

type launchdBackend struct {
	tool    userTool
	uid     int
	plist   string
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

func (launchdBackend) unitName() string { return launchdLabel + ".plist" }

func (launchdBackend) unit(program string) []byte {
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(program))
	return []byte(strings.Replace(launchdPlist, "PROGRAM", escaped.String(), 1))
}

const launchdPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>ai.taskto.node</string>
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
	<string>/dev/null</string>
	<key>StandardErrorPath</key>
	<string>/dev/null</string>
</dict>
</plist>
`

func (b launchdBackend) domain() string { return "gui/" + strconv.Itoa(b.uid) }

func (b launchdBackend) target() string { return b.domain() + "/" + launchdLabel }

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
	_, err := b.tool("launchctl", "kickstart", "-k", b.target())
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
	launchdDisabled = regexp.MustCompile(`(?m)^\s*"ai\.taskto\.node"\s*=>\s*(\w+)\s*$`)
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
	if m := launchdDisabled.FindStringSubmatch(listed); m != nil {
		facts.disabled = m[1] == "disabled" || m[1] == "true"
	}
	return facts
}
