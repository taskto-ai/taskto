package knowledge

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
)

func writtenSpace(t *testing.T, dir string, sp access.Space) (versioned, unversioned int64) {
	t.Helper()
	first := New(dir, Options{LargeFileSize: 150})
	must[Result](t)(first.Put(ctx, sp, "a.md", []byte("hello"), "", alice, ""))
	must[Result](t)(first.Put(ctx, sp, "big.bin", bytesOf(200, 'b'), "", alice, ""))
	v, u, vErr, uErr, ok := first.Kept(sp)
	if !ok || vErr != nil || uErr != nil {
		t.Fatalf("setup: Kept = %d, %d, %v, %v, %v", v, u, vErr, uErr, ok)
	}
	return v, u
}

func TestWarmCountsASpaceAfterARestartWithoutAWrite(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	v, u := writtenSpace(t, dir, sp)

	restarted := New(dir, Options{LargeFileSize: 150})
	if _, _, _, _, ok := restarted.Kept(sp); ok {
		t.Fatal("a restarted store already had counters")
	}
	done, err := restarted.Warm(ctx, sp)
	if !done || err != nil {
		t.Fatalf("Warm = %v, %v", done, err)
	}
	kv, ku, vErr, uErr, ok := restarted.Kept(sp)
	if !ok || vErr != nil || uErr != nil || !near(v, kv) || ku != u {
		t.Fatalf("after Warm Kept = %d, %d, %v, %v, %v; want %d, %d", kv, ku, vErr, uErr, ok, v, u)
	}
	measured := 0
	restarted.afterMeasure = func(access.Space) { measured++ }
	if _, _, err := restarted.Usage(sp); err != nil || measured != 0 {
		t.Fatalf("Usage walked the space again after the warm-up: %d measurements, %v", measured, err)
	}
}

func TestWarmLeavesTheCountersOfASpaceThatAlreadyHasThem(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("hello"), "", alice, ""))
	st := s.state(sp.ID)
	_, gen, _ := st.published()
	if done, err := s.Warm(ctx, sp); !done || err != nil {
		t.Fatalf("Warm = %v, %v", done, err)
	}
	if _, after, _ := st.published(); after != gen {
		t.Fatal("Warm published the counters of a space that already had them")
	}
}

func TestWarmCountsNothingForASpaceThatIsGoneOrReplaced(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	sp.Generation = 7
	writtenSpace(t, dir, sp)

	cases := map[string]func(access.Space) (bool, error){
		"the row is gone":           func(access.Space) (bool, error) { return false, nil },
		"another generation has it": func(s access.Space) (bool, error) { return s.Generation != 7, nil },
	}
	for name, exists := range cases {
		t.Run(name, func(t *testing.T) {
			restarted := New(dir, Options{LargeFileSize: 150})
			restarted.SetSpaceCheck(exists)
			if done, err := restarted.Warm(ctx, sp); !done || err != nil {
				t.Fatalf("Warm = %v, %v", done, err)
			}
			if _, _, _, _, ok := restarted.Kept(sp); ok {
				t.Fatal("counters were kept for a space that does not exist any more")
			}
		})
	}
}

func TestWarmDoesNotCountASpaceThisStoreRemoved(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	sp.Generation = 3
	writtenSpace(t, dir, sp)

	s := New(dir, Options{LargeFileSize: 150})
	if err := s.RemoveSpace(sp); err != nil {
		t.Fatal(err)
	}
	other := New(dir, Options{LargeFileSize: 150})
	must[Result](t)(other.Put(ctx, sp, "late.md", []byte("late"), "", alice, ""))
	if _, err := os.Lstat(sp.Dir(dir)); err != nil {
		t.Fatal(err)
	}
	if done, err := s.Warm(ctx, sp); !done || err != nil {
		t.Fatalf("Warm = %v, %v", done, err)
	}
	if _, _, _, _, ok := s.Kept(sp); ok {
		t.Fatal("counters were kept for a space this store removed")
	}
}

func TestWarmCountsTheSpaceThatReplacedARemovedOne(t *testing.T) {
	dir := t.TempDir()
	old := writable(1)
	old.Generation = 3
	writtenSpace(t, dir, old)

	s := New(dir, Options{LargeFileSize: 150})
	if err := s.RemoveSpace(old); err != nil {
		t.Fatal(err)
	}
	replacement := old
	replacement.Generation = 4
	other := New(dir, Options{LargeFileSize: 150})
	must[Result](t)(other.Put(ctx, replacement, "n.md", []byte("new"), "", alice, ""))

	s.SetSpaceCheck(func(sp access.Space) (bool, error) { return sp.Generation == 4, nil })
	if done, err := s.Warm(ctx, replacement); !done || err != nil {
		t.Fatalf("Warm = %v, %v", done, err)
	}
	if _, _, _, _, ok := s.Kept(replacement); !ok {
		t.Fatal("the replacement space was not counted")
	}
}

func TestWarmDoesNotWaitForASpaceThatIsBusy(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	writtenSpace(t, dir, sp)
	restarted := New(dir, Options{LargeFileSize: 150})

	st := restarted.lockSpace(sp, true, false)
	finished := make(chan bool, 1)
	go func() {
		done, _ := restarted.Warm(ctx, sp)
		finished <- done
	}()
	select {
	case done := <-finished:
		if done {
			t.Fatal("Warm reported a busy space as counted")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Warm waited for the space's lock")
	}
	st.mu.Unlock()

	if done, err := restarted.Warm(ctx, sp); !done || err != nil {
		t.Fatalf("Warm once free = %v, %v", done, err)
	}
	if _, _, _, _, ok := restarted.Kept(sp); !ok {
		t.Fatal("the space was not counted once it was free")
	}
}

func TestWarmHoldsTheWriteLockWhileItCounts(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	writtenSpace(t, dir, sp)
	restarted := New(dir, Options{LargeFileSize: 150})

	entered, release := make(chan struct{}), make(chan struct{})
	restarted.SetSpaceCheck(func(access.Space) (bool, error) {
		close(entered)
		<-release
		return true, nil
	})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, _ = restarted.Warm(ctx, sp)
	}()
	select {
	case <-entered:
	case <-finished:
		t.Fatal("the warm-up counted the space without asking whether it still exists")
	case <-time.After(5 * time.Second):
		t.Fatal("the warm-up never reached the space")
	}
	if st := restarted.tryLockSpace(sp); st != nil {
		st.mu.Unlock()
		t.Fatal("a writer got the space while the warm-up counted it")
	}
	close(release)
	<-finished
}

func TestWarmEndsWhenTheContextEnds(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	writtenSpace(t, dir, sp)
	restarted := New(dir, Options{LargeFileSize: 150})
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := restarted.Warm(cancelled, sp); !errors.Is(err, context.Canceled) {
		t.Fatalf("Warm = %v, want the context's error", err)
	}
	if _, _, _, _, ok := restarted.Kept(sp); ok {
		t.Fatal("a cancelled warm-up kept counters")
	}
}

func TestWarmAllCountsEverySpaceAndRetriesABusyOne(t *testing.T) {
	dir := t.TempDir()
	one, two := writable(1), writable(2)
	writtenSpace(t, dir, one)
	writtenSpace(t, dir, two)
	restarted := New(dir, Options{LargeFileSize: 150})

	st := restarted.lockSpace(one, true, false)
	err := restarted.WarmAll(ctx, WarmUp{
		Spaces: func(context.Context) ([]access.Space, error) {
			return []access.Space{one, two}, nil
		},
		RetryEvery: time.Millisecond,
		Rounds:     3,
	})
	if err != nil {
		t.Fatal(err)
	}
	st.mu.Unlock()
	if _, _, _, _, ok := restarted.Kept(two); !ok {
		t.Fatal("the free space was not counted while the other was busy")
	}
	if _, _, _, _, ok := restarted.Kept(one); ok {
		t.Fatal("a space that stayed busy for every round was counted")
	}

	st = restarted.lockSpace(one, true, false)
	freed := make(chan struct{})
	go func() {
		time.Sleep(20 * time.Millisecond)
		st.mu.Unlock()
		close(freed)
	}()
	err = restarted.WarmAll(ctx, WarmUp{
		Spaces: func(context.Context) ([]access.Space, error) {
			return []access.Space{one}, nil
		},
		RetryEvery: 10 * time.Millisecond,
		Rounds:     50,
	})
	<-freed
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, ok := restarted.Kept(one); !ok {
		t.Fatal("a space busy at first was not counted at a later round")
	}
}

func TestWarmAllEndsDuringItsWaitBetweenRounds(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	writtenSpace(t, dir, sp)
	restarted := New(dir, Options{LargeFileSize: 150})
	st := restarted.lockSpace(sp, true, false)
	defer st.mu.Unlock()

	waiting, cancel := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() {
		result <- restarted.WarmAll(waiting, WarmUp{
			Spaces:     func(context.Context) ([]access.Space, error) { return []access.Space{sp}, nil },
			RetryEvery: time.Hour,
			Rounds:     3,
		})
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("WarmAll = %v, want the context's error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("WarmAll kept waiting after its context ended")
	}
}

func TestWarmAllReportsAFailedListing(t *testing.T) {
	s, _ := newStore(t, Options{})
	boom := errors.New("no database")
	err := s.WarmAll(ctx, WarmUp{Spaces: func(context.Context) ([]access.Space, error) { return nil, boom }, Rounds: 1})
	if !errors.Is(err, boom) {
		t.Fatalf("WarmAll = %v, want the listing's error", err)
	}
}
