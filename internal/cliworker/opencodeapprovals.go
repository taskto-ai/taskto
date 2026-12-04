package cliworker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var errSavedApprovals = errors.New("saved approvals that the clear did not remove")

var databaseSidecars = []string{"-wal", "-shm", "-journal"}

const approvalsTimeout = 10 * time.Second

var approvalsBusy = 5 * time.Second

type approvalDatabase struct {
	layoutRoot string
	path       string
	info       os.FileInfo
}

func openCodeDatabasePath(slotPath string) string {
	return filepath.Join(slotPath, "data", "opencode", "opencode.db")
}

func (h *settingsHold) clearApprovals() error {
	a := &approvalDatabase{layoutRoot: h.layoutRoot, path: openCodeDatabasePath(h.slotPath)}
	info, err := a.inspect()
	if err != nil {
		return err
	}
	if info != nil {
		if err := a.clear(); err != nil {
			return err
		}
	}
	a.info = info
	h.approvals = a
	return nil
}

func (a *approvalDatabase) inspect() (os.FileInfo, error) {
	rel, err := filepath.Rel(a.layoutRoot, a.path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, errors.New("a database outside the worker's layout")
	}
	current := a.layoutRoot
	for _, part := range strings.Split(filepath.Dir(rel), string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, a.noSidecars()
		}
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, errors.New("a linked or misplaced directory on the way to OpenCode's database")
		}
	}
	info, err := os.Lstat(a.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, a.noSidecars()
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("an OpenCode database that is not a regular file")
	}
	for _, suffix := range databaseSidecars {
		side, err := os.Lstat(a.path + suffix)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if err == nil && !side.Mode().IsRegular() {
			return nil, errors.New("an OpenCode database file that is not a regular file")
		}
	}
	return info, nil
}

func (a *approvalDatabase) noSidecars() error {
	for _, suffix := range databaseSidecars {
		if _, err := os.Lstat(a.path + suffix); err == nil {
			return errors.New("an OpenCode database file with no database")
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (a *approvalDatabase) connect() (*sql.DB, error) {
	query := url.Values{}
	query.Set("mode", "rw")
	query.Set("_txlock", "immediate")
	query.Set("_pragma", fmt.Sprintf("busy_timeout(%d)", approvalsBusy.Milliseconds()))
	location := url.URL{Scheme: "file", Path: a.path, RawQuery: query.Encode()}
	db, err := sql.Open("sqlite", location.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func (a *approvalDatabase) clear() error {
	db, err := a.connect()
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), approvalsTimeout)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("opening OpenCode's database: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var tables int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'permission'`).Scan(&tables); err != nil {
		return fmt.Errorf("reading OpenCode's database: %w", err)
	}
	if tables == 1 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM permission`); err != nil {
			return fmt.Errorf("clearing OpenCode's saved approvals: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("clearing OpenCode's saved approvals: %w", err)
	}
	return nil
}

func (a *approvalDatabase) verify() error {
	info, err := a.inspect()
	if err != nil {
		return err
	}
	if (info == nil) != (a.info == nil) || (info != nil && !os.SameFile(info, a.info)) {
		return errors.New("an OpenCode database that changed after the clear")
	}
	if info == nil {
		return nil
	}
	db, err := a.connect()
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), approvalsTimeout)
	defer cancel()
	var tables int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'permission'`).Scan(&tables); err != nil {
		return fmt.Errorf("reading OpenCode's database: %w", err)
	}
	if tables == 0 {
		return nil
	}
	var saved int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM permission`).Scan(&saved); err != nil {
		return fmt.Errorf("reading OpenCode's saved approvals: %w", err)
	}
	if saved != 0 {
		return errSavedApprovals
	}
	return nil
}
