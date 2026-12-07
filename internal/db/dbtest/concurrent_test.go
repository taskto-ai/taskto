package dbtest

import (
	"context"
	"os"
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

func TestACancellationAfterTheRestoreLeavesTheDatabaseItsOwnInstallation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	afterRestore = cancel
	t.Cleanup(func() { afterRestore = func() {} })

	var ids []string
	for range 2 {
		d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), db.FileName))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.Close() })
		_, _ = Migrate(ctx, d)
		ctx, cancel = context.WithCancel(context.Background())
		afterRestore = cancel
		if _, err := Migrate(context.Background(), d); err != nil {
			t.Fatal(err)
		}
		var id string
		if err := d.QueryRow(`SELECT installation FROM cli_installation`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if ids[0] == ids[1] {
		t.Fatalf("two databases share the installation %q after a cancelled call and a retry", ids[0])
	}
}

func TestASourceThatIsGoneWhenTheBackupOpensItIsAnErrorNotAnEmptyDatabase(t *testing.T) {
	beforeBackup = func(source string) { _ = os.Remove(source) }
	t.Cleanup(func() { beforeBackup = func(string) {} })
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := Migrate(context.Background(), d); err == nil {
		t.Fatal("a missing image must not restore an empty database as a success")
	}
}
