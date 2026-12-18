package cliworker_test

import (
	"math"
	"reflect"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
)

func counts(input, output, read, write int64) cliworker.Tokens {
	return cliworker.Tokens{Input: input, Output: output, CacheRead: cliworker.Count(read), CacheWrite: cliworker.Count(write)}
}

func TestASumOfTokenCountsSaturatesInsteadOfWrapping(t *testing.T) {
	big := counts(math.MaxInt64, math.MaxInt64, math.MaxInt64, math.MaxInt64)
	one := counts(1, 1, 1, 1)
	want := counts(math.MaxInt64, math.MaxInt64, math.MaxInt64, math.MaxInt64)
	if got := big.Plus(one); !reflect.DeepEqual(got, want) {
		t.Fatalf("a sum past the largest count wrapped: %+v", got)
	}
	if got := one.Plus(big); !reflect.DeepEqual(got, want) {
		t.Fatalf("a sum past the largest count wrapped: %+v", got)
	}
}

func TestASumOfTokenCountsNeverGoesNegative(t *testing.T) {
	negative := counts(-5, -5, -5, -5)
	two := counts(2, 2, 2, 2)
	if got := negative.Plus(two); !reflect.DeepEqual(got, two) {
		t.Fatalf("a negative count reduced the sum: %+v", got)
	}
}

func TestASumOfOrdinaryTokenCountsIsExact(t *testing.T) {
	a := counts(1, 2, 3, 4)
	b := counts(10, 20, 30, 40)
	want := counts(11, 22, 33, 44)
	if got := a.Plus(b); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestACacheCountNobodyReportedStaysUnknownInASum(t *testing.T) {
	a := cliworker.Tokens{Input: 1, Output: 1}
	b := cliworker.Tokens{Input: 2, Output: 2}
	if got := a.Plus(b); got.CacheRead != nil || got.CacheWrite != nil {
		t.Fatalf("a sum of unreported cache counts = %+v, want both unknown", got)
	}
}

func TestAReportedZeroCacheCountSurvivesASum(t *testing.T) {
	a := cliworker.Tokens{Input: 1, Output: 1, CacheRead: cliworker.Count(0)}
	b := cliworker.Tokens{Input: 2, Output: 2}
	got := a.Plus(b)
	if got.CacheRead == nil || *got.CacheRead != 0 || got.CacheWrite != nil {
		t.Fatalf("a sum with a reported zero = %+v, want a reported zero read and an unknown write", got)
	}
}

func TestACacheCountOneSideReportedIsKeptInASum(t *testing.T) {
	a := cliworker.Tokens{Input: 1, Output: 1}
	b := cliworker.Tokens{Input: 2, Output: 2, CacheRead: cliworker.Count(7)}
	got := a.Plus(b)
	if got.CacheRead == nil || *got.CacheRead != 7 {
		t.Fatalf("a sum = %+v, want the one reported cache read", got)
	}
}

func TestTokensAreEmptyOnlyWhenEveryCountIsZeroOrUnknown(t *testing.T) {
	for name, tc := range map[string]struct {
		tokens cliworker.Tokens
		empty  bool
	}{
		"none":          {cliworker.Tokens{}, true},
		"zeros":         {counts(0, 0, 0, 0), true},
		"input":         {cliworker.Tokens{Input: 1}, false},
		"cache read":    {cliworker.Tokens{CacheRead: cliworker.Count(1)}, false},
		"cache write":   {cliworker.Tokens{CacheWrite: cliworker.Count(1)}, false},
		"output":        {cliworker.Tokens{Output: 1}, false},
		"reported zero": {cliworker.Tokens{CacheRead: cliworker.Count(0)}, true},
	} {
		if got := tc.tokens.Empty(); got != tc.empty {
			t.Errorf("%s: Empty = %v, want %v", name, got, tc.empty)
		}
	}
}
