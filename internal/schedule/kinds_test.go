package schedule

import (
	"context"
	"slices"
	"testing"
)

func TestKindsListsTheRegisteredKindsSortedAndDoesNotCloseTheRegistry(t *testing.T) {
	s := New(nil, nil, Options{})
	handler := func(context.Context, Job) error { return nil }
	for _, k := range []Kind{"beta", "alpha"} {
		if err := s.Register(k, handler); err != nil {
			t.Fatal(err)
		}
	}
	got := s.Kinds()
	if !slices.Equal(got, []Kind{"alpha", "beta"}) {
		t.Fatalf("kinds = %v", got)
	}
	got[0] = "changed"
	if err := s.Register("gamma", handler); err != nil {
		t.Fatalf("listing the kinds closed the registry: %v", err)
	}
	if !slices.Equal(s.Kinds(), []Kind{"alpha", "beta", "gamma"}) {
		t.Fatalf("kinds = %v", s.Kinds())
	}
}
