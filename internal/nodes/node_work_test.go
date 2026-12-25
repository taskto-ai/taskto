//go:build linux || darwin || windows

package nodes

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestTheSlowCheckStopsNewWorkUntilItPassesAgain(t *testing.T) {
	var said []string
	var guard workGuard
	if guard.refuses() {
		t.Fatal("a node that checks nothing refused work")
	}
	check := guard.use(func() error { return nil }, func(line string) { said = append(said, line) })
	results := []error{
		privilegesRefusal([]string{"sudo needs no password"}, nil),
		privilegesRefusal(nil, errors.New("resource temporarily unavailable")),
		privilegesRefusal(nil, nil),
	}
	var waits []time.Duration
	var refused []bool
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	due := make(chan time.Time, 1)
	check.keepProbing(ctx, func() error {
		err := results[len(waits)-1]
		return err
	}, func(wait time.Duration) <-chan time.Time {
		waits = append(waits, wait)
		refused = append(refused, guard.refuses())
		if len(waits) > len(results) {
			cancel()
			return nil
		}
		due <- time.Time{}
		return due
	})
	if want := []time.Duration{probePrivilegesEvery, probePrivilegesEvery, probeUnfinishedAgain, probePrivilegesEvery}; !slices.Equal(waits, want) {
		t.Errorf("waits %v", waits)
	}
	if want := []bool{false, true, true, false}; !slices.Equal(refused, want) {
		t.Errorf("refused %v", refused)
	}
	if len(said) != 3 {
		t.Errorf("said %q", said)
	}
}

func TestTheSlowCheckOutlastsACachedSudoPassword(t *testing.T) {
	if longestDefault := 15 * time.Minute; probePrivilegesEvery <= longestDefault {
		t.Fatalf("every %v would keep a cached password alive", probePrivilegesEvery)
	}
}
