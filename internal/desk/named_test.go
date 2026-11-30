package desk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestACreatedDeskHoldsTheGivenLayoutOrAnEmptyOne(t *testing.T) {
	sqlDB, service := deskService(t)
	ctx := context.Background()
	empty, err := service.Create(ctx, 1, 1, "  Acme  ", nil)
	if err != nil || empty.Name != "Acme" || empty.ID == 0 || empty.Version != 1 || string(empty.Layout) != string(emptyLayout) {
		t.Fatalf("empty desk = %+v, err %v", empty, err)
	}
	null, err := service.Create(ctx, 1, 1, "Null", []byte(`null`))
	if err != nil || string(null.Layout) != string(emptyLayout) {
		t.Fatalf("null layout desk = %+v, err %v", null, err)
	}
	raw := homeLayout(1, "boards")
	copied, err := service.Create(ctx, 1, 1, "Launch", raw)
	if err != nil || string(copied.Layout) != normalized(t, 1, raw) {
		t.Fatalf("copied desk = %+v, err %v", copied, err)
	}
	if got := storedOf(t, sqlDB, copied.ID); got.layout != normalized(t, 1, raw) || got.version != 1 {
		t.Fatalf("stored = %+v", got)
	}
	list, err := service.List(ctx, 1, 1)
	if err != nil || len(list.Desks) != 4 || list.Desks[0].ID != 0 || list.Desks[1].Name != "Acme" || list.Desks[2].Name != "Null" || list.Desks[3].Name != "Launch" {
		t.Fatalf("list = %+v, err %v", list, err)
	}
	if _, err := service.Create(ctx, 1, 1, "Bad", homeLayout(2, "home")); err == nil {
		t.Fatal("a layout of another workspace was accepted")
	}
	if deskRows(t, sqlDB, `name = 'Bad'`) != 0 {
		t.Fatal("a refused layout left a desk")
	}
}

func TestADeskNameIsTrimmedBoundedAndUniqueIgnoringCase(t *testing.T) {
	sqlDB, service := deskService(t)
	ctx := context.Background()
	for _, name := range []string{"", "   ", "\t", "a\nb", "a\x00b", strings.Repeat("x", MaxNameRunes+1), "\xff"} {
		if _, err := service.Create(ctx, 1, 1, name, nil); !errors.Is(err, ErrNameInvalid) {
			t.Fatalf("name %q: err = %v", name, err)
		}
	}
	if _, err := service.Create(ctx, 1, 1, strings.Repeat("é", MaxNameRunes), nil); err != nil {
		t.Fatalf("a name of exactly the limit in characters was refused: %v", err)
	}
	if _, err := service.Create(ctx, 1, 1, "Acme", nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Acme", "acme", " ACME ", "AcMe"} {
		if _, err := service.Create(ctx, 1, 1, name, nil); !errors.Is(err, ErrNameTaken) {
			t.Fatalf("name %q: err = %v, want taken", name, err)
		}
	}
	if got := deskRows(t, sqlDB, `name <> ''`); got != 2 {
		t.Fatalf("%d named desks", got)
	}
}

func TestATwentyFirstDeskIsRefusedAndADeletionFreesASlot(t *testing.T) {
	sqlDB, service := deskService(t)
	ctx := context.Background()
	var first Desk
	for i := 0; i < MaxNamedDesks; i++ {
		d, err := service.Create(ctx, 1, 1, fmt.Sprintf("Desk %d", i), nil)
		if err != nil {
			t.Fatalf("desk %d: %v", i, err)
		}
		if i == 0 {
			first = d
		}
	}
	if _, err := service.Create(ctx, 1, 1, "One more", nil); !errors.Is(err, ErrLimit) {
		t.Fatalf("21st desk: err = %v", err)
	}
	if got := deskRows(t, sqlDB, `name <> ''`); got != MaxNamedDesks {
		t.Fatalf("%d desks", got)
	}
	if err := service.Delete(ctx, 1, 1, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Create(ctx, 1, 1, "One more", nil); err != nil {
		t.Fatalf("after a deletion: %v", err)
	}
}

func TestTheLimitAndNamesAreKeptWhenCreatesRace(t *testing.T) {
	sqlDB, service := deskService(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	var mu sync.Mutex
	made, refused := 0, 0
	for i := 0; i < MaxNamedDesks+10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := service.Create(ctx, 1, 1, fmt.Sprintf("Desk %d", i), nil)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				made++
			} else if errors.Is(err, ErrLimit) {
				refused++
			} else {
				t.Errorf("create: %v", err)
			}
		}()
	}
	wg.Wait()
	if made != MaxNamedDesks || refused != 10 || deskRows(t, sqlDB, `name <> ''`) != MaxNamedDesks {
		t.Fatalf("made %d, refused %d", made, refused)
	}
}

func TestRacingCreatesOfOneNameInDifferentCasesMakeExactlyOneDesk(t *testing.T) {
	sqlDB, service := deskService(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins, taken := 0, 0
	for _, name := range []string{"Same", "same", "SAME", "sAmE"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := service.Create(ctx, 1, 1, name, nil)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				wins++
			case errors.Is(err, ErrNameTaken):
				taken++
			default:
				t.Errorf("create %q: %v", name, err)
			}
		}()
	}
	wg.Wait()
	if wins != 1 || taken != 3 || deskRows(t, sqlDB, `name <> ''`) != 1 {
		t.Fatalf("wins %d, taken %d", wins, taken)
	}
}

func TestAPersonWhoLeftCannotCreateADesk(t *testing.T) {
	sqlDB, service := deskService(t)
	if _, err := sqlDB.Exec(`DELETE FROM memberships`); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Create(context.Background(), 1, 1, "Acme", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if deskRows(t, sqlDB, `1 = 1`) != 0 {
		t.Fatal("a desk was made for a non-member")
	}
}

func TestARenameNeedsTheCurrentVersionAndAFreeName(t *testing.T) {
	_, service := deskService(t)
	ctx := context.Background()
	acme, err := service.Create(ctx, 1, 1, "Acme", homeLayout(1, "home"))
	if err != nil {
		t.Fatal(err)
	}
	launch, err := service.Create(ctx, 1, 1, "Launch", nil)
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := service.Rename(ctx, 1, 1, acme.ID, acme.Version, " Acme Inc ")
	if err != nil || renamed.Name != "Acme Inc" || renamed.Version != acme.Version || string(renamed.Layout) != string(acme.Layout) {
		t.Fatalf("renamed = %+v, err %v", renamed, err)
	}
	saved, err := service.SaveLayout(ctx, 1, 1, acme.ID, renamed.Version, homeLayout(1, "apps"))
	if err != nil || saved.Name != "Acme Inc" || saved.Version != renamed.Version+1 {
		t.Fatalf("a layout save after a rename = %+v, err %v", saved, err)
	}
	current, err := service.Rename(ctx, 1, 1, acme.ID, acme.Version, "Stale")
	if !errors.Is(err, ErrChanged) || current.Name != "Acme Inc" || current.Version != saved.Version {
		t.Fatalf("stale rename = %+v, err %v", current, err)
	}
	renamed = saved
	if _, err := service.Rename(ctx, 1, 1, acme.ID, renamed.Version, "LAUNCH"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("taken: %v", err)
	}
	if _, err := service.Rename(ctx, 1, 1, acme.ID, renamed.Version, "   "); !errors.Is(err, ErrNameInvalid) {
		t.Fatalf("blank: %v", err)
	}
	same, err := service.Rename(ctx, 1, 1, acme.ID, renamed.Version, "ACME INC")
	if err != nil || same.Name != "ACME INC" {
		t.Fatalf("a desk's own name in another case = %+v, err %v", same, err)
	}
	if got, err := service.Get(ctx, 1, 1, launch.ID); err != nil || got.Name != "Launch" || got.Version != launch.Version {
		t.Fatalf("another desk changed: %+v, err %v", got, err)
	}
	if _, err := service.Rename(ctx, 1, 1, 9999, 1, "Nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

func TestTheMainDeskCannotBeRenamedOrDeleted(t *testing.T) {
	sqlDB, service := deskService(t)
	ctx := context.Background()
	if _, err := service.Rename(ctx, 1, 1, 0, 0, "Mine"); !errors.Is(err, ErrMain) {
		t.Fatalf("rename virtual main: %v", err)
	}
	if err := service.Delete(ctx, 1, 1, 0); !errors.Is(err, ErrMain) {
		t.Fatalf("delete virtual main: %v", err)
	}
	main, err := service.SaveLayout(ctx, 1, 1, 0, 0, homeLayout(1, "home"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Rename(ctx, 1, 1, main.ID, main.Version, "Mine"); !errors.Is(err, ErrMain) {
		t.Fatalf("rename saved main by id: %v", err)
	}
	if err := service.Delete(ctx, 1, 1, main.ID); !errors.Is(err, ErrMain) {
		t.Fatalf("delete saved main by id: %v", err)
	}
	if got := storedOf(t, sqlDB, main.ID); got.version != main.Version {
		t.Fatalf("main changed: %+v", got)
	}
	var name string
	if err := sqlDB.QueryRow(`SELECT name FROM desks WHERE id = ?`, main.ID).Scan(&name); err != nil || name != "" {
		t.Fatalf("main name = %q, err %v", name, err)
	}
}

func TestADeletedDeskIsGoneAndItsIDIsNotGivenAgain(t *testing.T) {
	_, service := deskService(t)
	ctx := context.Background()
	acme, err := service.Create(ctx, 1, 1, "Acme", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Delete(ctx, 1, 1, acme.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Get(ctx, 1, 1, acme.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	if err := service.Delete(ctx, 1, 1, acme.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	again, err := service.Create(ctx, 1, 1, "Acme", nil)
	if err != nil || again.ID == acme.ID {
		t.Fatalf("recreated = %+v, err %v", again, err)
	}
	if _, err := service.SaveLayout(ctx, 1, 1, acme.ID, 1, homeLayout(1, "home")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a save to the deleted id: %v", err)
	}
}

func TestAnOrderMustBeAPermutationOfTheNamedDesks(t *testing.T) {
	sqlDB, service := deskService(t)
	ctx := context.Background()
	main, err := service.SaveLayout(ctx, 1, 1, 0, 0, homeLayout(1, "home"))
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, name := range []string{"A", "B", "C"} {
		d, err := service.Create(ctx, 1, 1, name, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, d.ID)
	}
	names := func() string {
		t.Helper()
		list, err := service.List(ctx, 1, 1)
		if err != nil || list.Desks[0].ID != main.ID {
			t.Fatalf("list = %+v, err %v", list, err)
		}
		var out []string
		for _, d := range list.Desks[1:] {
			out = append(out, d.Name)
		}
		return strings.Join(out, "")
	}
	if names() != "ABC" {
		t.Fatalf("created order = %s", names())
	}
	bad := [][]int64{nil, {}, ids[:2], {ids[0], ids[1], ids[1]}, {ids[0], ids[1], ids[2], ids[2]}, {ids[0], ids[1], 9999}, {main.ID, ids[0], ids[1], ids[2]}, {0, ids[0], ids[1], ids[2]}, {ids[0], ids[1], ids[2], 0}}
	for _, order := range bad {
		if _, err := service.Order(ctx, 1, 1, order); !errors.Is(err, ErrOrder) {
			t.Fatalf("order %v: err = %v", order, err)
		}
	}
	if names() != "ABC" {
		t.Fatalf("a refused order changed the list: %s", names())
	}
	list, err := service.Order(ctx, 1, 1, []int64{ids[2], ids[0], ids[1]})
	if err != nil || list.Desks[0].ID != main.ID || list.Desks[1].Name != "C" || list.Desks[2].Name != "A" || list.Desks[3].Name != "B" {
		t.Fatalf("ordered = %+v, err %v", list, err)
	}
	if names() != "CAB" {
		t.Fatalf("stored order = %s", names())
	}
	later, err := service.Create(ctx, 1, 1, "D", nil)
	if err != nil {
		t.Fatal(err)
	}
	if names() != "CABD" || later.ID == 0 {
		t.Fatalf("a new desk goes last: %s", names())
	}
	if deskRows(t, sqlDB, `name = '' AND position <> 0`) != 0 {
		t.Fatal("the main desk was given a position")
	}
}

func TestAnOrderWithoutAnIDsListIsRefusedEvenWithNoNamedDesks(t *testing.T) {
	_, service := deskService(t)
	if _, err := service.Order(context.Background(), 1, 1, nil); !errors.Is(err, ErrOrder) {
		t.Fatalf("err = %v", err)
	}
}

func TestAnEmptyOrderIsFineWhenThereAreNoNamedDesks(t *testing.T) {
	_, service := deskService(t)
	list, err := service.Order(context.Background(), 1, 1, []int64{})
	if err != nil || len(list.Desks) != 1 {
		t.Fatalf("list = %+v, err %v", list, err)
	}
}
