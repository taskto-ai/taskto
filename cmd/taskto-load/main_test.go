package main

import (
	"strings"
	"testing"
)

func TestSearchOnlyFlagsAreRefusedWithoutSearch(t *testing.T) {
	for _, args := range [][]string{{"-large"}, {"-search-catchup=50"}, {"-large", "-search-catchup=50"}} {
		err := run(args)
		if err == nil || !strings.Contains(err.Error(), "only for -search") {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestSearchCatchUpIsBoundedWithSearch(t *testing.T) {
	err := run([]string{"-search", "-search-catchup=100001"})
	if err == nil || !strings.Contains(err.Error(), "-search-catchup") {
		t.Fatalf("%v", err)
	}
}
