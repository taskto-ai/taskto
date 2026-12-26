package appwindows

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/appguide"
	"taskto.ai/taskto/internal/live"
)

func window(t *testing.T, hub *live.Hub, workspace, user int64) <-chan live.Event {
	t.Helper()
	events, _, stop, err := hub.Subscribe(t.Context(), topic(workspace, user), user)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	if ev := next(t, events); ev.Type != live.TypeReady {
		t.Fatalf("the first event = %+v", ev)
	}
	return events
}

func next(t *testing.T, events <-chan live.Event) live.Event {
	t.Helper()
	select {
	case ev := <-events:
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
		return live.Event{}
	}
}

func quiet(t *testing.T, events <-chan live.Event) {
	t.Helper()
	select {
	case ev := <-events:
		t.Fatalf("got %+v, want nothing", ev)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestOpenReachesEveryWindowOfThatPersonInThatWorkspaceAndNoOther(t *testing.T) {
	hub := live.New(live.Config{})
	s := New(hub, nil)
	first, second := window(t, hub, 1, 7), window(t, hub, 1, 7)
	other, elsewhere := window(t, hub, 1, 8), window(t, hub, 2, 7)

	windows, err := s.Open(1, 7, "/w/1/boards")
	if err != nil || windows != 2 {
		t.Fatalf("Open = %d, %v", windows, err)
	}
	for _, events := range []<-chan live.Event{first, second} {
		var open OpenEvent
		if ev := next(t, events); ev.Type != EventOpen || json.Unmarshal(ev.Data, &open) != nil || open.Path != "/w/1/boards" {
			t.Fatalf("event = %+v", ev)
		}
	}
	quiet(t, other)
	quiet(t, elsewhere)
}

func TestOpenRefusesWhatIsNoRouteOfThatWorkspace(t *testing.T) {
	hub := live.New(live.Config{})
	s := New(hub, nil)
	events := window(t, hub, 1, 7)
	for _, path := range []string{
		"", "/", "boards", "/w/2/boards", "/w/1/nowhere", "https://example.com/w/1/boards",
		"//example.com/w/1/boards", "/w/1/boards?next=//example.com", "/w/1/boards#x", "/api/me", "javascript:alert(1)",
	} {
		if windows, err := s.Open(1, 7, path); !errors.Is(err, ErrPath) || windows != 0 {
			t.Fatalf("Open(%q) = %d, %v", path, windows, err)
		}
	}
	quiet(t, events)
}

func TestRunSendsOnlyACommandOfTheClosedList(t *testing.T) {
	hub := live.New(live.Config{})
	s := New(hub, nil)
	events := window(t, hub, 1, 7)
	for _, command := range []string{"", "theme_dark", "signOut", "deleteWorkspace", "themeDark ", "<script>"} {
		if windows, err := s.Run(1, 7, command); !errors.Is(err, ErrCommand) || windows != 0 {
			t.Fatalf("Run(%q) = %d, %v", command, windows, err)
		}
	}
	quiet(t, events)
	for _, c := range appguide.Commands() {
		windows, err := s.Run(1, 7, c.Palette)
		if err != nil || windows != 1 {
			t.Fatalf("Run(%q) = %d, %v", c.Palette, windows, err)
		}
		var command CommandEvent
		if ev := next(t, events); ev.Type != EventCommand || json.Unmarshal(ev.Data, &command) != nil || command.ID != c.Palette {
			t.Fatalf("event = %+v", ev)
		}
	}
}

func TestNothingWaitsForAWindowThatOpensLater(t *testing.T) {
	hub := live.New(live.Config{})
	s := New(hub, nil)
	if windows, err := s.Open(1, 7, "/w/1/boards"); err != nil || windows != 0 {
		t.Fatalf("Open with no window = %d, %v", windows, err)
	}
	if windows, err := s.Run(1, 7, appguide.Commands()[0].Palette); err != nil || windows != 0 {
		t.Fatalf("Run with no window = %d, %v", windows, err)
	}
	quiet(t, window(t, hub, 1, 7))
}

func TestTheCountIsTheWindowsTheEventWasQueuedFor(t *testing.T) {
	hub := live.New(live.Config{Buffer: live.MinBuffer})
	s := New(hub, nil)
	_, _, stop, err := hub.Subscribe(t.Context(), topic(1, 7), 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	reading := window(t, hub, 1, 7)
	for i, want := range []int{2, 1, 1} {
		windows, err := s.Open(1, 7, "/w/1/boards")
		if err != nil || windows != want {
			t.Fatalf("Open %d = %d, %v, want %d", i+1, windows, err, want)
		}
		if ev := next(t, reading); ev.Type != EventOpen {
			t.Fatalf("event = %+v", ev)
		}
	}
}

func TestChangedTellsThatPersonsWindowsToReadTheirSettingsAgain(t *testing.T) {
	hub := live.New(live.Config{})
	s := New(hub, nil)
	mine, other := window(t, hub, 1, 7), window(t, hub, 1, 8)
	if windows, err := s.Changed(1, 7); err != nil || windows != 1 {
		t.Fatalf("Changed = %d, %v", windows, err)
	}
	if ev := next(t, mine); ev.Type != EventChanged || len(ev.Data) != 0 {
		t.Fatalf("event = %+v", ev)
	}
	quiet(t, other)
	if windows, err := s.Changed(1, 9); err != nil || windows != 0 {
		t.Fatalf("Changed with no window = %d, %v", windows, err)
	}
}
