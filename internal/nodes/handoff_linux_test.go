package nodes

import (
	"errors"
	"os"
	"testing"
)

func TestHandoffPolicy(t *testing.T) {
	for _, tc := range []struct {
		value   string
		allowed bool
	}{
		{"1", true}, {"1\n", true}, {"2\n", true}, {"3\n", true},
		{"0\n", false}, {"4\n", false}, {"-1\n", false}, {"", false},
		{" 1\n", false}, {"1\n2\n", false}, {"1\n\n", false}, {"garbage", false},
	} {
		t.Run(tc.value, func(t *testing.T) {
			err := checkHandoffPolicy(func(string) ([]byte, error) { return []byte(tc.value), nil }, "policy")
			if (err == nil) != tc.allowed {
				t.Fatalf("value %q: got %v", tc.value, err)
			}
			if err != nil && !errors.Is(err, ErrHandoffPolicy) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
	t.Run("unreadable", func(t *testing.T) {
		err := checkHandoffPolicy(func(string) ([]byte, error) { return nil, os.ErrNotExist }, "policy")
		if !errors.Is(err, ErrHandoffPolicy) {
			t.Fatalf("got %v", err)
		}
	})
}
