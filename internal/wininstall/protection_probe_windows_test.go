package wininstall

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestTheNodeIsProtectedOnlyWhenNeitherItNorAThreadOpens(t *testing.T) {
	threads := func(uint32) ([]uint32, error) { return []uint32{1, 2, 3}, nil }
	no := func(uint32) bool { return false }
	if err := protectedFrom(9, no, threads, no); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(protectedFrom(9, func(uint32) bool { return true }, threads, no), ErrDoctor) {
		t.Fatal("an openable process passed")
	}
	if !errors.Is(protectedFrom(9, no, threads, func(id uint32) bool { return id == 3 }), ErrDoctor) {
		t.Fatal("an openable thread passed")
	}
	if !errors.Is(protectedFrom(9, no, func(uint32) ([]uint32, error) { return nil, nil }, no), ErrDoctor) {
		t.Fatal("a process with no threads read passed")
	}
	if !errors.Is(protectedFrom(9, no, func(uint32) ([]uint32, error) { return nil, os.ErrInvalid }, no), ErrDoctor) {
		t.Fatal("an unreadable thread list passed")
	}
}

func TestTheProbeSeesWhatTheCallerCanOpen(t *testing.T) {
	pid := uint32(os.Getpid())
	if !opensProcess(pid) {
		t.Fatal("the caller's own process was not opened")
	}
	ids, err := processThreads(pid)
	if err != nil || len(ids) == 0 {
		t.Fatal(ids, err)
	}
	opened := false
	for _, id := range ids {
		opened = opened || opensThread(id)
	}
	if !opened {
		t.Fatal("none of the caller's own threads was opened")
	}
}

func TestDoctorSoftChecksNeverFailTheRunAndTheProbeIsOrdinaryOnly(t *testing.T) {
	bad := func() error { return errors.New("untrusted text from the operating system") }
	c := checks{desktop: bad, chrome: bad, git: bad, protection: bad}
	var out strings.Builder
	if err := c.report(&out); !errors.Is(err, ErrDoctor) || strings.Count(out.String(), "failed ") != 1 || !strings.Contains(out.String(), "failed process-protection\n") {
		t.Fatal(err, out.String())
	}
	for _, want := range []string{"not-checked desktop\n", "not-checked chrome\n", "not-checked git\n"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(want, out.String())
		}
	}
	good := func() error { return nil }
	c = checks{desktop: good, chrome: good, git: good}
	out.Reset()
	if err := c.report(&out); err != nil || !strings.Contains(out.String(), "ok git\n") || !strings.Contains(out.String(), "not-checked process-protection\n") {
		t.Fatal(err, out.String())
	}
	if strings.Contains(out.String(), "untrusted") {
		t.Fatal(out.String())
	}
}
