package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"taskto.ai/taskto/internal/democompany"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "taskto-demo:", err)
		}
		stop()
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("taskto-demo", flag.ContinueOnError)
	url := flags.String("url", "", "address of the server, such as https://taskto.example.com")
	repo := flags.String("repo", ".", "the TaskTo repository, which has demo/")
	gallery := flags.String("gallery", os.Getenv("TASKTO_GALLERY_SOURCE"), "checkout of taskto-ai/gallery (defaults to TASKTO_GALLERY_SOURCE)")
	passwords := flags.String("passwords", "", "file with the passwords of the demo's people; made if it isn't there")
	setup := flags.String("setup-token-file", "", "file with the setup token of a server nobody has set up yet")
	invite := flags.String("invite-file", "", "file with the presenter's invitation link to a new, empty workspace")
	remove := flags.Bool("remove-inviter", false, "remove the person who sent the invitation from the workspace at the end")
	today := flags.String("today", "", "day the story is told on, YYYY-MM-DD (default today)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *url == "" || *passwords == "" || flags.NArg() > 0 {
		return errors.New("-url and -passwords are needed, with -setup-token-file or -invite-file")
	}
	day := time.Now()
	if *today != "" {
		var err error
		if day, err = time.Parse("2006-01-02", *today); err != nil {
			return errors.New("-today is a day such as 2026-03-31")
		}
	}
	company, err := democompany.Read(os.DirFS(filepath.Join(*repo, "demo", "alderfrost")))
	if err != nil {
		return err
	}
	if *gallery == "" {
		return errors.New("set -gallery or TASKTO_GALLERY_SOURCE to a checkout of taskto-ai/gallery")
	}
	entries, err := company.ReadGallery(os.DirFS(*gallery))
	if err != nil {
		return fmt.Errorf("gallery %s: %w", *gallery, err)
	}
	opts := democompany.Options{
		Base: *url, Today: day, RemoveInviter: *remove, Progress: out,
		Gallery: entries,
	}
	if opts.SetupToken, err = readSecret(*setup); err != nil {
		return err
	}
	if opts.Invite, err = readSecret(*invite); err != nil {
		return err
	}
	if _, token, linked := strings.Cut(opts.Invite, "#"); linked {
		opts.Invite = token
	}
	if opts.Passwords, err = readPasswords(*passwords, company); err != nil {
		return err
	}
	result, err := democompany.Load(ctx, company, opts)
	if err != nil {
		return unfinished(err, result, opts.SetupToken != "")
	}
	_, err = fmt.Fprintf(out, "%s is in workspace %d: %d documents, %d cards, %d records. The passwords are in %s.\n",
		company.Name, result.Workspace, result.Docs, result.Cards, result.Records, *passwords)
	return err
}

func unfinished(err error, result democompany.Result, newServer bool) error {
	switch {
	case result.Workspace == 0:
		return err
	case newServer:
		return fmt.Errorf("%w\nthe new server is only partly filled: start again with an empty data directory", err)
	}
	return fmt.Errorf("%w\nworkspace %d, which this run began to fill, is only partly filled: delete it and start again with a new one", err, result.Workspace)
}

func readFile(name string) ([]byte, error) {
	return fs.ReadFile(os.DirFS(filepath.Dir(name)), filepath.Base(name))
}

func readSecret(name string) (string, error) {
	if name == "" {
		return "", nil
	}
	raw, err := readFile(name)
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return "", fmt.Errorf("%s is empty", name)
	}
	return text, nil
}

func readPasswords(name string, company *democompany.Company) (map[string]string, error) {
	known := map[string]string{}
	raw, err := readFile(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	case json.Unmarshal(raw, &known) != nil:
		return nil, fmt.Errorf("%s is not a list of addresses and passwords", name)
	case known == nil:
		return nil, fmt.Errorf("%s has no passwords: remove it to get a new one", name)
	}
	if err == nil {
		if err := onlyMine(name); err != nil {
			return nil, err
		}
	}
	missing := false
	for _, p := range company.People {
		if known[p.Email] == "" {
			secret := make([]byte, 18)
			_, _ = rand.Read(secret)
			known[p.Email], missing = base64.RawURLEncoding.EncodeToString(secret), true
		}
	}
	if !missing {
		return known, nil
	}
	if raw, err = json.MarshalIndent(known, "", "  "); err != nil {
		return nil, err
	}
	return known, replace(name, append(raw, '\n'))
}

func onlyMine(name string) error {
	info, err := os.Stat(name)
	if err != nil {
		return err
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("other accounts can read %s: make it yours only, with chmod 600", name)
	}
	return nil
}

func replace(name string, content []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(name), ".passwords-*")
	if err != nil {
		return err
	}
	_, err = temp.Write(content)
	if err = errors.Join(err, temp.Close()); err == nil {
		err = os.Rename(temp.Name(), name)
	}
	if err != nil {
		return errors.Join(err, os.Remove(temp.Name()))
	}
	return nil
}
