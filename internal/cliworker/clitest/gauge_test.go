//go:build unix

package clitest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func peaks(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, GaugePeakPrefix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(raw))
	}
	return out
}

func TestGaugeCountsRunningTurnsAndThoseOfTheSameAccount(t *testing.T) {
	dir := t.TempDir()
	first, err := (&fake{config: "/accounts/a"}).gauge(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := (&fake{config: "/accounts/b"}).gauge(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(peaks(t, dir), ","); got != "1 1,2 1" && got != "2 1,1 1" {
		t.Fatalf("peaks %q", got)
	}
	first()
	second()
	running, err := filepath.Glob(filepath.Join(dir, GaugeRunPrefix+"*"))
	if err != nil || len(running) != 0 {
		t.Fatalf("running %v, err %v", running, err)
	}
}

func TestGaugeReportsWhatItCannotWrite(t *testing.T) {
	release, err := (&fake{config: "/accounts/a"}).gauge(filepath.Join(t.TempDir(), "missing"))
	if err == nil {
		t.Fatal("a gauge in a directory that is not there reported nothing")
	}
	release()
}
