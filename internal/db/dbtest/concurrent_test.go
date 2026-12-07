package dbtest

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
)

func TestCallsStartingTogetherOnAColdCacheBuildTheTemplateOnce(t *testing.T) {
	ctx := context.Background()
	buildMu.Lock()
	built = nil
	realBuild := buildTemplate
	var builds atomic.Int32
	buildTemplate = func(ctx context.Context) (*migrated, error) {
		builds.Add(1)
		time.Sleep(100 * time.Millisecond)
		return realBuild(ctx)
	}
	buildMu.Unlock()
	t.Cleanup(func() {
		buildMu.Lock()
		buildTemplate = realBuild
		buildMu.Unlock()
	})

	const callers = 12
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for range callers {
		d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.Close() })
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := Migrate(ctx, d)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := builds.Load(); got != 1 {
		t.Fatalf("the template was built %d times", got)
	}
}
