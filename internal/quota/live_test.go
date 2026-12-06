package quota

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
)

func TestALowerQuotaRefusesNewBytesAndOnlyThose(t *testing.T) {
	sqlDB, a, _ := twoSpaces(t)
	files := &fakeFiles{size: map[int64]int64{1: 800}}
	s := New(sqlDB, Limits{Workspace: 1000}, files)
	ctx := context.Background()
	if err := s.CheckDB(ctx, a, 100); err != nil {
		t.Fatal(err)
	}

	s.SetLimits(Limits{Workspace: 500})
	var over *Error
	if err := s.CheckDB(ctx, a, 1); !errors.As(err, &over) || over.Limit != 500 {
		t.Fatalf("a write that adds a byte to a workspace over the new quota: %v", err)
	}
	if err := s.CheckDB(ctx, a, 0); err != nil {
		t.Fatalf("a write that adds nothing was refused: %v", err)
	}
	if err := s.CheckDB(ctx, a, -300); err != nil {
		t.Fatalf("a write that frees space was refused: %v", err)
	}
	if files.size[1] != 800 {
		t.Fatal("lowering a quota changed what is stored")
	}

	s.SetLimits(Limits{})
	if err := s.CheckDB(ctx, a, 1<<30); err != nil {
		t.Fatalf("clearing the quota: %v", err)
	}
}

func TestAReservationStartedUnderTheOldQuotaIsCheckedAgainstTheNewOne(t *testing.T) {
	sqlDB, a, _ := twoSpaces(t)
	measuring, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	files := &fakeFiles{size: map[int64]int64{1: 100}, hook: func(int64) error {
		once.Do(func() {
			close(measuring)
			<-release
		})
		return nil
	}}
	s := New(sqlDB, Limits{Workspace: 1000}, files)
	done := make(chan error, 1)
	go func() { done <- s.CheckDB(context.Background(), a, 500) }()
	<-measuring
	s.SetLimits(Limits{Workspace: 300})
	close(release)
	var over *Error
	if err := <-done; !errors.As(err, &over) || over.Limit != 300 {
		t.Fatalf("a reservation measured before the save was granted under the old quota: %v", err)
	}
}

func TestTheArithmeticOfALimitNearTheLargestNumberDoesNotWrap(t *testing.T) {
	sqlDB, a, _ := twoSpaces(t)
	files := &fakeFiles{size: map[int64]int64{1: math.MaxInt64 - 10}}
	s := New(sqlDB, Limits{Workspace: math.MaxInt64}, files)
	ctx := context.Background()
	if err := s.CheckDB(ctx, a, 10); err != nil {
		t.Fatalf("exactly at the limit: %v", err)
	}
	var over *Error
	if err := s.CheckDB(ctx, a, 11); !errors.As(err, &over) {
		t.Fatalf("one byte over a limit near the largest number was allowed: %v", err)
	}
}

func TestAReportAndItsRowsShareOneSnapshotOfTheLimits(t *testing.T) {
	sqlDB, _, _ := twoSpaces(t)
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (7, 'o@example.com', 'O', 'x')`,
		`INSERT INTO spaces (id, workspace_id, kind, name, owner_id) VALUES (3, 1, 'private', 'P', 7)`,
	} {
		if _, err := sqlDB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var s *Service
	files := &fakeFiles{size: map[int64]int64{1: 10, 2: 10, 3: 10}}
	var once sync.Once
	files.hook = func(int64) error {
		once.Do(func() { s.SetLimits(Limits{Workspace: 5, User: 5}) })
		return nil
	}
	s = New(sqlDB, Limits{Workspace: 999, User: 777}, files)
	rep, err := s.Usage(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Quota.Workspace != 999 || rep.Quota.User != 777 {
		t.Fatalf("the report's quota = %+v", rep.Quota)
	}
	var limits []int64
	for _, sp := range rep.Spaces {
		if sp.Owner != nil {
			limits = append(limits, sp.Limit)
		}
	}
	if len(limits) != 1 || limits[0] != 777 {
		t.Fatalf("the private space's row says its limit is %v, the report says 777", limits)
	}
}

func TestAWriteAdmittedWhileUnlimitedCountsAgainstAQuotaSetBeforeItPublishes(t *testing.T) {
	sqlDB, a, b := twoSpaces(t)
	files := &fakeFiles{size: map[int64]int64{1: 100}}
	s := New(sqlDB, Limits{}, files)
	ctx := context.Background()
	inFlight, err := s.Reserve(ctx, sqlDB, a, 500)
	if err != nil {
		t.Fatal(err)
	}
	s.SetLimits(Limits{Workspace: 700})
	var over *Error
	if _, err := s.Reserve(ctx, sqlDB, b, 200); !errors.As(err, &over) || over.Used != 600 {
		t.Fatalf("a write admitted under the new quota ignored one still in flight: %v", err)
	}
	inFlight.Release()
	later, err := s.Reserve(ctx, sqlDB, b, 200)
	if err != nil {
		t.Fatalf("after the first write published: %v", err)
	}
	later.Release()
}

func TestTheSpaceAndTheQuotaOfOneAnswerShareTheSnapshotTheyAreGiven(t *testing.T) {
	sqlDB, _, _ := twoSpaces(t)
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (7, 'o@example.com', 'O', 'x')`,
		`INSERT INTO spaces (id, workspace_id, kind, name, owner_id) VALUES (3, 1, 'private', 'P', 7)`,
	} {
		if _, err := sqlDB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := New(sqlDB, Limits{User: 5}, &fakeFiles{size: map[int64]int64{3: 1}})
	space, ok, err := s.mine(context.Background(), 1, 7, Limits{User: 777})
	if err != nil || !ok || space.Limit != 777 {
		t.Fatalf("the space's limit = %d (%v, %v), want the snapshot's 777", space.Limit, ok, err)
	}
}
