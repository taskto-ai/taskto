package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"taskto.ai/taskto/internal/cliworker"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := cliworker.RunTerminalContainer(ctx, os.Args[1:]); err != nil {
		slog.Error("terminal worker stopped", "err", err)
		os.Exit(1)
	}
}
