package config

import (
	"fmt"
	"strings"
	"testing"
)

func egressList(n int) string {
	entries := make([]string, n)
	for i := range entries {
		entries[i] = fmt.Sprintf("h%d.io", i)
	}
	return strings.Join(entries, ",")
}

func TestOnlyTheProviderEgressPoliciesHaveTheAgentRuntimesEntryLimit(t *testing.T) {
	for _, flag := range []string{"provider-egress-workspace", "provider-egress-personal"} {
		c := Default()
		if err := c.Set(flag, egressList(256)); err != nil {
			t.Errorf("%s: 256 entries: %v", flag, err)
		}
		if err := c.Set(flag, egressList(257)); err == nil {
			t.Errorf("%s: 257 entries were accepted", flag)
		}
	}
	for _, flag := range []string{"smtp-egress", "integration-egress"} {
		c := Default()
		if err := c.Set(flag, egressList(257)); err != nil {
			t.Errorf("%s: a list the agent runtime never reads: %v", flag, err)
		}
	}
}
