package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/democompany"
)

func demoCompany(t *testing.T) *democompany.Company {
	t.Helper()
	company, err := democompany.Read(os.DirFS("../../demo/alderfrost"))
	if err != nil {
		t.Fatal(err)
	}
	return company
}

func TestOnlyAWorkspaceThisRunFilledIsToBeDeleted(t *testing.T) {
	cause := errors.New("refused")
	if got := unfinished(cause, democompany.Result{}, false); !errors.Is(got, cause) || strings.Contains(got.Error(), "delete") {
		t.Errorf("a refused workspace: %v", got)
	}
	if got := unfinished(cause, democompany.Result{Workspace: 7}, false); !errors.Is(got, cause) || !strings.Contains(got.Error(), "workspace 7") {
		t.Errorf("a partly filled workspace: %v", got)
	}
	if got := unfinished(cause, democompany.Result{Workspace: 1}, true); !errors.Is(got, cause) || !strings.Contains(got.Error(), "data directory") || strings.Contains(got.Error(), "delete") {
		t.Errorf("a partly filled new server: %v", got)
	}
}

func TestThePasswordsFileIsMadeOnceAndForItsOwnerOnly(t *testing.T) {
	company, name := demoCompany(t), filepath.Join(t.TempDir(), "passwords.json")
	first, err := readPasswords(name, company)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != len(company.People) {
		t.Errorf("%d passwords for %d people", len(first), len(company.People))
	}
	again, err := readPasswords(name, company)
	if err != nil {
		t.Fatal(err)
	}
	for email, password := range first {
		if password == "" || again[email] != password {
			t.Errorf("the password of %s changed", email)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(name), ".passwords-*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if info, err := os.Stat(name); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the passwords file is %v, %v", info.Mode(), err)
	}
	if err := os.Chmod(name, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := readPasswords(name, company); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("a file others can read: %v", err)
	}
}

func TestAPasswordsFileWithoutPasswordsIsRefused(t *testing.T) {
	for _, content := range []string{"null", "[]", "secret"} {
		name := filepath.Join(t.TempDir(), "passwords.json")
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readPasswords(name, demoCompany(t)); err == nil || strings.Contains(err.Error(), content+"\"") {
			t.Errorf("%s: %v", content, err)
		}
	}
}

func TestTheDemoNeedsItsGalleryBeforeMakingPasswords(t *testing.T) {
	dir := t.TempDir()
	passwords := filepath.Join(dir, "passwords.json")
	args := []string{"-repo", "../..", "-url", "http://127.0.0.1", "-passwords", passwords}
	t.Setenv("TASKTO_GALLERY_SOURCE", "")
	if err := run(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), "TASKTO_GALLERY_SOURCE") {
		t.Fatalf("no checkout: %v", err)
	}
	t.Setenv("TASKTO_GALLERY_SOURCE", dir)
	if err := run(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), "manifest.json") {
		t.Fatalf("missing manifest: %v", err)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "manifest.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), append(args, "-gallery", other), io.Discard); err == nil || !strings.Contains(err.Error(), "has no skill") {
		t.Fatalf("incomplete gallery given by flag: %v", err)
	}
	if _, err := os.Stat(passwords); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("password file after a missing gallery: %v", err)
	}
}
