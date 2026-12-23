package localterm

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/deskterm"
	"taskto.ai/taskto/internal/nodefolders"
	"taskto.ai/taskto/internal/ptyio"
	"taskto.ai/taskto/internal/shellterm"
)

const (
	homeID     = "home"
	kindShell  = "shell"
	thisServer = 0

	recordRetry = 200 * time.Millisecond
)

var (
	errFolder = errors.New("that folder is not in the list or is gone")
	errShared = errors.New("this server has more than one account")
)

type Options struct {
	Shell   shellterm.Config
	Folders []string
	Every   time.Duration
}

type folder struct {
	id, path string
}

type Service struct {
	db      *sql.DB
	engine  *shellterm.Engine
	hub     *deskterm.Hub
	home    shellterm.Account
	folders []folder
}

func New(db *sql.DB, o Options) (*Service, error) {
	engine, err := shellterm.New(o.Shell)
	if err != nil {
		return nil, err
	}
	s := &Service{
		db: db, engine: engine, home: o.Shell.Account,
		hub:     deskterm.New(deskterm.Options{PerTarget: shellterm.MaxOpen, PerPerson: shellterm.MaxOpen, Every: o.Every, Now: o.Shell.Now}),
		folders: []folder{{homeID, o.Shell.Account.Home}},
	}
	for _, path := range o.Folders {
		s.folders = append(s.folders, folder{idOf(path), path})
	}
	return s, nil
}

func idOf(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:8])
}

func (s *Service) Close() {
	s.hub.Close()
	s.engine.Close()
}

func (s *Service) openFolder(id string) (*shellterm.Folder, error) {
	for _, f := range s.folders {
		if f.id != id {
			continue
		}
		var opened *shellterm.Folder
		var err error
		if id == homeID {
			opened, err = shellterm.OpenHome(s.home)
		} else {
			opened, err = shellterm.OpenFolder(f.path, func(root *os.Root) error {
				var unguarded *nodefolders.Guard
				return unguarded.Admit(root, nodefolders.Folder{Path: f.path})
			})
		}
		if err != nil {
			return nil, errFolder
		}
		return opened, nil
	}
	return nil, errFolder
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func alone(ctx context.Context, q rowQuerier) (deskterm.Reason, error) {
	var users int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil {
		return "", err
	}
	if users != 1 {
		return deskterm.AnotherAccount, nil
	}
	return "", nil
}

func recordOpened(ctx context.Context, tx *sql.Tx, user int64) error {
	reason, err := alone(ctx, tx)
	if err != nil {
		return err
	}
	if reason != "" {
		return errShared
	}
	return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.LocalTerminalOpened})
}

func (s *Service) recordEnded(user int64) func(context.Context, deskterm.Reason, int64) {
	return func(ctx context.Context, reason deskterm.Reason, minutes int64) {
		ended := audit.Event{Actor: user, Action: audit.LocalTerminalEnded, Details: audit.Details{"reason": string(reason), "minutes": minutes}}
		for {
			err := audit.Record(ctx, s.db, ended)
			if err == nil {
				return
			}
			select {
			case <-time.After(recordRetry):
			case <-ctx.Done():
				slog.ErrorContext(ctx, "the end of a local terminal was not recorded", "err", err)
				return
			}
		}
	}
}

func (s *Service) start(folder *shellterm.Folder, size deskterm.Size) func(context.Context) (string, deskterm.Shell, error) {
	return func(ctx context.Context) (string, deskterm.Shell, error) {
		t, err := s.engine.Open(ctx, folder, shellterm.Command{}, ptyio.Size{Cols: size.Cols, Rows: size.Rows})
		if err != nil {
			return "", nil, err
		}
		return t.ID(), shell{t}, nil
	}
}

type shell struct{ terminal *shellterm.Terminal }

func (s shell) Done() <-chan struct{} { return s.terminal.Done() }

func (s shell) Reason() deskterm.Reason { return deskterm.Reason(s.terminal.Reason()) }

func (s shell) Read(ctx context.Context, after int64) (int64, []byte, error) {
	start, data, err := s.terminal.Read(ctx, after)
	return start, data, ended(err)
}

func (s shell) Input(_ context.Context, data []byte) error {
	_, err := s.terminal.Input(data)
	return ended(err)
}

func (s shell) Resize(_ context.Context, size deskterm.Size) error {
	return ended(s.terminal.Resize(ptyio.Size{Cols: size.Cols, Rows: size.Rows}))
}

func (s shell) Close(_ context.Context, reason deskterm.Reason) error {
	s.terminal.End(shellterm.Reason(reason))
	return nil
}

func ended(err error) error {
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, shellterm.ErrEnded):
		return deskterm.ErrEnded
	case errors.Is(err, shellterm.ErrCursor):
		return deskterm.ErrCursor
	}
	return err
}
