//go:build linux || darwin

package nodes

import (
	"fmt"
	"os"
	"strings"

	"taskto.ai/taskto/internal/cliworker"
)

type SignInTerminal struct {
	Stdin, Stdout, Stderr *os.File
	Term                  string
}

func CheckSignIn(cli cliworker.CLI, number int) error {
	return cliworker.NodeSignIn{CLI: cli, Number: number}.Check()
}

func SignInOnNode(c NodeCLIConfig, cli cliworker.CLI, number int, terminal SignInTerminal) error {
	dirs, err := c.searchDirs()
	if err != nil {
		return err
	}
	bin, found := findNodeCLIs(dirs)[cli]
	if !found {
		return fmt.Errorf("%s is not installed on this computer where taskto looks for it: %s", cli.Name(), strings.Join(dirs, ", "))
	}
	return cliworker.NodeSignIn{
		State: c.State, Path: strings.Join(dirs, ":"), Bin: bin, CLI: cli, Number: number, Term: terminal.Term,
		Stdin: terminal.Stdin, Stdout: terminal.Stdout, Stderr: terminal.Stderr,
	}.Run()
}
