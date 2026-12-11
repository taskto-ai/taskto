package quota

import (
	"context"
	"errors"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

type countedFiles struct {
	versioned, unversioned map[int64]int64
	failing                map[int64]bool
	asked                  []int64
	after                  func()
}

func (f *countedFiles) Usage(sp access.Space) (int64, int64, error) {
	f.asked = append(f.asked, sp.ID)
	if f.after != nil {
		f.after()
	}
	if f.failing[sp.ID] {
		return 0, 0, errors.New("unreadable")
	}
	return f.versioned[sp.ID], f.unversioned[sp.ID], nil
}

func addPhoto(t *testing.T, s *Service, id string, space, size, thumb int64) {
	t.Helper()
	if _, err := s.db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO app_attachments (id, app_id, space_id, field, status, size, received, content_type, thumb_size)
		VALUES (?, 1, ?, 'photo', 'ready', ?, ?, 'image/png', ?)`, strings.Repeat(id, 32), space, size, size, thumb); err != nil {
		t.Fatal(err)
	}
}

func TestTheTotalsAreTheCurrentWorkspacesOnly(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	sqlDB.SetMaxOpenConns(1)
	files := &countedFiles{
		versioned:   map[int64]int64{1: 100, 2: 10, 3: 1, 4: 1000},
		unversioned: map[int64]int64{1: 200, 2: 20, 3: 2, 4: 2000},
	}
	s := New(sqlDB, Limits{}, files)
	addPhoto(t, s, "a", 1, 50, 5)
	addPhoto(t, s, "b", 2, 7, 0)
	addPhoto(t, s, "c", 4, 5000, 500)

	got := s.WorkspaceTotals(context.Background(), 1)
	if got.KnowledgeErr != nil || got.AttachmentsErr != nil {
		t.Fatalf("errors %v %v", got.KnowledgeErr, got.AttachmentsErr)
	}
	if got.Versioned != 111 || got.Unversioned != 222 || got.Attachments != 62 {
		t.Fatalf("totals %+v", got)
	}
	for _, id := range files.asked {
		if id == 4 {
			t.Fatal("a space of another workspace was measured")
		}
	}

	other := s.WorkspaceTotals(context.Background(), 2)
	if other.KnowledgeErr != nil || other.AttachmentsErr != nil || other.Versioned != 1000 || other.Unversioned != 2000 || other.Attachments != 5500 {
		t.Fatalf("the other workspace's totals %+v", other)
	}
}

func TestAFailedCategoryIsUnavailableAndTheOtherIsStillCounted(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	sqlDB.SetMaxOpenConns(1)
	files := &countedFiles{versioned: map[int64]int64{1: 100}, failing: map[int64]bool{3: true}}
	s := New(sqlDB, Limits{}, files)
	addPhoto(t, s, "a", 1, 50, 5)

	got := s.WorkspaceTotals(context.Background(), 1)
	if got.KnowledgeErr == nil || got.Versioned != 0 || got.Unversioned != 0 {
		t.Fatalf("a space that could not be measured left a partial count: %+v", got)
	}
	if got.AttachmentsErr != nil || got.Attachments != 55 {
		t.Fatalf("photos %+v", got)
	}

	if _, err := sqlDB.Exec(`ALTER TABLE app_attachments RENAME TO gone`); err != nil {
		t.Fatal(err)
	}
	files.failing = nil
	got = s.WorkspaceTotals(context.Background(), 1)
	if got.AttachmentsErr == nil || got.KnowledgeErr != nil || got.Versioned != 100 {
		t.Fatalf("photos unreadable: %+v", got)
	}
}

func TestWithoutAKnowledgeBaseTheDocumentsAreNotZeroButUnavailable(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	if got := New(sqlDB, Limits{}, nil).WorkspaceTotals(context.Background(), 1); got.KnowledgeErr == nil {
		t.Fatalf("no files were reported as zero: %+v", got)
	}
}

func TestACanceledCountStopsBetweenSpaces(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	ctx, cancel := context.WithCancel(context.Background())
	files := &countedFiles{after: cancel}
	got := New(sqlDB, Limits{}, files).WorkspaceTotals(ctx, 1)
	if !errors.Is(got.KnowledgeErr, context.Canceled) || len(files.asked) != 1 {
		t.Fatalf("%+v after %v", got, files.asked)
	}
}
