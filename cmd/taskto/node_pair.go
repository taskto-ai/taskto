package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"taskto.ai/taskto/internal/nodereport"
)

const nextAfterPairing = "Then run: taskto node serve"

func runNodePair(args []string, stdin io.Reader, stdout io.Writer, hostname func() (string, error), pair func(server, code, name string, paired func(phrase string)) error, next ...string) error {
	flags := flag.NewFlagSet("node pair", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	server := flags.String("server", "", "the server's address")
	code := flags.String("code", "", "the pairing code")
	name := flags.String("name", "", "the computer's name")
	asJSON := flags.Bool("json", false, "print the check phrase as JSON")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *server == "" {
		return errors.New("usage: taskto node pair --server <url> [--code <code>] [--name <name>] [--json]; without --code the code is read from standard input")
	}
	if *asJSON && *code != "" {
		return errors.New("with --json the pairing code is given on standard input only")
	}
	if *code == "" {
		given, err := askPairingCode(stdin, stdout, *asJSON)
		if err != nil {
			return err
		}
		*code = given
	}
	if *name == "" {
		host, err := hostname()
		if err != nil {
			return errors.New("the computer's name is unknown: pass --name")
		}
		*name = host
	}
	var written error
	err := pair(*server, *code, *name, func(phrase string) {
		if *asJSON {
			written = nodereport.Write(stdout, nodereport.Pairing{Phrase: phrase})
			return
		}
		_, _ = fmt.Fprintf(stdout, "Paired. Confirm the computer in Settings when it shows this phrase: %s\n", phrase)
		for _, line := range next {
			_, _ = fmt.Fprintln(stdout, line)
		}
	})
	return errors.Join(err, written)
}

func askPairingCode(stdin io.Reader, stdout io.Writer, quietly bool) (string, error) {
	if !quietly {
		_, _ = fmt.Fprint(stdout, "Pairing code: ")
	}
	line, err := bufio.NewReaderSize(io.LimitReader(stdin, 128), 128).ReadString('\n')
	code := strings.TrimSpace(line)
	if code == "" || (err != nil && !errors.Is(err, io.EOF)) {
		return "", errors.New("no pairing code was given")
	}
	return code, nil
}

func runNodePairAccount(args []string, stdin io.Reader, stdout io.Writer, look func(server, code string) (nodereport.PairingAccount, error)) error {
	flags := flag.NewFlagSet("node pair-account", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	server := flags.String("server", "", "the server's address")
	asJSON := flags.Bool("json", false, "print the answer as JSON")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *server == "" {
		return errors.New("usage: taskto node pair-account --server <url> [--json]; the pairing code is read from standard input")
	}
	code, err := askPairingCode(stdin, stdout, *asJSON)
	if err != nil {
		return err
	}
	found, err := look(*server, code)
	if err != nil {
		return err
	}
	if *asJSON {
		return nodereport.Write(stdout, found)
	}
	switch found.State {
	case nodereport.CodeRefused:
		return errors.New("the server refused the code: it may be used, expired or wrong")
	case nodereport.CodeUnsupported:
		return errors.New("this server cannot say whose code it is: it runs an older version of taskto, or offers no pairing")
	}
	_, err = fmt.Fprintf(stdout, "This code connects the computer to the account %s. It was not used.\n", found.Account)
	return err
}
