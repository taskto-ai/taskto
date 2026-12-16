//go:build linux || darwin

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"taskto.ai/taskto/internal/nodes"
)

func runNodeSettings(args []string, stdout io.Writer, open func() (*nodes.NodeState, error)) error {
	usage := errors.New("usage: taskto node settings show | set <key> <value> | unset <key>; the keys are " + strings.Join(nodes.NodeSettingKeys(), ", "))
	if len(args) == 0 {
		return usage
	}
	switch {
	case args[0] == "show" && len(args) == 1:
	case args[0] == "set" && len(args) == 3:
	case args[0] == "unset" && len(args) == 2:
	default:
		return usage
	}
	state, err := open()
	if err != nil {
		return err
	}
	defer state.Close()
	switch args[0] {
	case "set":
		return nodes.ChangeNodeSetting(state.Root, args[1], args[2], false)
	case "unset":
		return nodes.ChangeNodeSetting(state.Root, args[1], "", true)
	}
	settings, err := nodes.LoadNodeSettings(state.Root)
	if err != nil {
		return err
	}
	for _, line := range settings.Lines() {
		if _, err := fmt.Fprintf(stdout, "%s = %s\n", line.Key, line.Value); err != nil {
			return err
		}
	}
	return nil
}

var nodeSettingsOut io.Writer = os.Stdout
