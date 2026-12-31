package cliworker

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type Presence string

const (
	PresenceAnswers Presence = "answers"
	PresenceAway    Presence = "away"
	PresenceUnknown Presence = "unknown"
)

const presenceWait = 3 * time.Second

func PresenceAt(ctx context.Context, socket string) Presence {
	if socket == "" {
		return PresenceUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, presenceWait)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	switch {
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, fs.ErrNotExist) && nothingAt(socket):
		return PresenceAway
	case err != nil:
		return PresenceUnknown
	}
	_ = conn.Close()
	remote := NewRemote(socket)
	defer remote.CloseIdle()
	if _, err := remote.Mark(ctx); errors.Is(err, ErrUnreachable) {
		return PresenceUnknown
	}
	return PresenceAnswers
}

func nothingAt(socket string) bool {
	if _, err := os.Lstat(socket); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	folder, err := os.Stat(filepath.Dir(socket))
	return err == nil && folder.IsDir()
}
