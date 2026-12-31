//go:build unix

package main

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func main() {
	clitest.Main()
	if len(os.Args) != 2 {
		log.Fatal("usage: fakeworker <directory>; it serves worker.sock there until its standard input closes")
	}
	if err := serve(os.Args[1]); err != nil {
		log.Fatal(err)
	}
}

func serve(dir string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	bins := map[cliworker.CLI]string{}
	for _, name := range []string{"claude", "codex"} {
		path := filepath.Join(dir, name)
		if err := os.Symlink(self, path); err != nil {
			return err
		}
		bins[cliworker.CLI(name)] = path
	}
	worker, err := cliworker.New(cliworker.Config{
		Layout: cliworker.Layout{Root: filepath.Join(dir, "worker")}, Bins: bins, Path: "/usr/bin:/bin",
		StopGrace: time.Second, UnsafePrivileged: os.Getenv("TASKTO_UNSAFE_PRIVILEGED_AGENTS") == "true",
	})
	if err != nil {
		return err
	}
	defer worker.Close()
	listener, err := new(net.ListenConfig).Listen(context.Background(), "unix", filepath.Join(dir, "worker.sock"))
	if err != nil {
		return err
	}
	server := &http.Server{Handler: worker.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		_ = server.Close()
	}()
	if err := server.Serve(listener); err != http.ErrServerClosed {
		return err
	}
	return nil
}
