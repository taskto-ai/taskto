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
       taskto node model set other --address 127.0.0.1:8080 [--key-stdin] [--context <tokens>] [--tools] [--images]
       taskto node model show [--json]
       taskto node model check [--json]
       taskto node model off`

	modelSetText = `taskto can use the models of %s at %s, for your own conversations.
A conversation that uses one sends all its content to whatever program answers at that address,
and stays kept on the taskto server. To end it here: taskto node model off
`
	modelOtherText = `taskto can't tell where that program runs its models: one that passes text on to a cloud, or to another
computer, does so with these conversations too. Only the models it marks as remote are left out.
`
	modelNoToolsText = `Without --tools the agent has no tools with these models: state it if they can use tools.
`
	modelOffText = "no model address is set: a running node ends any reply within a few seconds"
)

var (
	errModelKeyShown = errors.New("the key would show as you type it: give it from a file or another program, such as --key-stdin < key.txt")

	modelProgramNames = map[nodemodels.Program]string{nodemodels.Ollama: "Ollama", nodemodels.LMStudio: "LM Studio", nodemodels.Other: "the program"}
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
	case len(args) == 1 && args[0] == "check", len(args) == 2 && args[0] == "check" && args[1] == nodereport.Flag:
		return c.check(len(args) == 2)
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
	usual := ""
	if program.DefaultAddress().IsValid() {
		usual = program.DefaultAddress().String()
	}
	address := flags.String("address", usual, "the program's address")
	context := flags.Int64("context", 0, "the context size of the program's models, in tokens")
	tools := flags.Bool("tools", false, "the program's models can use tools")
	images := flags.Bool("images", false, "the program's models can read images")
	withKey := flags.Bool("key-stdin", false, "read the program's key from standard input")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || !program.Known() || *withKey && !program.TakesKey() {
		return errors.New(nodeModelUsage)
	}
	declared := nodemodels.Declared{Program: program, Stated: nodemodels.Stated{Context: *context, Tools: *tools, Images: *images}}
	withContext := false
	flags.Visit(func(f *flag.Flag) { withContext = withContext || f.Name == "context" })
	if *address == "" || withContext && *context == 0 || !declared.Stated.Fits(program) {
		return errors.New(nodeModelUsage)
	}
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
		said := fmt.Sprintf(modelSetText, modelProgramNames[program], declared.Address)
		if program == nodemodels.Other {
			said += modelOtherText
			if !declared.Stated.Tools {
				said += modelNoToolsText
			}
		}
		_, err := io.WriteString(c.out, said)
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
			if report.Context != 0 {
				text += fmt.Sprintf(", context %d", report.Context)
			}
			if report.Tools {
				text += ", tools"
			}
			if report.Images {
				text += ", images"
			}
		}
		_, err = fmt.Fprintln(c.out, text)
		return err
	})
}
