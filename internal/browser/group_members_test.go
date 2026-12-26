//go:build unix

package browser

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestOnlyDeadOrOwnExitingMembersCountAsEnding(t *testing.T) {
	const own, other = 501, 0
	for name, c := range map[string]struct {
		members []groupMember
		want    bool
	}{
		"nobody listed":                 {nil, false},
		"one exiting":                   {[]groupMember{{uid: own, exiting: true}}, true},
		"one dead":                      {[]groupMember{{uid: own, dead: true}}, true},
		"dead, of another user":         {[]groupMember{{uid: other, dead: true}}, true},
		"dead and exiting":              {[]groupMember{{uid: own, dead: true}, {uid: own, exiting: true}}, true},
		"alive":                         {[]groupMember{{uid: own}}, false},
		"alive, of another user":        {[]groupMember{{uid: other}}, false},
		"exiting, of another user":      {[]groupMember{{uid: other, exiting: true}}, false},
		"exiting beside another's live": {[]groupMember{{uid: own, exiting: true}, {uid: other}}, false},
		"dead beside a live one":        {[]groupMember{{uid: own, dead: true}, {uid: own}}, false},
	} {
		if got := onlyEndingMembers(c.members, own); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func groupAnswers(t *testing.T, members []groupMember, err error) {
	t.Helper()
	old := sendSignal
	setSeam(t, &sendSignal, func(pgid int, sig signal) error {
		if sent := old(pgid, sig); sig != 0 || sent == nil {
			return sent
		}
		return syscall.EPERM
	})
	setSeam(t, &groupMembers, func(int) ([]groupMember, error) { return members, err })
}

func exitingMembers() []groupMember { return []groupMember{{uid: processUID(), exiting: true}} }

func TestAGroupWhoseMembersCantBeShownToEndIsUnknown(t *testing.T) {
	setSeam(t, &sendSignal, func(int, signal) error { return syscall.EPERM })
	for name, c := range map[string]struct {
		members []groupMember
		err     error
		want    groupState
	}{
		"exiting":        {exitingMembers(), nil, groupEnding},
		"another's live": {[]groupMember{{uid: processUID() + 1}}, nil, groupUnknown},
		"nobody listed":  {nil, nil, groupUnknown},
		"unreadable":     {exitingMembers(), errors.New("unreadable"), groupUnknown},
	} {
		setSeam(t, &groupMembers, func(int) ([]groupMember, error) { return c.members, c.err })
		if got := groupStateOf(4242); got != c.want {
			t.Errorf("%s: state %d, want %d", name, got, c.want)
		}
	}
}

func TestAGroupThatGoesBetweenTheTwoReadsIsGone(t *testing.T) {
	answers := []error{syscall.EPERM, syscall.ESRCH}
	setSeam(t, &sendSignal, func(int, signal) error {
		next := answers[0]
		answers = answers[1:]
		return next
	})
	setSeam(t, &groupMembers, func(int) ([]groupMember, error) { return nil, nil })
	if got := groupStateOf(4242); got != groupGone {
		t.Fatalf("state %d", got)
	}
}

func stopWithGroup(t *testing.T, h *DesktopHost, m *Manager, kind Kind, members []groupMember) {
	t.Helper()
	if err := m.Start(context.Background(), acct(1), kind); err != nil {
		t.Fatal(err)
	}
	groupAnswers(t, members, nil)
	if err := m.Stop(context.Background(), acct(1), kind); err != nil {
		t.Fatal(err)
	}
}

func hasProfile(h *DesktopHost, kind Kind) bool {
	_, err := os.Lstat(h.profileOf(kind))
	return err == nil
}

func TestAStopWithOnlyExitingProcessesLeftRemovesTheTestingProfile(t *testing.T) {
	h, m := procHost(t)
	stopWithGroup(t, h, m, Testing, exitingMembers())
	if hasRecord(h, Testing) || hasProfile(h, Testing) {
		t.Fatalf("record %v, profile %v", hasRecord(h, Testing), hasProfile(h, Testing))
	}
}

func TestAStopKeepsRecordAndProfileWhileAnotherUsersProcessIsInTheGroup(t *testing.T) {
	h, m := procHost(t)
	stopWithGroup(t, h, m, Testing, []groupMember{{uid: processUID() + 1}})
	if !hasRecord(h, Testing) || !hasProfile(h, Testing) {
		t.Fatalf("record %v, profile %v", hasRecord(h, Testing), hasProfile(h, Testing))
	}
	if err := m.Start(context.Background(), acct(1), Testing); !errors.Is(err, ErrLeftoverUnverified) {
		t.Fatalf("a start beside it: %v", err)
	}
}

func TestAStartWaitsForExitingProcessesOfThePersonalBrowserAndThenGoesOn(t *testing.T) {
	h, m := procHost(t)
	stopWithGroup(t, h, m, Personal, exitingMembers())
	if !hasRecord(h, Personal) {
		t.Fatal("the next start would not know that a process may still hold the profile's files")
	}
	begun := time.Now()
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatalf("a start with only exiting processes left: %v", err)
	}
	if waited := time.Since(begun); waited < h.Grace {
		t.Fatalf("the start waited %v, inside the %v grace", waited, h.Grace)
	}
}
