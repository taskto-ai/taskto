package winsec

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestGateMetadataAndRemoval(t *testing.T) {
	p := policy(t)
	p.Gate = true
	dir := filepath.Join(temp(t), "node-gate")
	must(t, p.EnsureDir(dir))
	for _, name := range []string{"pair.lock", "status.json", ".taskto-ABCDEFGHIJKLMNOPQRSTUVWXYZ", "credential"} {
		must(t, p.WriteNew(dir, name, []byte("test")))
	}
	if ok, err := p.InspectGate(dir); err != nil || !ok {
		t.Fatal("credential", err)
	}
	for _, size := range []int{0, 1025} {
		must(t, p.Replace(dir, "credential", make([]byte, size)))
		if ok, err := p.InspectGate(dir); err != nil || ok {
			t.Fatal("accepted bad credential size", size, err)
		}
	}
	must(t, p.WriteNew(dir, "foreign", []byte("keep")))
	if p.RemoveGate(dir) == nil {
		t.Fatal("removed unexpected file")
	}
	must(t, p.Remove(dir, "foreign"))
	name := filepath.Join(dir, "credential")
	alias := filepath.Join(filepath.Dir(dir), "other")
	must(t, os.Link(name, alias))
	if p.RemoveGate(dir) == nil {
		t.Fatal("removed hard link")
	}
	must(t, os.Remove(alias))
	if _, err := os.Stat(filepath.Join(dir, "pair.lock")); err != nil {
		t.Fatal("partial delete", err)
	}
	must(t, p.RemoveGate(dir))
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("kept directory", err)
	}
}

func TestGateRejectsAdministrators(t *testing.T) {
	p := policy(t)
	dir := filepath.Join(temp(t), "node-gate")
	must(t, p.EnsureDir(dir))
	p.Gate = true
	if _, err := p.InspectGate(dir); err == nil || p.RemoveGate(dir) == nil {
		t.Fatal("accepted administrators on the gate list")
	}
}
