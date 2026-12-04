//go:build unix

package cliworker

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type approvalFixture struct {
	t      *testing.T
	layout Layout
	dirs   Dirs
}

func fileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func newApprovalFixture(t *testing.T) approvalFixture {
	t.Helper()
	return newApprovalFixtureAt(t, t.TempDir())
}

func newApprovalFixtureAt(t *testing.T, root string) approvalFixture {
	t.Helper()
	layout := Layout{Root: root}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "")
	if err != nil {
		t.Fatal(err)
	}
	return approvalFixture{t: t, layout: layout, dirs: dirs}
}

func (f approvalFixture) slot() string { return f.dirs.ConfigOf(openCode, "") }

func (f approvalFixture) database() string { return openCodeDatabasePath(f.slot()) }

func (f approvalFixture) plant(rows int, wal bool) *sql.DB {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.database()), 0o700); err != nil {
		f.t.Fatal(err)
	}
	db, err := sql.Open("sqlite", fileURI(f.database()))
	if err != nil {
		f.t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	f.t.Cleanup(func() { db.Close() })
	statements := []string{
		`CREATE TABLE permission (project TEXT, action TEXT, resource TEXT)`,
		`CREATE TABLE session (id TEXT)`,
		`INSERT INTO session VALUES ('ses_kept')`,
	}
	if wal {
		statements = append([]string{`PRAGMA journal_mode = WAL`, `PRAGMA wal_autocheckpoint = 0`}, statements...)
	}
	for i := range rows {
		statements = append(statements, `INSERT INTO permission VALUES ('project', 'shell', 'touch `+string(rune('a'+i))+`*')`)
	}
	for _, s := range statements {
		if _, err := db.Exec(s); err != nil {
			f.t.Fatalf("%s: %v", s, err)
		}
	}
	return db
}

func (f approvalFixture) hold() (*settingsHold, error) {
	return holdOpenCodeSettings(f.layout.Root, f.slot(), f.dirs.Home, resetPauses{})
}

func countOf(t *testing.T, path, table string) int {
	t.Helper()
	db, err := sql.Open("sqlite", fileURI(path)+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTheHoldDeletesSavedApprovalsAndKeepsEverythingElse(t *testing.T) {
	for _, wal := range []bool{false, true} {
		name := "rollback journal"
		if wal {
			name = "rows still in the write-ahead log"
		}
		t.Run(name, func(t *testing.T) {
			f := newApprovalFixture(t)
			db := f.plant(3, wal)
			if wal {
				if info, err := os.Stat(f.database() + "-wal"); err != nil || info.Size() == 0 {
					t.Fatalf("the rows are not in the write-ahead log: %v", err)
				}
			}
			h, err := f.hold()
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			var permissions, sessions int
			if err := db.QueryRow(`SELECT count(*) FROM permission`).Scan(&permissions); err != nil || permissions != 0 {
				t.Fatalf("saved approvals left: %d, %v", permissions, err)
			}
			if err := db.QueryRow(`SELECT count(*) FROM session`).Scan(&sessions); err != nil || sessions != 1 {
				t.Fatalf("the sessions were touched: %d, %v", sessions, err)
			}
		})
	}
}

func TestAHoldWithNoDatabaseOrNoPermissionTableStarts(t *testing.T) {
	f := newApprovalFixture(t)
	h, err := f.hold()
	if err != nil {
		t.Fatalf("no database: %v", err)
	}
	h.Close()
	if err := os.MkdirAll(filepath.Dir(f.database()), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", fileURI(f.database()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE session (id TEXT)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	h, err = f.hold()
	if err != nil {
		t.Fatalf("no permission table: %v", err)
	}
	h.Close()
}

func TestAHoldRefusesADatabaseItCannotClear(t *testing.T) {
	approvalsBusy = 100 * time.Millisecond
	t.Cleanup(func() { approvalsBusy = 5 * time.Second })
	cases := []struct {
		name  string
		setup func(t *testing.T, f approvalFixture)
	}{
		{"a file that is not a database", func(t *testing.T, f approvalFixture) {
			if err := os.MkdirAll(filepath.Dir(f.database()), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.database(), bytes.Repeat([]byte("not a database "), 100), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"a directory at the database's path", func(t *testing.T, f approvalFixture) {
			if err := os.MkdirAll(f.database(), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"a link at the database's path", func(t *testing.T, f approvalFixture) {
			target := filepath.Join(t.TempDir(), "target.db")
			if err := os.MkdirAll(filepath.Dir(f.database()), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, f.database()); err != nil {
				t.Fatal(err)
			}
		}},
		{"a linked data directory", func(t *testing.T, f approvalFixture) {
			if err := os.Symlink(t.TempDir(), filepath.Join(f.slot(), "data")); err != nil {
				t.Fatal(err)
			}
		}},
		{"a write-ahead log with no database", func(t *testing.T, f approvalFixture) {
			if err := os.MkdirAll(filepath.Dir(f.database()), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.database()+"-wal", []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"a link in place of the shared-memory file", func(t *testing.T, f approvalFixture) {
			f.plant(2, false)
			if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), f.database()+"-shm"); err != nil {
				t.Fatal(err)
			}
		}},
		{"a delete that leaves the rows", func(t *testing.T, f approvalFixture) {
			db := f.plant(2, false)
			if _, err := db.Exec(`CREATE TRIGGER keep BEFORE DELETE ON permission BEGIN SELECT RAISE(IGNORE); END`); err != nil {
				t.Fatal(err)
			}
		}},
		{"a delete that fails", func(t *testing.T, f approvalFixture) {
			db := f.plant(2, false)
			if _, err := db.Exec(`CREATE TRIGGER refuse BEFORE DELETE ON permission BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
				t.Fatal(err)
			}
		}},
		{"a database another connection holds locked", func(t *testing.T, f approvalFixture) {
			db := f.plant(2, false)
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(`INSERT INTO session VALUES ('held')`); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tx.Rollback() })
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newApprovalFixture(t)
			tc.setup(t, f)
			if h, err := f.hold(); err == nil {
				h.Close()
				t.Fatal("the hold was made over saved approvals it could not clear")
			}
		})
	}
}

func TestAClearThatFailedIsDoneByTheNextTurn(t *testing.T) {
	f := newApprovalFixture(t)
	if err := os.MkdirAll(filepath.Dir(f.database()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.database(), []byte(strings.Repeat("junk", 500)), 0o600); err != nil {
		t.Fatal(err)
	}
	if h, err := f.hold(); err == nil {
		h.Close()
		t.Fatal("a damaged database was accepted")
	}
	if err := os.Remove(f.database()); err != nil {
		t.Fatal(err)
	}
	db := f.plant(2, false)
	h, err := f.hold()
	if err != nil {
		t.Fatalf("the retry: %v", err)
	}
	defer h.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM permission`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("saved approvals left after the retry: %d, %v", n, err)
	}
}

func TestExecRefusesApprovalsSavedOrADatabaseReplacedAfterTheClear(t *testing.T) {
	cases := map[string]func(t *testing.T, f approvalFixture, db *sql.DB){
		"a row saved after the clear": func(t *testing.T, f approvalFixture, db *sql.DB) {
			if _, err := db.Exec(`INSERT INTO permission VALUES ('project', 'shell', 'touch *')`); err != nil {
				t.Fatal(err)
			}
		},
		"a database put in its place": func(t *testing.T, f approvalFixture, db *sql.DB) {
			if err := os.Rename(f.database(), f.database()+".old"); err != nil {
				t.Fatal(err)
			}
			f.plant(0, false)
		},
		"a database taken away": func(t *testing.T, f approvalFixture, db *sql.DB) {
			if err := os.Remove(f.database()); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			f := newApprovalFixture(t)
			db := f.plant(2, false)
			h, err := f.hold()
			if err != nil {
				t.Fatal(err)
			}
			change(t, f, db)
			started := false
			if err := h.Exec(func() error { started = true; return nil }); err == nil || started {
				t.Fatalf("the CLI was started: started=%v err=%v", started, err)
			}
		})
	}
}

func TestNoDatabaseIsStillNoDatabaseRightBeforeTheCLIStarts(t *testing.T) {
	f := newApprovalFixture(t)
	h, err := f.hold()
	if err != nil {
		t.Fatal(err)
	}
	f.plant(1, false)
	if err := h.Exec(func() error { return nil }); err == nil {
		t.Fatal("a database that appeared after the clear was accepted")
	}
}

func TestAnOpenCodeTurnClearsSavedApprovalsBeforeItStarts(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	g := newGuardWorker(t, 1)
	acct, err := g.w.resolve(g.accounts[0], true)
	if err != nil {
		t.Fatal(err)
	}
	dirs, err := g.w.cfg.Layout.EnsureSlot(acct.home, openCode, "")
	if err != nil {
		t.Fatal(err)
	}
	f := approvalFixture{t: t, layout: g.w.cfg.Layout, dirs: dirs}
	f.plant(2, false)
	turn := g.turn(t, 0, "saved", "reading", Ask)
	if done := waitOpenCodeEvent(t, ctx, turn, EventDone); done.Status != StatusOK {
		t.Fatalf("the turn: %+v", done)
	}
	if n := countOf(t, f.database(), "permission"); n != 0 {
		t.Fatalf("saved approvals reached the CLI's turn: %d", n)
	}
	if n := countOf(t, f.database(), "session"); n != 1 {
		t.Fatalf("a session was removed: %d", n)
	}
}

func TestAnOpenCodeTurnWhoseClearFailsNeverStartsTheCLI(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	g := newGuardWorker(t, 1)
	acct, err := g.w.resolve(g.accounts[0], true)
	if err != nil {
		t.Fatal(err)
	}
	dirs, err := g.w.cfg.Layout.EnsureSlot(acct.home, openCode, "")
	if err != nil {
		t.Fatal(err)
	}
	f := approvalFixture{t: t, layout: g.w.cfg.Layout, dirs: dirs}
	if err := os.MkdirAll(filepath.Dir(f.database()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.database(), []byte(strings.Repeat("junk", 500)), 0o600); err != nil {
		t.Fatal(err)
	}
	turn := g.turn(t, 0, "damaged", "reading", Ask)
	done := waitOpenCodeEvent(t, ctx, turn, EventDone)
	if done.Status != StatusFailed {
		t.Fatalf("the turn: %+v", done)
	}
	if _, err := os.Stat(filepath.Join(g.dir(turn), "pid")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("OpenCode was started over a database that could not be cleared: %v", err)
	}
}

func TestOnlyAnOpenCodeTurnClearsSavedApprovals(t *testing.T) {
	g := newGuardWorker(t, 1)
	acct, err := g.w.resolve(g.accounts[0], true)
	if err != nil {
		t.Fatal(err)
	}
	dirs, err := g.w.cfg.Layout.EnsureSlot(acct.home, openCode, "")
	if err != nil {
		t.Fatal(err)
	}
	f := approvalFixture{t: t, layout: g.w.cfg.Layout, dirs: dirs}
	f.plant(2, false)
	cmd, header, err := g.w.helperCommand(acct, helperRequest{Op: "exec", CLI: openCode, Bin: g.w.cfg.Bins[openCode], Args: []string{"auth", "list", "--standalone", "--format", "json"}})
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = bytes.NewReader(header)
	_ = cmd.Run()
	if n := countOf(t, f.database(), "permission"); n != 2 {
		t.Fatalf("a status probe cleared the saved approvals: %d left", n)
	}
}

func TestADataDirectoryWithAPercentEscapeInItsNameIsTheDatabaseThatIsCleared(t *testing.T) {
	parent := t.TempDir()
	f := newApprovalFixtureAt(t, filepath.Join(parent, "data%20archive"))
	literal := f.plant(2, false)
	relative, err := filepath.Rel(parent, f.database())
	if err != nil {
		t.Fatal(err)
	}
	decoyPath := filepath.Join(parent, "data archive", strings.SplitN(relative, string(filepath.Separator), 2)[1])
	if err := os.MkdirAll(filepath.Dir(decoyPath), 0o700); err != nil {
		t.Fatal(err)
	}
	decoy, err := sql.Open("sqlite", fileURI(decoyPath))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { decoy.Close() })
	for _, s := range []string{`CREATE TABLE permission (project TEXT, action TEXT, resource TEXT)`, `INSERT INTO permission VALUES ('project', 'shell', 'touch d*')`} {
		if _, err := decoy.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	h, err := f.hold()
	if err != nil {
		t.Fatalf("the hold on a data directory with a percent escape in its name: %v", err)
	}
	defer h.Close()
	var n int
	if err := literal.QueryRow(`SELECT count(*) FROM permission`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("saved approvals left in the database the CLI opens: %d, %v", n, err)
	}
	if err := decoy.QueryRow(`SELECT count(*) FROM permission`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("another database was cleared: %d, %v", n, err)
	}
}

func TestACommitThatFailsRefusesTheHoldWithTheClearingError(t *testing.T) {
	approvalsBusy = 100 * time.Millisecond
	t.Cleanup(func() { approvalsBusy = 5 * time.Second })
	f := newApprovalFixture(t)
	db := f.plant(2, false)
	reader, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := reader.Query(`SELECT project FROM permission`)
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() {
		t.Fatal("no row to hold a read open")
	}
	h, err := f.hold()
	if err == nil {
		h.Close()
		t.Fatal("the hold was made although the delete could not be committed")
	}
	if errors.Is(err, errSavedApprovals) || !strings.Contains(err.Error(), "clearing OpenCode's saved approvals") {
		t.Fatalf("the refusal is not the failed commit's: %v", err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	if n := countOf(t, f.database(), "permission"); n != 2 {
		t.Fatalf("a failed commit changed the rows: %d", n)
	}
	h, err = f.hold()
	if err != nil {
		t.Fatalf("the retry: %v", err)
	}
	defer h.Close()
	if n := countOf(t, f.database(), "permission"); n != 0 {
		t.Fatalf("saved approvals left after the retry: %d", n)
	}
}

func TestAZeroLengthDatabaseIsNothingSaved(t *testing.T) {
	f := newApprovalFixture(t)
	if err := os.MkdirAll(filepath.Dir(f.database()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.database(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := f.hold()
	if err != nil {
		t.Fatalf("a zero-length database: %v", err)
	}
	defer h.Close()
	if err := h.Exec(func() error { return nil }); err != nil {
		t.Fatalf("the check right before the start: %v", err)
	}
}
