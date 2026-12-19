package cliworker

import (
	"errors"
	"strings"
	"testing"
	"time"
)

var guardNow = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func newGuard(cli CLI) *NodeEventGuard {
	return NewNodeEventGuard(cli, "sess-1", "sess-2", func() time.Time { return guardNow })
}

func page(after int, done bool, events ...Event) NodeEventsPage {
	for i := range events {
		events[i].Seq = after + 1 + i
	}
	return NodeEventsPage{Events: events, Done: done}
}

func text(s string) Event { return Event{Type: EventText, Text: s} }

func finish() Event { return Event{Type: EventDone, Status: StatusOK} }

func TestAGoodPagePassesAndANodesWordsAreCut(t *testing.T) {
	exit := 3
	g := newGuard(Claude)
	tool := Event{Type: EventTool, Tool: &Tool{Name: "Edit", Status: "done", Saved: &SavedApp{Space: 1, App: 2}, Changed: &Changed{}}}
	done := Event{Type: EventDone, Status: StatusFailed, Exit: &exit, Continue: true, Note: "carry on", Text: "boom"}
	got, err := g.Page(0, page(0, true, text("hi"), tool, done))
	if err != nil || len(got) != 3 {
		t.Fatalf("got = %+v %v", got, err)
	}
	if got[1].Tool.Saved != nil || got[1].Tool.Changed != nil {
		t.Fatal("a node's saved and changed were kept")
	}
	if got[2].Continue || got[2].Note != "" || got[2].Status != StatusFailed || *got[2].Exit != 3 || got[2].Text != "boom" {
		t.Fatalf("done = %+v", got[2])
	}
}

func TestAPageThatBreaksTheSequenceIsRefused(t *testing.T) {
	cases := map[string]NodeEventsPage{
		"gap":                    {Events: []Event{{Seq: 1, Type: EventText}, {Seq: 3, Type: EventText}}},
		"repeat":                 {Events: []Event{{Seq: 1, Type: EventText}, {Seq: 1, Type: EventText}}},
		"wrong start":            {Events: []Event{{Seq: 2, Type: EventText}}},
		"empty and finished":     {Done: true},
		"done flag, no done":     page(0, true, text("a")),
		"done event, no flag":    page(0, false, finish()),
		"done not last":          page(0, true, finish(), text("a")),
		"two dones":              page(0, true, finish(), finish()),
		"too many events":        page(0, false, make([]Event, NodePageEvents+1)...),
		"unknown done status":    page(0, true, Event{Type: EventDone, Status: "elsewhere"}),
		"done on a dropped type": page(0, true, Event{Type: "nonsense"}),
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := newGuard(Claude).Page(0, p); !errors.Is(err, ErrEventPage) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestNothingIsAcceptedAfterDone(t *testing.T) {
	g := newGuard(Claude)
	if _, err := g.Page(0, page(0, true, text("a"), finish())); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Page(2, page(2, false, text("late"))); !errors.Is(err, ErrEventPage) {
		t.Fatalf("an event after done: %v", err)
	}
	if got, err := g.Page(0, page(0, true, text("a"), finish())); err != nil || len(got) != 2 {
		t.Fatalf("the same page again: %v %v", got, err)
	}
}

func TestAnUnknownEventTypeIsDroppedAndCounted(t *testing.T) {
	g := newGuard(Claude)
	got, err := g.Page(0, page(0, false, text("a"), Event{Type: "surprise"}, text("b")))
	if err != nil || len(got) != 2 || got[1].Text != "b" || got[1].Seq != 3 || g.Dropped() != 1 {
		t.Fatalf("got = %+v %v dropped = %d", got, err, g.Dropped())
	}
	if _, err := g.Page(0, page(0, false, text("a"), Event{Type: "surprise"}, text("b"))); err != nil || g.Dropped() != 1 {
		t.Fatalf("a replay counted again: %d", g.Dropped())
	}
}

func TestOversizedFieldsRefuseThePage(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	cases := map[string]Event{
		"text":             text(long(maxEventText + 1)),
		"tool input":       {Type: EventTool, Tool: &Tool{Name: "x", Input: long(maxToolText + 1)}},
		"tool output":      {Type: EventTool, Tool: &Tool{Name: "x", Output: long(maxToolText + 1)}},
		"tool name":        {Type: EventTool, Tool: &Tool{Name: long(maxToolField + 1)}},
		"tool missing":     {Type: EventTool},
		"permission input": {Type: EventPermission, Permission: &Permission{ID: "q", Input: long(maxToolText + 1)}},
		"permission gone":  {Type: EventPermission},
	}
	for name, e := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := newGuard(Claude).Page(0, page(0, false, e)); !errors.Is(err, ErrEventPage) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	if _, err := newGuard(Claude).Page(0, page(0, false, text(long(maxEventText)))); err != nil {
		t.Fatalf("a text at the cap: %v", err)
	}
}

func TestAFakeNodeCannotShadowAServerApprovalID(t *testing.T) {
	g := newGuard(Claude)
	shadow := Event{Type: EventPermission, Permission: &Permission{ID: reservedApproval + "abc", Tool: "Bash", Status: PermissionAsked}}
	real := Event{Type: EventPermission, Permission: &Permission{ID: "q1", Tool: "Bash", Status: PermissionAsked}}
	got, err := g.Page(0, page(0, false, shadow, real))
	if err != nil || len(got) != 1 || got[0].Permission.ID != "q1" {
		t.Fatalf("got = %+v %v", got, err)
	}
}

func TestSessionIDsArePinned(t *testing.T) {
	session := func(id string) Event { return Event{Type: EventSession, Session: id} }
	g := newGuard(Claude)
	got, err := g.Page(0, page(0, false, session("sess-1"), session("sess-2"), session("other"), session("has space")))
	if err != nil || len(got) != 2 || got[0].Session != "sess-1" || got[1].Session != "sess-2" {
		t.Fatalf("claude: %+v %v", got, err)
	}
	c := newGuard(Codex)
	got, err = c.Page(0, page(0, false, session("thread-9"), session("thread-9"), session("thread-10")))
	if err != nil || len(got) != 1 || got[0].Session != "thread-9" {
		t.Fatalf("codex names one session once: %+v %v", got, err)
	}
	if got, err = c.Page(0, page(0, false, session("thread-9"), session("thread-9"), session("thread-10"))); err != nil || len(got) != 1 {
		t.Fatalf("codex replay: %+v %v", got, err)
	}
	if got, err = c.Page(0, page(0, false, session("thread-10"))); err != nil || len(got) != 0 {
		t.Fatalf("codex replay with another id: %+v %v", got, err)
	}
}

func TestUsageIsClamped(t *testing.T) {
	over, under := 250.0, -5.0
	far := guardNow.Add(90 * 24 * time.Hour)
	near := guardNow.Add(time.Hour)
	var limits []Limit
	for i := 0; i < 12; i++ {
		limits = append(limits, Limit{Window: "five_hour", UsedPercent: &over, ResetsAt: &near})
	}
	limits = append(limits, Limit{Window: "invented"}, Limit{Window: "plan", Detail: strings.Repeat("d", maxLimitText+1)})
	g := newGuard(Claude)
	got, err := g.Page(0, page(0, false,
		Event{Type: EventUsage, Tokens: &Tokens{Input: -4, Output: 1 << 50, CacheRead: Count(-1), CacheWrite: Count(1 << 60)}, Limits: limits},
		Event{Type: EventUsage, Limits: []Limit{{Window: "seven_day", UsedPercent: &under, ResetsAt: &far, WindowMinutes: -3}}},
	))
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Tokens.CacheRead == nil || *got[0].Tokens.CacheRead != 0 || got[0].Tokens.CacheWrite == nil || *got[0].Tokens.CacheWrite != maxTokenCount {
		t.Fatalf("cache counts = %+v", got[0].Tokens)
	}
	if got[0].Tokens.Input != 0 || got[0].Tokens.Output != maxTokenCount || len(got[0].Limits) != maxLimitsPerEvent || *got[0].Limits[0].UsedPercent != 100 || got[0].Limits[0].ResetsAt == nil {
		t.Fatalf("usage = %+v", got[0])
	}
	l := got[1].Limits[0]
	if *l.UsedPercent != 0 || l.ResetsAt != nil || l.WindowMinutes != 0 {
		t.Fatalf("limit = %+v", l)
	}
	if got, _ := newGuard(Claude).Page(0, page(0, false, Event{Type: EventUsage, Limits: []Limit{{Window: "invented"}}})); len(got[0].Limits) != 0 {
		t.Fatal("an invented window was kept")
	}
}

func TestADoneExitOutsideItsRangeIsDropped(t *testing.T) {
	for _, code := range []int{-2, 256, 1 << 20} {
		exit := code
		got, err := newGuard(Claude).Page(0, page(0, true, Event{Type: EventDone, Status: StatusOK, Exit: &exit}))
		if err != nil || got[0].Exit != nil {
			t.Fatalf("exit %d: %+v %v", code, got, err)
		}
	}
}

func TestAFloodPastTheTurnCapEndsTheTurn(t *testing.T) {
	g := newGuard(Claude)
	after := 0
	var err error
	for i := 0; i < NodeMaxTurnEvents/NodePageEvents+1 && err == nil; i++ {
		events := make([]Event, NodePageEvents)
		for j := range events {
			events[j] = text("x")
		}
		_, err = g.Page(after, page(after, false, events...))
		after += NodePageEvents
	}
	if !errors.Is(err, ErrTurnTooLarge) {
		t.Fatalf("err = %v after %d events", err, after)
	}
}

func TestTextPastTheTurnCapEndsTheTurn(t *testing.T) {
	g := newGuard(Claude)
	after := 0
	var err error
	chunk := strings.Repeat("a", maxEventText)
	for i := 0; i < NodeMaxTurnText/maxEventText+1 && err == nil; i++ {
		_, err = g.Page(after, page(after, false, text(chunk)))
		after++
	}
	if !errors.Is(err, ErrTurnTooLarge) {
		t.Fatalf("err = %v", err)
	}
}

func TestOnePageReadByTwoPollersCountsOnce(t *testing.T) {
	g := newGuard(Claude)
	p := page(0, false, text("a"), text("b"), Event{Type: "surprise"})
	for i := 0; i < 5; i++ {
		if _, err := g.Page(0, p); err != nil {
			t.Fatal(err)
		}
	}
	if g.events != 3 || g.text != 2 || g.dropped != 1 {
		t.Fatalf("counted %d events %d bytes %d dropped", g.events, g.text, g.dropped)
	}
	if _, err := g.Page(1, page(1, false, text("b"), Event{Type: "surprise"}, text("d"))); err != nil {
		t.Fatal(err)
	}
	if g.events != 4 || g.text != 3 || g.dropped != 1 {
		t.Fatalf("an overlapping page counted %d events %d bytes", g.events, g.text)
	}
}

func TestEveryEventTypeTheWorkerEmitsIsKnown(t *testing.T) {
	for _, typ := range []EventType{EventSession, EventText, EventThinking, EventTool, EventUsage, EventNotice, EventPermission, EventLoginRequired, EventDone} {
		if !eventTypes[typ] {
			t.Fatalf("%s is not known", typ)
		}
	}
}

func TestAComputersInterruptedEventIsDropped(t *testing.T) {
	g := newGuard(Claude)
	out, err := g.Page(0, page(0, false, text("a"), Event{Type: EventInterrupted, Text: "reset your cursor"}, text("b")))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || g.Dropped() != 1 {
		t.Fatalf("kept %d events, dropped %d: only the server may reset a reader's place", len(out), g.Dropped())
	}
	for _, e := range out {
		if e.Type == EventInterrupted {
			t.Fatal("an interrupted event from a computer reached the reader")
		}
	}
}

func TestAPairedComputersReportedModelIsKeptOnlyWhenItLooksLikeAModelID(t *testing.T) {
	for model, want := range map[string]string{
		"claude-opus-5-5":          "claude-opus-5-5",
		"gpt-5.4":                  "gpt-5.4",
		"":                         "",
		"unknown":                  "",
		"has space":                "",
		strings.Repeat("m", 129):   "",
		"<synthetic>":              "",
		"model\nwith a line break": "",
	} {
		got, err := newGuard(Claude).Page(0, page(0, false, Event{Type: EventUsage, Tokens: &Tokens{Input: 1}, Model: model}))
		if err != nil {
			t.Fatal(err)
		}
		if got[0].Model != want {
			t.Errorf("model %q passed as %q, want %q", model, got[0].Model, want)
		}
	}
}
