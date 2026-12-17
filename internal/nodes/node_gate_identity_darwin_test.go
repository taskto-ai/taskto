//go:build darwin

package nodes

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func scriptedLookup(answers map[string]string) gateLookupFunc {
	return func(_ context.Context, program string, args ...string) ([]byte, error) {
		key := program + " " + strings.Join(args, " ")
		answer, ok := answers[key]
		if !ok {
			return nil, errors.New("unexpected command " + key)
		}
		return []byte(answer), nil
	}
}

func TestTheGateAccountIsReadFromTheLocalDirectoryByItsFixedName(t *testing.T) {
	run := scriptedLookup(map[string]string{
		"/usr/bin/dscl . -read /Users/_taskto-node UniqueID": "UniqueID: 301\n",
		"/usr/bin/id -G _taskto-node":                        "301 12 61\n",
	})
	got, err := lookupLinkGate(context.Background(), run, witnessGateAccount)
	if err != nil {
		t.Fatal(err)
	}
	if want := (linkGate{UID: 301, Groups: []uint32{301, 12, 61}}); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

func TestAnAnswerThatIsNotExactlyTheExpectedFormIsRefused(t *testing.T) {
	good := map[string]string{
		"/usr/bin/dscl . -read /Users/_taskto-node UniqueID": "UniqueID: 301\n",
		"/usr/bin/id -G _taskto-node":                        "301\n",
	}
	for name, change := range map[string][2]string{
		"another key":            {"/usr/bin/dscl . -read /Users/_taskto-node UniqueID", "PrimaryGroupID: 301\n"},
		"two records":            {"/usr/bin/dscl . -read /Users/_taskto-node UniqueID", "UniqueID: 301\nUniqueID: 5\n"},
		"no newline":             {"/usr/bin/dscl . -read /Users/_taskto-node UniqueID", "UniqueID: 301"},
		"a leading zero":         {"/usr/bin/dscl . -read /Users/_taskto-node UniqueID", "UniqueID: 0301\n"},
		"a sign":                 {"/usr/bin/dscl . -read /Users/_taskto-node UniqueID", "UniqueID: +301\n"},
		"a negative":             {"/usr/bin/dscl . -read /Users/_taskto-node UniqueID", "UniqueID: -1\n"},
		"too large":              {"/usr/bin/dscl . -read /Users/_taskto-node UniqueID", "UniqueID: 4294967295\n"},
		"empty":                  {"/usr/bin/dscl . -read /Users/_taskto-node UniqueID", ""},
		"a group list with text": {"/usr/bin/id -G _taskto-node", "301 wheel\n"},
		"an empty group list":    {"/usr/bin/id -G _taskto-node", "\n"},
		"a doubled space":        {"/usr/bin/id -G _taskto-node", "301  12\n"},
	} {
		answers := map[string]string{}
		for k, v := range good {
			answers[k] = v
		}
		answers[change[0]] = change[1]
		if _, err := lookupLinkGate(context.Background(), scriptedLookup(answers), witnessGateAccount); !errors.Is(err, errNodeGateAccount) {
			t.Errorf("%s: %v", name, err)
		}
	}
	missing := func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("record not found") }
	if _, err := lookupLinkGate(context.Background(), missing, witnessGateAccount); !errors.Is(err, errNodeGateAccount) {
		t.Fatalf("%v", err)
	}
}

func TestOnlyAnAccountInTheGateRangeThatIsNotThePersonIsTrusted(t *testing.T) {
	for uid, want := range map[uint32]bool{0: false, 1: false, 299: false, 300: true, 345: true, 399: true, 400: false, 501: false} {
		err := linkGate{UID: uid}.trusted(501, nodeGateIDLow, nodeGateIDHigh)
		if (err == nil) != want {
			t.Errorf("uid %d: %v", uid, err)
		}
	}
	if err := (linkGate{UID: 350}).trusted(350, nodeGateIDLow, nodeGateIDHigh); err == nil {
		t.Error("the node's own uid was trusted as the gate")
	}
}

func TestTheRealGateAccountLookupAnswersOrRefusesWithoutHanging(t *testing.T) {
	if gate, err := systemLinkGate(context.Background()); err == nil {
		if gate.trusted(testUID(), nodeGateIDLow, nodeGateIDHigh) != nil {
			t.Fatalf("an installed gate account outside the range: %+v", gate)
		}
	} else if !errors.Is(err, errNodeGateAccount) {
		t.Fatalf("%v", err)
	}
}

func TestTheGateAccountLookupEndsWithTheLinksDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := runGateLookup(ctx, "/bin/sleep", "5")
	if err == nil {
		t.Fatal("a lookup past the link's deadline answered")
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Fatalf("the lookup outlived the link's deadline by %v", waited)
	}
}

func TestTheLinkResolvesTheGateWithinItsDeadline(t *testing.T) {
	link := nodeGateDial{own: testUID(), idLow: nodeGateIDLow, idHigh: nodeGateIDHigh}
	var seen time.Time
	link.gate = func(ctx context.Context) (linkGate, error) {
		seen, _ = ctx.Deadline()
		return linkGate{}, errors.New("no gate")
	}
	deadline := time.Now().Add(time.Second)
	if _, err := link.resolveGate(context.Background(), deadline); err == nil {
		t.Fatal("resolved a gate that failed")
	}
	if !seen.Equal(deadline) {
		t.Fatalf("the lookup's deadline is %v, want the link's %v", seen, deadline)
	}
}
