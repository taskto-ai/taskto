//go:build !linux && !darwin

package nodes

import (
	"errors"
	"testing"
)

func TestHandoffPolicyUnsupported(t *testing.T) {
	if err := CheckHandoffPolicy(); !errors.Is(err, ErrHandoffPolicy) {
		t.Fatalf("got %v", err)
	}
}
