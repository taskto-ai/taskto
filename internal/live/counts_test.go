package live

import (
	"context"
	"errors"
	"testing"
)

func TestCountsReportOpenStreamsTopicsAndRefusals(t *testing.T) {
	h := New(Config{MaxStreams: 2})
	if c := h.Counts(); c != (Counts{MaxPerUser: 2}) {
		t.Fatalf("idle: %+v", c)
	}
	_, stop := subscribe(t, h, room, 1)
	other := room
	other.ResourceID = 99
	subscribe(t, h, other, 1)
	subscribe(t, h, room, 2)
	for range 3 {
		if _, _, _, err := h.Subscribe(context.Background(), room, 1); !errors.Is(err, ErrTooManyStreams) {
			t.Fatalf("over the cap = %v", err)
		}
	}
	if c := h.Counts(); c.Open != 3 || c.Topics != 2 || c.Refused != 3 || c.MaxPerUser != 2 {
		t.Fatalf("busy: %+v", c)
	}
	stop()
	if c := h.Counts(); c.Open != 2 || c.Refused != 3 {
		t.Fatalf("after a stop: %+v", c)
	}
}
