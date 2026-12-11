package quota

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

type countedFiles struct {
	versioned, unversioned map[int64]int64
	versionedErr           map[int64]error
	unversionedErr         map[int64]error
	cold                   map[int64]bool
	asked                  []int64
	walked                 []int64
	after                  func()
}

func (f *countedFiles) Usage(sp access.Space) (int64, int64, error) {
	f.walked = append(f.walked, sp.ID)
	return f.versioned[sp.ID], f.unversioned[sp.ID], nil
}

func (f *countedFiles) Kept(sp access.Space) (int64, int64, error, error, bool) {
	f.asked = append(f.asked, sp.ID)
	if f.after != nil {
		f.after()
	}
	return f.versioned[sp.ID], f.unversioned[sp.ID], f.versionedErr[sp.ID], f.unversionedErr[sp.ID], !f.cold[sp.ID]
}

type walkingFiles struct{ walked int }

func (f *walkingFiles) Usage(access.Space) (int64, int64, error) {
	f.walked++
	return 1, 1, nil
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
	if got.VersionedErr != nil || got.UnversionedErr != nil || got.AttachmentsErr != nil {
		t.Fatalf("errors %v %v %v", got.VersionedErr, got.UnversionedErr, got.AttachmentsErr)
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
	if other.VersionedErr != nil || other.UnversionedErr != nil || other.AttachmentsErr != nil || other.Versioned != 1000 || other.Unversioned != 2000 || other.Attachments != 5500 {
		t.Fatalf("the other workspace's totals %+v", other)
	}
}

func TestEachCategoryFailsOnItsOwnAndTheOthersAreStillCounted(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	sqlDB.SetMaxOpenConns(1)
	files := &countedFiles{
		versioned:      map[int64]int64{1: 100, 2: 10},
		unversioned:    map[int64]int64{1: 200, 2: 20},
		unversionedErr: map[int64]error{3: errors.New("the large files are unreadable")},
	}
	s := New(sqlDB, Limits{}, files)
	addPhoto(t, s, "a", 1, 50, 5)

	got := s.WorkspaceTotals(context.Background(), 1)
	if got.VersionedErr != nil || got.Versioned != 110 {
		t.Fatalf("a readable Git count was lost to an unreadable large-file directory: %+v", got)
	}
	if got.UnversionedErr == nil || got.Unversioned != 0 {
		t.Fatalf("the unreadable large files left a partial count: %+v", got)
	}
	if got.AttachmentsErr != nil || got.Attachments != 55 {
		t.Fatalf("photos %+v", got)
	}

	files.unversionedErr, files.versionedErr = nil, map[int64]error{3: errors.New("the history is unreadable")}
	got = s.WorkspaceTotals(context.Background(), 1)
	if got.VersionedErr == nil || got.Versioned != 0 || got.UnversionedErr != nil || got.Unversioned != 220 {
		t.Fatalf("an unreadable history: %+v", got)
	}

	if _, err := sqlDB.Exec(`ALTER TABLE app_attachments RENAME TO gone`); err != nil {
		t.Fatal(err)
	}
	files.versionedErr = nil
	got = s.WorkspaceTotals(context.Background(), 1)
	if got.AttachmentsErr == nil || got.VersionedErr != nil || got.UnversionedErr != nil || got.Versioned != 110 || got.Unversioned != 220 {
		t.Fatalf("photos unreadable: %+v", got)
	}
}

func TestACapacityCountReadsKeptCountersAndNeverMeasuresASpace(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	files := &countedFiles{
		versioned:   map[int64]int64{1: 100, 2: 10, 3: 1},
		unversioned: map[int64]int64{1: 200, 2: 20, 3: 2},
		cold:        map[int64]bool{2: true},
	}
	got := New(sqlDB, Limits{}, files).WorkspaceTotals(context.Background(), 1)
	if len(files.walked) != 0 {
		t.Fatalf("spaces %v were measured by walking their files", files.walked)
	}
	if got.VersionedErr == nil || got.UnversionedErr == nil || got.Versioned != 0 || got.Unversioned != 0 {
		t.Fatalf("a space with no kept counters was counted as zero: %+v", got)
	}

	plain := &walkingFiles{}
	got = New(sqlDB, Limits{}, plain).WorkspaceTotals(context.Background(), 1)
	if plain.walked != 0 || got.VersionedErr == nil || got.UnversionedErr == nil {
		t.Fatalf("a knowledge base with no counters was walked (%d) or counted: %+v", plain.walked, got)
	}
}

func TestWithoutAKnowledgeBaseTheDocumentsAreNotZeroButUnavailable(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	if got := New(sqlDB, Limits{}, nil).WorkspaceTotals(context.Background(), 1); got.VersionedErr == nil || got.UnversionedErr == nil {
		t.Fatalf("no files were reported as zero: %+v", got)
	}
}

func TestACanceledCountStopsBetweenSpacesAndBeforeTheFirst(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	ctx, cancel := context.WithCancel(context.Background())
	files := &countedFiles{after: cancel}
	got := New(sqlDB, Limits{}, files).WorkspaceTotals(ctx, 1)
	if !errors.Is(got.VersionedErr, context.Canceled) || !errors.Is(got.UnversionedErr, context.Canceled) || len(files.asked) != 1 {
		t.Fatalf("%+v after %v", got, files.asked)
	}

	files = &countedFiles{}
	got = New(sqlDB, Limits{}, files).WorkspaceTotals(ctx, 1)
	if len(files.asked) != 0 || got.VersionedErr == nil || got.AttachmentsErr == nil {
		t.Fatalf("a canceled request still read: %+v after %v", got, files.asked)
	}
}

func TestACategorySumThatOverflowsIsUnavailableNeverWrapped(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	sqlDB.SetMaxOpenConns(1)
	files := &countedFiles{
		versioned:   map[int64]int64{1: math.MaxInt64, 2: 1},
		unversioned: map[int64]int64{1: 1 << 61, 2: 1 << 61, 3: 1 << 61},
	}
	s := New(sqlDB, Limits{}, files)
	addPhoto(t, s, "a", 1, 1<<62-1, 0)
	addPhoto(t, s, "b", 2, 1<<62-1, 0)

	got := s.WorkspaceTotals(context.Background(), 1)
	if got.VersionedErr == nil || got.Versioned != 0 {
		t.Fatalf("versioned wrapped: %+v", got)
	}
	if got.UnversionedErr == nil || got.Unversioned != 0 {
		t.Fatalf("unversioned went past what can be added: %+v", got)
	}
	if got.AttachmentsErr == nil || got.Attachments != 0 {
		t.Fatalf("photos wrapped: %+v", got)
	}
}

func TestANegativeCounterIsUnavailableNeverMeasured(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	files := &countedFiles{versioned: map[int64]int64{1: -5, 2: 10}, unversioned: map[int64]int64{1: 5}}
	got := New(sqlDB, Limits{}, files).WorkspaceTotals(context.Background(), 1)
	if got.VersionedErr == nil || got.Versioned != 0 || got.UnversionedErr != nil || got.Unversioned != 5 {
		t.Fatalf("%+v", got)
	}
}
