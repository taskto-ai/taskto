//go:build unix

package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func main() {
	clitest.Main()
	if len(os.Args) != 2 {
		log.Fatal("usage: testworker <empty directory>")
	}
	if err := serve(os.Args[1]); err != nil {
		log.Fatal(err)
	}
}

func serve(dir string) error {
	bins, err := fakes(dir)
	if err != nil {
		return err
	}
	w, err := cliworker.New(cliworker.Config{
		Layout: cliworker.Layout{Root: filepath.Join(dir, "homes")},
		Bins:   bins,
		Path:   os.Getenv("PATH"),
	})
	if err != nil {
		return err
	}
	defer w.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	syscall.Umask(0o077)
	ln, err := new(net.ListenConfig).Listen(ctx, "unix", filepath.Join(dir, "worker.sock"))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: w.Handler(), ReadHeaderTimeout: 10 * time.Second}
	context.AfterFunc(ctx, func() { _ = srv.Close() })
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func fakes(dir string) (map[cliworker.CLI]string, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	bins := map[cliworker.CLI]string{}
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex} {
		if err := root.Symlink(self, string(cli)); err != nil {
			return nil, err
		}
		bins[cli] = filepath.Join(dir, string(cli))
	}
	return bins, nil
}
