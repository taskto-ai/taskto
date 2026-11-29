//go:build unix

package cliworker

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeFileIn(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func failSyncOfRecordsOnceWritten(t *testing.T, w *Worker, identity string, err error) {
	t.Helper()
	faultForTest = func(op, p string) error {
		if _, statErr := os.Stat(w.accountFile(identity)); op == "sync" && filepath.Clean(p) == filepath.Clean(w.accountsDir()) && statErr == nil {
			return err
		}
		return nil
	}
	t.Cleanup(func() { faultForTest = nil })
}

func TestAStartSweepsWhatAnEarlierWorkerLeftEvenWhenThePathHasPatternCharacters(t *testing.T) {
	for _, name := range []string{"cli[a]", "cli[a-z]*", "cli?", "cli*"} {
		t.Run(name, func(t *testing.T) {
			layout := Layout{Root: filepath.Join(t.TempDir(), name)}
			first, err := New(Config{Layout: layout})
			if err != nil {
				t.Fatal(err)
			}
			state := first.stateDir()
			first.Close()
			detached := filepath.Join(layout.Root, detachedPrefix+"h1-aa")
			partial := filepath.Join(layout.Root, provisionPrefix+"2-bb")
			writeFileIn(t, detached, "keep")
			writeFileIn(t, partial, "keep")
			pid := writeFileIn(t, state, "4242.pid")
			w, err := New(Config{Layout: layout})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(w.Close)
			for _, p := range []string{detached, partial, pid} {
				if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s after the start: %v, want it gone", p, err)
				}
			}
		})
	}
}

func TestTheSweepsReturnTheErrorOfADirectoryTheyCannotRead(t *testing.T) {
	notADirectory := writeFileIn(t, t.TempDir(), "file")
	for name, sweep := range map[string]func(*Worker) error{
		"detached":     (*Worker).sweepDetached,
		"provisioning": (*Worker).sweepProvisioning,
		"pid records":  (*Worker).sweepPidRecords,
	} {
		t.Run(name, func(t *testing.T) {
			w := &Worker{cfg: Config{Layout: Layout{Root: notADirectory}}}
			if err := sweep(w); err == nil {
				t.Error("the sweep of a directory that can't be read reported nothing wrong")
			}
		})
	}
}

func TestTheSweepsTreatAMissingDirectoryAsEmpty(t *testing.T) {
	w := &Worker{cfg: Config{Layout: Layout{Root: filepath.Join(t.TempDir(), "nothing")}}}
	for name, sweep := range map[string]func(*Worker) error{
		"detached":     (*Worker).sweepDetached,
		"provisioning": (*Worker).sweepProvisioning,
		"pid records":  (*Worker).sweepPidRecords,
	} {
		if err := sweep(w); err != nil {
			t.Errorf("the %s sweep of a missing directory: %v", name, err)
		}
	}
}

func TestARestartDoesNotUseARecordWhoseSyncFailedBeforeIt(t *testing.T) {
	layout := Layout{Root: filepath.Join(t.TempDir(), "cli")}
	first, err := New(Config{Layout: layout})
	if err != nil {
		t.Fatal(err)
	}
	a := AccountForTest(1)
	broken := errors.New("input/output error")
	failSyncOfRecordsOnceWritten(t, first, a.Identity, broken)
	if _, err := first.resolve(a, true); !errors.Is(err, broken) {
		t.Fatalf("fixture: the first resolve = %v, want the sync's error", err)
	}
	first.Close()
	if _, err := os.Stat(first.accountFile(a.Identity)); err != nil {
		t.Fatalf("fixture: the record isn't on disk: %v", err)
	}

	if w, err := New(Config{Layout: layout}); err == nil {
		w.Close()
		t.Fatal("a restart used the record though the sync of its directory still failed")
	} else if !errors.Is(err, broken) {
		t.Errorf("the restart = %v, want the sync's error", err)
	}

	reader := &Worker{cfg: Config{Layout: layout}, accounts: map[string]accountRecord{}}
	if _, _, err := reader.find(a.Identity); !errors.Is(err, broken) {
		t.Errorf("a new process's first read = %v, want the sync's error", err)
	}
	if len(reader.accounts) != 0 {
		t.Error("a record was cached though its directory wasn't synced")
	}

	faultForTest = nil
	other := AccountForTest(2)
	writer, err := New(Config{Layout: layout})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.resolve(other, true); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	var synced []string
	syncedForTest = func(p string) { synced = append(synced, filepath.Clean(p)) }
	t.Cleanup(func() { syncedForTest = nil })
	r, ok, err := reader.find(a.Identity)
	if err != nil || !ok || r.Home < firstHome {
		t.Fatalf("the read once the sync works = %+v %v %v", r, ok, err)
	}
	if !slices.Contains(synced, filepath.Clean(reader.accountsDir())) {
		t.Errorf("the record was used without a sync of %s (synced %v)", reader.accountsDir(), synced)
	}
	synced = nil
	if _, ok, err := reader.find(other.Identity); err != nil || !ok {
		t.Fatalf("the second record = %v %v", ok, err)
	}
	if len(synced) != 0 {
		t.Errorf("a second record read after a successful sync synced again: %v", synced)
	}
}

func TestAFirstReadWithNoAccountsDirectoryFindsNothingAndSyncsLater(t *testing.T) {
	w := &Worker{cfg: Config{Layout: Layout{Root: t.TempDir()}}, accounts: map[string]accountRecord{}}
	if _, ok, err := w.find(IdentityForTest(1)); err != nil || ok {
		t.Fatalf("a read with no accounts directory = %v %v, want nothing and no error", ok, err)
	}
	if w.accountsSynced {
		t.Error("a directory that doesn't exist counted as synced")
	}
}
