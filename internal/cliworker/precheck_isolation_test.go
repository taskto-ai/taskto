//go:build linux

package cliworker_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestIsolationPrecheckRunsAsTheUsersUnixUser(t *testing.T) {
	h := newIsolated(t)
	h.introduce(t, 1, 2)
	for _, user := range []int64{1, 2} {
		res, err := h.w.Precheck(context.Background(), acct(user), "id -u; id -g; grep -c NoNewPrivs /proc/self/status; grep CapEff /proc/self/status")
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("%d\n%d\n", h.uid(user), h.uid(user))
		if !strings.HasPrefix(res.Output, want) || !strings.Contains(res.Output, "CapEff:\t0000000000000000") {
			t.Fatalf("user %d's check ran as %q, want uid %d with no capabilities", user, res.Output, h.uid(user))
		}
	}
}
