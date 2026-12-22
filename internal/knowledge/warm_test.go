package knowledge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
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
	walked := 0
	s.duringMeasure = func(access.Space) { walked++ }
	if done, err := s.Warm(ctx, sp); !done || err != nil {
		t.Fatalf("Warm = %v, %v", done, err)
	}
	if _, after, _ := st.published(); after != gen || walked != 0 {
		t.Fatalf("Warm counted a space that already had counters: %d walks, counters changed %v", walked, after != gen)
	}
}

func TestWarmKeepsTheCountersAWriteMadeWhileItCounted(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	writtenSpace(t, dir, sp)
	before, _, err := New(dir, Options{LargeFileSize: 150}).Usage(sp)
	if err != nil {
		t.Fatal(err)
	}
	restarted := New(dir, Options{LargeFileSize: 150})
	restarted.afterMeasure = func(access.Space) {
		restarted.afterMeasure = nil
		must[Result](t)(restarted.Put(ctx, sp, "late.md", bytesOf(100, 'l'), "", alice, ""))
	}
	if done, err := restarted.Warm(ctx, sp); !done || err != nil {
		t.Fatalf("Warm = %v, %v", done, err)
	}
	kv, ku, vErr, uErr, ok := restarted.Kept(sp)
	if !ok || vErr != nil || uErr != nil {
		t.Fatalf("Kept = %d, %d, %v, %v, %v", kv, ku, vErr, uErr, ok)
	}
	fv, fu, err := New(dir, Options{LargeFileSize: 150}).Usage(sp)
	if err != nil || kv <= before || !near(kv, fv) || ku != fu {
		t.Fatalf("Warm overwrote the counters of a write made while it counted: kept %d, %d; on disk %d, %d, %d before the write (%v)", kv, ku, fv, fu, before, err)
	}
}

func TestWarmPublishesNothingWhileAWriterHasTheSpace(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	writtenSpace(t, dir, sp)
	restarted := New(dir, Options{LargeFileSize: 150})
	var st *spaceState
	restarted.afterMeasure = func(access.Space) { st = restarted.lockSpace(sp, true, false) }
	finished := make(chan bool, 1)
	go func() {
		done, _ := restarted.Warm(ctx, sp)
		finished <- done
	}()
	select {
	case done := <-finished:
		if done {
			t.Fatal("Warm reported a space counted that a writer held when it came to publish")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Warm waited for the space's lock to publish")
	}
	if _, _, _, _, ok := restarted.Kept(sp); ok {
		t.Fatal("Warm published while a writer held the space")
	}
	st.mu.Unlock()
	restarted.afterMeasure = nil
	if done, err := restarted.Warm(ctx, sp); !done || err != nil {
		t.Fatalf("Warm once free = %v, %v", done, err)
	}
	if _, _, _, _, ok := restarted.Kept(sp); !ok {
		t.Fatal("the space was not counted once it was free")
	}
}

func TestWarmCountsNothingForASpaceThatWentAwayWhileItCounted(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	sp.Generation = 7
	writtenSpace(t, dir, sp)
	cases := map[string]func(access.Space) bool{
		"the row is gone":           func(access.Space) bool { return false },
		"another generation has it": func(s access.Space) bool { return s.Generation != 7 },
	}
	for name, existsAfter := range cases {
		t.Run(name, func(t *testing.T) {
			restarted := New(dir, Options{LargeFileSize: 150})
			counted := false
			restarted.SetSpaceCheck(func(_ context.Context, s access.Space) (bool, error) {
				if counted {
					return existsAfter(s), nil
				}
				return true, nil
			})
			restarted.afterMeasure = func(access.Space) { counted = true }
			if done, err := restarted.Warm(ctx, sp); !done || err != nil {
				t.Fatalf("Warm = %v, %v", done, err)
			}
			if _, _, _, _, ok := restarted.Kept(sp); ok {
				t.Fatal("counters were kept for a space that went away while it was counted")
			}
		})
	}
}

func TestWarmCountsNothingForASpaceThatIsGoneOrReplaced(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	sp.Generation = 7
	writtenSpace(t, dir, sp)

	cases := map[string]func(context.Context, access.Space) (bool, error){
		"the row is gone":           func(context.Context, access.Space) (bool, error) { return false, nil },
		"another generation has it": func(_ context.Context, s access.Space) (bool, error) { return s.Generation != 7, nil },
	}
	for name, exists := range cases {
		t.Run(name, func(t *testing.T) {
			restarted := New(dir, Options{LargeFileSize: 150})
			restarted.SetSpaceCheck(exists)
			walked := false
			restarted.duringMeasure = func(access.Space) { walked = true }
			if done, err := restarted.Warm(ctx, sp); !done || err != nil {
				t.Fatalf("Warm = %v, %v", done, err)
			}
			if _, _, _, _, ok := restarted.Kept(sp); ok || walked {
				t.Fatalf("a space that does not exist any more was walked (%v) or kept (%v)", walked, ok)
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
	walked := false
	s.duringMeasure = func(access.Space) { walked = true }
	if done, err := s.Warm(ctx, sp); !done || err != nil {
		t.Fatalf("Warm = %v, %v", done, err)
	}
	if _, _, _, _, ok := s.Kept(sp); ok || walked {
		t.Fatalf("a space this store removed was walked (%v) or kept (%v)", walked, ok)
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

	s.SetSpaceCheck(func(_ context.Context, sp access.Space) (bool, error) { return sp.Generation == 4, nil })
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

func TestASpaceIsReadAndWrittenWhileItIsBeingCounted(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	writtenSpace(t, dir, sp)
	restarted := New(dir, Options{LargeFileSize: 150})

	counting, release := make(chan struct{}), make(chan struct{})
	restarted.duringMeasure = func(access.Space) {
		close(counting)
		<-release
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, _ = restarted.Warm(ctx, sp)
	}()
	defer func() {
		close(release)
		<-finished
	}()
	select {
	case <-counting:
	case <-time.After(5 * time.Second):
		t.Fatal("the warm-up never started counting")
	}

	served := make(chan error, 1)
	go func() {
		if _, err := restarted.Read(ctx, sp, "a.md", ""); err != nil {
			served <- err
			return
		}
		_, err := restarted.Put(ctx, sp, "during.md", []byte("during"), "", alice, "")
		served <- err
	}()
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("a request during the count failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a read or write of the space waited for the warm-up's count")
	}
}

func TestWarmDoesNotStartCountingAfterTheContextEndedDuringAdmission(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	writtenSpace(t, dir, sp)
	restarted := New(dir, Options{LargeFileSize: 150})
	warming, cancel := context.WithCancel(ctx)
	defer cancel()
	restarted.SetSpaceCheck(func(_ context.Context, _ access.Space) (bool, error) {
		cancel()
		return true, nil
	})
	counted := false
	restarted.duringMeasure = func(access.Space) { counted = true }
	if _, err := restarted.Warm(warming, sp); !errors.Is(err, context.Canceled) {
		t.Fatalf("Warm = %v, want the context's error", err)
	}
	if _, _, _, _, ok := restarted.Kept(sp); ok || counted {
		t.Fatalf("a warm-up cancelled during admission counted the space (%v) or kept counters (%v)", counted, ok)
	}
}

func TestWarmDoesNotPublishAfterTheContextEndedWhileItWasCounted(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	writtenSpace(t, dir, sp)
	restarted := New(dir, Options{LargeFileSize: 150})
	warming, cancel := context.WithCancel(ctx)
	defer cancel()
	asked := 0
	restarted.SetSpaceCheck(func(_ context.Context, _ access.Space) (bool, error) {
		asked++
		if asked == 2 {
			cancel()
		}
		return true, nil
	})
	if _, err := restarted.Warm(warming, sp); !errors.Is(err, context.Canceled) {
		t.Fatalf("Warm = %v, want the context's error", err)
	}
	if _, _, _, _, ok := restarted.Kept(sp); ok {
		t.Fatal("a warm-up cancelled while it asked whether the space still exists kept counters")
	}
}

func TestTheCountsWalksStopWhenTheContextEnds(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	writtenSpace(t, dir, sp)
	root, err := os.OpenRoot(sp.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := gitSizeContext(cancelled, root.FS()); !errors.Is(err, context.Canceled) {
		t.Fatalf("gitSizeContext = %v, want the context's error", err)
	}
	if err := walkObjectsContext(cancelled, root.FS(), func(string, int64) {}); !errors.Is(err, context.Canceled) {
		t.Fatalf("walkObjectsContext = %v, want the context's error", err)
	}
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

func TestWarmNeverKeepsAStaleCountWhateverWritesBetweenTheWalkAndThePublication(t *testing.T) {
	big := func(name string) func(*Store, access.Space) error {
		return func(s *Store, sp access.Space) error {
			_, err := s.Put(ctx, sp, name, bytesOf(300, 'g'), "", alice, "")
			return err
		}
	}
	writers := map[string]func(*Store, access.Space) error{
		"a versioned commit": func(s *Store, sp access.Space) error {
			_, err := s.Put(ctx, sp, "late.md", bytesOf(100, 'l'), "", alice, "")
			return err
		},
		"an unversioned file": big("late.bin"),
		"a delete": func(s *Store, sp access.Space) error {
			_, err := s.Delete(ctx, sp, "a.md", "", alice, "")
			return err
		},
		"a move": func(s *Store, sp access.Space) error {
			_, err := s.Move(ctx, sp, "a.md", "moved.md", "", alice, "")
			return err
		},
		"a deleted unversioned file": func(s *Store, sp access.Space) error {
			_, err := s.Delete(ctx, sp, "big.bin", "", alice, "")
			return err
		},
	}
	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			sp := writable(1)
			writtenSpace(t, dir, sp)
			restarted := New(dir, Options{LargeFileSize: 150})
			restarted.afterMeasure = func(access.Space) {
				restarted.afterMeasure = nil
				if err := write(restarted, sp); err != nil {
					t.Errorf("the write failed: %v", err)
				}
			}
			if _, err := restarted.Warm(ctx, sp); err != nil {
				t.Fatal(err)
			}
			kv, ku, _, _, kept := restarted.Kept(sp)
			fv, fu, err := New(dir, Options{LargeFileSize: 150}).Usage(sp)
			if err != nil {
				t.Fatal(err)
			}
			if kept && (kv-fv > 4<<10 || fv-kv > 4<<10 || ku != fu) {
				t.Fatalf("stale count kept: %d, %d; on disk %d, %d", kv, ku, fv, fu)
			}
		})
	}
}

func TestWarmDoesNotKeepTheEmptyCountOfASpaceWhoseRepositoryAnOversizedUploadCreatedWhileItCounted(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	root, err := access.OpenRoot(dir, sp)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	opts := Options{LargeFileSize: 150, MaxFileSize: 200}
	s := New(dir, opts)
	s.afterMeasure = func(access.Space) {
		s.afterMeasure = nil
		_, err := s.PutFile(ctx, sp, "upload.bin", bytes.NewReader(bytesOf(201, 'x')), "", alice, "")
		if !errors.Is(err, ErrTooLarge) {
			t.Errorf("PutFile = %v, want ErrTooLarge", err)
		}
	}
	done, err := s.Warm(ctx, sp)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, kept := s.Kept(sp); kept || done {
		t.Fatalf("a count taken before the repository existed was kept (%v) or reported done (%v)", kept, done)
	}
	if done, err := s.Warm(ctx, sp); !done || err != nil {
		t.Fatalf("Warm again = %v, %v", done, err)
	}
	kept, _, _, _, ok := s.Kept(sp)
	actual, _, err := New(dir, opts).Usage(sp)
	if err != nil || actual == 0 || !ok || kept != actual {
		t.Fatalf("after counting again kept %d (%v), on disk %d (%v)", kept, ok, actual, err)
	}
}

func TestWarmDoesNotWalkASpaceAWriterCountedBeforeItBegan(t *testing.T) {
	dir := t.TempDir()
	sp := writable(1)
	writtenSpace(t, dir, sp)
	s := New(dir, Options{LargeFileSize: 150})
	var armed atomic.Bool
	armed.Store(true)
	var before uint64
	s.SetSpaceCheck(func(_ context.Context, _ access.Space) (bool, error) {
		if armed.CompareAndSwap(true, false) {
			must[Result](t)(s.Put(ctx, sp, "first.md", []byte("first"), "", alice, ""))
			_, before, _ = s.state(sp.ID).published()
		}
		return true, nil
	})
	walked := false
	s.duringMeasure = func(access.Space) { walked = true }
	if done, err := s.Warm(ctx, sp); !done || err != nil {
		t.Fatalf("Warm = %v, %v", done, err)
	}
	if _, after, _ := s.state(sp.ID).published(); walked || after != before {
		t.Fatalf("Warm walked (%v) or replaced the counters a writer published (generation %d to %d)", walked, before, after)
	}
}

func TestAStalledRowCheckOfTheWarmUpDoesNotBlockAWriteToTheSpace(t *testing.T) {
	for stalledAt := int32(1); stalledAt <= 4; stalledAt++ {
		t.Run(fmt.Sprintf("check %d", stalledAt), func(t *testing.T) {
			dir := t.TempDir()
			sp := writable(1)
			writtenSpace(t, dir, sp)
			s := New(dir, Options{LargeFileSize: 150})
			var checks atomic.Int32
			inCheck, release := make(chan struct{}), make(chan struct{})
			s.SetSpaceCheck(func(_ context.Context, _ access.Space) (bool, error) {
				if checks.Add(1) == stalledAt {
					close(inCheck)
					<-release
				}
				return true, nil
			})
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				_, _ = s.Warm(ctx, sp)
			}()
			defer func() {
				close(release)
				<-finished
			}()
			select {
			case <-finished:
				return
			case <-inCheck:
			case <-time.After(5 * time.Second):
				t.Fatal("the warm-up neither stalled nor ended")
			}
			put := make(chan error, 1)
			go func() {
				_, err := s.Put(ctx, sp, "during.md", []byte("during"), "", alice, "")
				put <- err
			}()
			select {
			case err := <-put:
				if err != nil {
					t.Fatalf("Put = %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("a write waited for the warm-up's row check")
			}
		})
	}
}
