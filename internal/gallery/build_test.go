package gallery

import (
	"bytes"
	"os"
	"testing"
	"time"
)

func TestBuildRepositoryRenewAndRotate(t *testing.T) {
	f := newFixture(t)
	src, err := os.OpenRoot("testdata/repository")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	for _, folder := range []string{"apps", "skills"} {
		if err := dir.Mkdir(folder, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const app = "apps/checklist-1.json"
	const skill = "skills/clear-writing-1.md"
	for _, file := range []string{"manifest.json", catalogFile, app, skill} {
		raw, err := src.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := dir.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
		f.set(file, raw)
	}
	build := func(prior []byte) []byte {
		t.Helper()
		raw, err := Build(dir, prior, f.now)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	first := build(nil)
	if err := CheckBuild(dir, first); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, build(nil)) {
		t.Fatal("non-reproducible build")
	}
	if _, err := Build(dir, first, f.now); err == nil {
		t.Fatal("accepted same sequence")
	}
	f.signRaw(first, f.priv)
	f.set(skill, []byte("changed"))
	f.wantRefused(CodeAppInvalid)
	original, err := dir.ReadFile(skill)
	if err != nil {
		t.Fatal(err)
	}
	f.set(skill, original)
	f.mustRefresh()
	srcManifest, err := dir.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	renewed := bytes.ReplaceAll(srcManifest, []byte(`"sequence": 2`), []byte(`"sequence": 3`))
	renewed = bytes.ReplaceAll(renewed, []byte("2099-01-01"), []byte("2099-02-01"))
	if err := dir.WriteFile("manifest.json", renewed, 0600); err != nil {
		t.Fatal(err)
	}
	second := build(first)
	if err := CheckBuild(dir, second); err == nil {
		t.Fatal("stale catalog accepted")
	}
	next, key := newKey(t)
	f.signRaw(second, key)
	f.wantRefused(CodeSignatureInvalid)
	f.svc = f.service(f.pub, next)
	f.mustRefresh()
	f.svc = f.service(next)
	f.mustRefresh()
	f.signRaw(first, key)
	f.wantRefused(CodeRollback)
	f.signRaw(second, key)
	f.now = time.Date(2099, 2, 1, 0, 0, 0, 0, time.UTC)
	f.wantRefused(CodeExpired)
	if _, err := Build(dir, first, f.now); CodeOf(err) != CodeExpired {
		t.Fatalf("expired build: %v", err)
	}
	if err := dir.WriteFile(skill, []byte("---\nmetadata\n---\ntext"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(dir, first, clock); CodeOf(err) != CodeAppInvalid {
		t.Fatalf("front matter: %v", err)
	}
}
