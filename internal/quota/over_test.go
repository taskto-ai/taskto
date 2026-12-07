package quota

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

type measured struct{ versioned, unversioned int64 }

type measuredFiles struct {
	by    map[int64]measured
	err   error
	asked *int
	hook  func()
}

func (f measuredFiles) Usage(sp access.Space) (int64, int64, error) {
	if f.asked != nil {
		*f.asked++
	}
	if f.hook != nil {
		f.hook()
	}
	if f.err != nil {
		return 0, 0, f.err
	}
	m := f.by[sp.ID]
	return m.versioned, m.unversioned, nil
}

func twoWorkspaces(t *testing.T) *sql.DB {
	t.Helper()
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'a', 'x'), (2, 'b@example.com', 'b', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'W1'), (2, 'W2')`,
		`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (1, 1, 'shared', 'S1'), (4, 2, 'shared', 'S2')`,
		`INSERT INTO spaces (id, workspace_id, kind, name, owner_id) VALUES (2, 1, 'private', 'P1', 1), (3, 1, 'private', 'P2', 2)`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	return sqlDB
}

func TestOverCountsWhatANewLimitWouldPutOverAndNothingElse(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	files := measuredFiles{by: map[int64]measured{1: {100, 0}, 2: {50, 300}, 3: {10, 0}, 4: {900, 500}}}
	s := New(sqlDB, Limits{}, files)
	tests := []struct {
		name string
		t    Thresholds
		want Overage
	}{
		{"nothing asked", Thresholds{}, Overage{}},
		{"workspaces over 400", Thresholds{Workspace: 400}, Overage{Workspaces: 2}},
		{"workspaces over 500", Thresholds{Workspace: 500}, Overage{Workspaces: 1}},
		{"a workspace exactly at the limit is not over", Thresholds{Workspace: 1400}, Overage{}},
		{"private spaces over 100", Thresholds{User: 100}, Overage{PrivateSpaces: 1}},
		{"a shared space is never counted against the per-user limit", Thresholds{User: 5}, Overage{PrivateSpaces: 2}},
		{"repositories over 60", Thresholds{Repo: 60}, Overage{RepoSpaces: 2}},
		{"a repository exactly at the cap is not over", Thresholds{Repo: 100}, Overage{RepoSpaces: 1}},
		{"unversioned files over 250", Thresholds{Unversioned: 250}, Overage{UnversionedSpaces: 2}},
		{"a private space exactly at the quota is not over", Thresholds{User: 350}, Overage{}},
		{"unversioned files exactly at the cap are not over", Thresholds{Unversioned: 300}, Overage{UnversionedSpaces: 1}},
	}
	for _, tt := range tests {
		got, err := s.Over(context.Background(), tt.t)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		want := tt.want
		want.WorkspacesOf, want.PrivateSpacesOf, want.Spaces = 2, 2, 4
		if got != want {
			t.Errorf("%s: %+v, want %+v", tt.name, got, want)
		}
	}
}

func TestOverEndsWithTheContextAndNamesAnUnreadableSpace(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	ctx, cancel := context.WithCancel(context.Background())
	asked := 0
	files := measuredFiles{asked: &asked, hook: cancel}
	if _, err := New(sqlDB, Limits{}, files).Over(ctx, Thresholds{Repo: 1}); !errors.Is(err, context.Canceled) || asked != 1 {
		t.Fatalf("a count canceled while it measured went on: %v after %d spaces", err, asked)
	}
	_, err := New(sqlDB, Limits{}, measuredFiles{err: errors.New("disk")}).Over(context.Background(), Thresholds{Repo: 1})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("an unreadable space: %v", err)
	}
}

func TestOverNamesAFailedDatabaseReadAsUnavailable(t *testing.T) {
	for name, table := range map[string]string{"the attachments": "app_attachments", "the spaces": "spaces", "the workspaces": "workspaces"} {
		sqlDB := twoWorkspaces(t)
		if _, err := sqlDB.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
			t.Fatal(err)
		}
		if _, err := sqlDB.Exec(`ALTER TABLE ` + table + ` RENAME TO gone`); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_, err := New(sqlDB, Limits{}, measuredFiles{}).Over(context.Background(), Thresholds{Repo: 1})
		var un *UnavailableError
		if !errors.As(err, &un) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOverEndsWithTheContextWhenItIsCanceledDuringTheLastMeasurement(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	ctx, cancel := context.WithCancel(context.Background())
	asked := 0
	files := measuredFiles{asked: &asked, hook: func() {
		if asked == 4 {
			cancel()
		}
	}}
	got, err := New(sqlDB, Limits{}, files).Over(ctx, Thresholds{Repo: 1})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled on the last measurement: answered %+v with error %v", got, err)
	}
}

func TestOverDoesNotCountAReplacementSharedSpaceAsPrivate(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'a', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'W1')`,
		`INSERT INTO spaces (id, workspace_id, kind, name, owner_id) VALUES (1, 1, 'private', 'P1', 1)`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	replaced := false
	files := measuredFiles{by: map[int64]measured{1: {500, 0}}, hook: func() {
		if replaced {
			return
		}
		replaced = true
		for _, q := range []string{
			`DELETE FROM spaces WHERE id = 1`,
			`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (1, 1, 'shared', 'S1')`,
		} {
			if _, err := sqlDB.ExecContext(ctx, q); err != nil {
				t.Error(err)
			}
		}
	}}
	got, err := New(sqlDB, Limits{}, files).Over(ctx, Thresholds{User: 100})
	if err != nil {
		t.Fatal(err)
	}
	if got.PrivateSpaces != 0 || got.PrivateSpacesOf != 0 || got.Spaces != 0 {
		t.Fatalf("counted the shared replacement as a private space: %+v", got)
	}
}

type cancelsAtOnce struct{ context.Context }

func (cancelsAtOnce) Err() error { return context.Canceled }

func TestOverMeasuresNothingForACountThatIsAlreadyCanceled(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	asked := 0
	_, err := New(sqlDB, Limits{}, measuredFiles{asked: &asked}).Over(cancelsAtOnce{context.Background()}, Thresholds{Repo: 1})
	if !errors.Is(err, context.Canceled) || asked != 0 {
		t.Fatalf("a canceled count: %v after %d measurements", err, asked)
	}
}
