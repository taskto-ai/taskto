//go:build linux || darwin || windows

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"taskto.ai/taskto/internal/nodemodels"
	"taskto.ai/taskto/internal/nodereport"
	"taskto.ai/taskto/internal/nodes"
)

const (
	nodeModelUsage = `usage: taskto node model set ollama [--address 127.0.0.1:11434]
       taskto node model set lmstudio [--address 127.0.0.1:1234] [--key-stdin]
       taskto node model show [--json]
       taskto node model off`

	modelSetText = `taskto can use the models of %s at %s, for your own conversations.
A conversation that uses one sends all its content to whatever program answers at that address,
and stays kept on the taskto server. To end it here: taskto node model off
`
	modelOffText = "no model address is set: a running node ends any reply within a few seconds"
)

var (
	errModelKeyShown = errors.New("the key would show as you type it: give it from a file or another program, such as taskto node model set lmstudio --key-stdin < key.txt")

	modelProgramNames = map[nodemodels.Program]string{nodemodels.Ollama: "Ollama", nodemodels.LMStudio: "LM Studio"}
)

type modelCommand struct {
	in    io.Reader
	typed func() bool
	out   io.Writer
	open  func() (*nodes.NodeState, error)
}

func nodeModelCommand(open func() (*nodes.NodeState, error)) modelCommand {
	return modelCommand{in: os.Stdin, typed: func() bool {
		info, err := os.Stdin.Stat()
		return err == nil && info.Mode()&os.ModeCharDevice != 0
	}, out: os.Stdout, open: open}
}

func (c modelCommand) run(args []string) error {
	switch {
	case len(args) > 1 && args[0] == "set":
		return c.set(nodemodels.Program(args[1]), args[2:])
	case len(args) == 1 && args[0] == "show", len(args) == 2 && args[0] == "show" && args[1] == nodereport.Flag:
		return c.show(len(args) == 2)
	case len(args) == 1 && args[0] == "off":
		return c.with(func(state *nodes.NodeState) error {
			if err := nodes.ClearNodeModel(state); err != nil {
				return err
			}
			_, err := fmt.Fprintln(c.out, modelOffText)
			return err
		})
	}
	return errors.New(nodeModelUsage)
}

func (c modelCommand) with(do func(*nodes.NodeState) error) error {
	state, err := c.open()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	return do(state)
}

func (c modelCommand) set(program nodemodels.Program, args []string) error {
	flags := flag.NewFlagSet("node model set", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	address := flags.String("address", program.DefaultAddress().String(), "the program's address")
	withKey := flags.Bool("key-stdin", false, "read the program's key from standard input")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || !program.Known() || *withKey && !program.TakesKey() {
		return errors.New(nodeModelUsage)
	}
	declared := nodemodels.Declared{Program: program}
	var err error
	if declared.Address, err = nodemodels.ParseAddress(*address); err != nil {
		return err
	}
	if *withKey {
		if declared.Key, err = c.readKey(); err != nil {
			return err
		}
	}
	return c.with(func(state *nodes.NodeState) error {
		if err := nodes.SetNodeModel(state, declared); err != nil {
			return err
		}
		_, err := fmt.Fprintf(c.out, modelSetText, modelProgramNames[program], declared.Address)
		return err
	})
}

func (c modelCommand) readKey() (nodemodels.Key, error) {
	if c.typed() {
		return nodemodels.Key{}, errModelKeyShown
	}
	data, err := io.ReadAll(io.LimitReader(c.in, 1<<10))
	if err != nil {
		return nodemodels.Key{}, errors.New("the key could not be read from standard input")
	}
	return nodemodels.ParseKey(strings.TrimRight(string(data), "\r\n"))
}

func (c modelCommand) show(asJSON bool) error {
	return c.with(func(state *nodes.NodeState) error {
		report, err := nodes.NodeModelReport(state)
		if err != nil {
			return err
		}
		if asJSON {
			return nodereport.Write(c.out, report)
		}
		text := "off"
		if report.On {
			text = "on " + report.Program + " " + report.Address
			if report.Key {
				text += " with a key"
			}
		}
		_, err = fmt.Fprintln(c.out, text)
		return err
	})
}
