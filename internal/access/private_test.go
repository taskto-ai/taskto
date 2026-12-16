package access

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestIsPrivateToRefusesADisabledOwnerInsteadOfCallingTheSpacePublic(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if private, err := w.e.c.IsPrivateTo(ctx, w.ws, w.alice.id, w.alicePrivate.ID); err != nil || !private {
		t.Fatalf("alice's own space = %v, %v, want private", private, err)
	}
	if private, err := w.e.c.IsPrivateTo(ctx, w.ws, w.alice.id, w.shared.ID); err != nil || private {
		t.Fatalf("a shared space = %v, %v, want not private", private, err)
	}
	if private, err := w.e.c.IsPrivateTo(ctx, w.ws, w.mallory.id, w.alicePrivate.ID); err != nil || private {
		t.Fatalf("another person's space = %v, %v, want not private to them", private, err)
	}
	if private, err := w.e.c.IsPrivateTo(ctx, w.other, w.alice.id, w.alicePrivate.ID); err != nil || private {
		t.Fatalf("a space of another workspace = %v, %v, want not private there", private, err)
	}
	expect(t, w.owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/members/%d/disable", w.ws, w.alice.id), nil), http.StatusNoContent)
	if _, err := w.e.c.IsPrivateTo(ctx, w.ws, w.alice.id, w.alicePrivate.ID); !errors.Is(err, ErrDisabled) {
		t.Fatalf("a disabled owner's space = %v, want ErrDisabled so the caller refuses", err)
	}
}
