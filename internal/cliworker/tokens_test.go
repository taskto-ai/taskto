package cliworker_test

import (
	"math"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
)

func TestASumOfTokenCountsSaturatesInsteadOfWrapping(t *testing.T) {
	big := cliworker.Tokens{Input: math.MaxInt64, Output: math.MaxInt64, CacheRead: math.MaxInt64, CacheWrite: math.MaxInt64}
	one := cliworker.Tokens{Input: 1, Output: 1, CacheRead: 1, CacheWrite: 1}
	want := cliworker.Tokens{Input: math.MaxInt64, Output: math.MaxInt64, CacheRead: math.MaxInt64, CacheWrite: math.MaxInt64}
	if got := big.Plus(one); got != want {
		t.Fatalf("a sum past the largest count wrapped: %+v", got)
	}
	if got := one.Plus(big); got != want {
		t.Fatalf("a sum past the largest count wrapped: %+v", got)
	}
}

func TestASumOfTokenCountsNeverGoesNegative(t *testing.T) {
	negative := cliworker.Tokens{Input: -5, Output: -5, CacheRead: -5, CacheWrite: -5}
	two := cliworker.Tokens{Input: 2, Output: 2, CacheRead: 2, CacheWrite: 2}
	if got := negative.Plus(two); got != two {
		t.Fatalf("a negative count reduced the sum: %+v", got)
	}
}

func TestASumOfOrdinaryTokenCountsIsExact(t *testing.T) {
	a := cliworker.Tokens{Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4}
	b := cliworker.Tokens{Input: 10, Output: 20, CacheRead: 30, CacheWrite: 40}
	want := cliworker.Tokens{Input: 11, Output: 22, CacheRead: 33, CacheWrite: 44}
	if got := a.Plus(b); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
