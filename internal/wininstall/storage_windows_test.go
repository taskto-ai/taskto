package wininstall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
)

func TestProgramInstallationAndRemoval(t *testing.T) {
	r, _ := fixture(t)
	must(t, r.policy.EnsureDir(r.dir))
	must(t, r.policy.WriteNew(r.dir, "source.exe", []byte("fixture")))
	b := programFiles{r.dir, filepath.Join(r.dir, "source.exe"), r.policy.Owner}
	if ok, err := b.inspect(); ok || err != nil {
		t.Fatal("expected empty inventory", err)
	}
	if _, err := os.Stat(filepath.Dir(b.directory())); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preflight wrote files")
	}
	ctx := t.Context()
	must(t, b.install(ctx))
	if ok, err := b.inspect(); !ok || err != nil {
		t.Fatal("copy", err)
	}
	if b.install(ctx) == nil {
		t.Fatal("overwrote program")
	}
	must(t, r.policy.Replace(r.dir, "source.exe", []byte("different")))
	if _, err := b.inspect(); err == nil || b.remove(ctx) == nil {
		t.Fatal("accepted changed program")
	}
	must(t, r.policy.Replace(r.dir, "source.exe", []byte("fixture")))
	p, err := b.open(false)
	must(t, err)
	defer p.Close()
	f, err := p.Open(live)
	must(t, err)
	must(t, p.Stage(backup, f))
	must(t, f.Close())
	must(t, p.Stage(next, strings.NewReader("newer")))
	if _, err := b.inspect(); err == nil || b.remove(ctx) == nil {
		t.Fatal("ignored interrupted update")
	}
	p.Close()
	must(t, b.discardStaged())
	must(t, b.discardStaged())
	if ok, err := b.inspect(); !ok || err != nil {
		t.Fatal("discarding staged copies changed the installed program", err)
	}
	must(t, b.remove(ctx))
	if ok, err := b.inspect(); ok || err != nil {
		t.Fatal("kept installed copy", err)
	}
}

func TestGateDirectoryOnDisposableThread(t *testing.T) {
	r, person := fixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(r.prepareGate(ctx, Accounts{}), context.Canceled) || !errors.Is(r.removeGate(ctx, ""), context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	if !privcheck.Administrator(windows.GetCurrentProcessToken()) {
		t.Skip("requires elevated Windows runner")
	}
	r.parent = filepath.Dir(r.dir)
	r.parent = filepath.Join(r.parent, "fixture")
	must(t, r.policy.EnsureDir(r.parent))
	a := Accounts{Person: person, GateSID: r.policy.Owner.String()}
	if !a.valid() {
		t.Skip("runner has no local or domain user SID")
	}
	must(t, r.prepareGate(t.Context(), a))
	must(t, r.prepareGate(t.Context(), a))
	if ok, paired, err := r.gateState(a.GateSID); !ok || paired || err != nil {
		t.Fatal("new gate", err)
	}
	if _, _, err := r.gateState(gateSID); err == nil {
		t.Fatal("accepted wrong owner")
	}
	must(t, r.removeGate(t.Context(), a.GateSID))
	if ok, _, err := r.gateState(a.GateSID); ok || err != nil {
		t.Fatal("kept gate", err)
	}
}
