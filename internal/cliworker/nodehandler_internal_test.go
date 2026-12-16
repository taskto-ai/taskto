package cliworker

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

func nodeAcct(user int64) cliowner.Account {
	return cliowner.Account{User: user, Identity: IdentityForTest(user)}
}

func TestNodeHandlerIsOnlyForANodeWorker(t *testing.T) {
	for name, w := range map[string]*Worker{"nil": nil, "container": {}} {
		if h, err := NewNodeHandler(w, nodeAcct(1)); !errors.Is(err, ErrNotNode) || h != nil {
			t.Errorf("%s worker: %v %v", name, h, err)
		}
	}
}

func TestNodeHandlerNeedsAValidPairedAccount(t *testing.T) {
	w := &Worker{node: &nodeState{}}
	for name, a := range map[string]cliowner.Account{"empty": {}, "no identity": {User: 1}, "no user": {Identity: IdentityForTest(1)}} {
		if h, err := NewNodeHandler(w, a); !errors.Is(err, ErrUnknownAccount) || h != nil {
			t.Errorf("%s: %v %v", name, h, err)
		}
	}
	if _, err := NewNodeHandler(w, nodeAcct(1)); err != nil {
		t.Fatal(err)
	}
}

func eventsOf(n int, text string) []Event {
	out := make([]Event, n)
	for i := range out {
		out[i] = Event{Seq: i + 1, Type: EventText, Text: text}
	}
	return out
}

func encodedLen(t *testing.T, v any) int {
	t.Helper()
	rec := httptest.NewRecorder()
	reply(rec, v)
	return rec.Body.Len()
}

func TestNodeEventsPageStopsAtItsCountAndItsEncodedBytes(t *testing.T) {
	if NodePageBytes >= NodeMaxEventsReply {
		t.Fatalf("a page of %d bytes does not fit the client's %d", NodePageBytes, NodeMaxEventsReply)
	}
	many := eventsPage(eventsOf(NodePageEvents+50, "x"), false)
	if len(many.Events) != NodePageEvents || many.Done {
		t.Fatalf("count bound: %d events, done %v", len(many.Events), many.Done)
	}
	heavy := eventsPage(eventsOf(5, strings.Repeat("<", maxEventText)), false)
	if len(heavy.Events) < 1 || len(heavy.Events) >= 5 || encodedLen(t, heavy) > NodePageBytes {
		t.Fatalf("byte bound: %d events, %d bytes", len(heavy.Events), encodedLen(t, heavy))
	}
	one := eventsPage(eventsOf(1, strings.Repeat("<", maxEventText)), false)
	if len(one.Events) != 1 {
		t.Fatalf("a lone large event must still go out: %d", len(one.Events))
	}
	between := eventsPage(eventsOf(2, strings.Repeat("<", NodePageBytes/6+(NodeMaxEventsReply-NodePageBytes)/12)), false)
	if len(between.Events) != 2 || between.Events[0].Type != EventNotice || between.Events[0].Seq != 1 || between.Events[1].Seq != 2 || encodedLen(t, between) > NodePageBytes {
		t.Fatalf("an event too large for any page keeps its place: %+v", between.Events)
	}
	exact := eventsPage(eventsOf(3, strings.Repeat("a", NodePageBytes/3-60)), false)
	if len(exact.Events) != 2 && len(exact.Events) != 3 || encodedLen(t, exact) > NodePageBytes {
		t.Fatalf("plain text: %d events, %d bytes", len(exact.Events), encodedLen(t, exact))
	}
	over := eventsPage(eventsOf(3, strings.Repeat("a", NodePageBytes/2)), false)
	if len(over.Events) != 1 {
		t.Fatalf("two half pages and a third: %d events", len(over.Events))
	}
}

func TestNodeEventsPageSaysDoneOnlyWithTheWholeTail(t *testing.T) {
	events := append(eventsOf(3, "x"), Event{Seq: 4, Type: EventDone, Status: StatusOK})
	if p := eventsPage(events, true); !p.Done || len(p.Events) != 4 {
		t.Fatalf("whole tail: %+v", p)
	}
	long := append(eventsOf(NodePageEvents+1, "x"), Event{Seq: NodePageEvents + 2, Type: EventDone, Status: StatusOK})
	if p := eventsPage(long, true); p.Done || len(p.Events) != NodePageEvents {
		t.Fatalf("cut tail: done %v, %d events", p.Done, len(p.Events))
	}
	if p := eventsPage(nil, true); p.Done || len(p.Events) != 0 || p.Events == nil {
		t.Fatalf("nothing after the end: %+v", p)
	}
	if p := eventsPage(nil, false); p.Events == nil || p.Done {
		t.Fatalf("quiet: %+v", p)
	}
}

func TestNodeQuestionsListStopsAtItsCountAndBytesOldestFirst(t *testing.T) {
	small := make([]PermissionRequest, NodeMaxListed+5)
	for i := range small {
		small[i] = PermissionRequest{ID: fmt.Sprintf("q%03d", i), Turn: "t", CLI: Codex, Tool: "Bash", Input: "x", AskedAt: time.Unix(int64(i), 0)}
	}
	if got := fitQuestions(small); len(got) != NodeMaxListed || got[0].ID != "q000" {
		t.Fatalf("count bound: %d", len(got))
	}
	big := make([]PermissionRequest, 6)
	for i := range big {
		big[i] = PermissionRequest{ID: fmt.Sprintf("b%d", i), Turn: "t", CLI: Codex, Tool: "Bash", Input: strings.Repeat("<", maxToolText)}
	}
	got := fitQuestions(big)
	if len(got) == 0 || len(got) >= len(big) || got[0].ID != "b0" {
		t.Fatalf("byte bound: %d", len(got))
	}
	rec := httptest.NewRecorder()
	reply(rec, NodePermissionList{Requests: got})
	var list NodePermissionList
	if rec.Body.Len() > NodePermissionBytes || rec.Body.Len() > NodeMaxSmallReply || DecodeStrict(rec.Body, NodeMaxSmallReply, &list) != nil {
		t.Fatalf("the reply is %d bytes", rec.Body.Len())
	}
	if _, err := CleanNodePermissions(list.Requests); err != nil {
		t.Fatal(err)
	}
	if got := fitQuestions(nil); got == nil || len(got) != 0 {
		t.Fatalf("empty list: %v", got)
	}
}

func TestNodeRefusalsNameNoPathOrPairing(t *testing.T) {
	secret := "/home/someone/.state/0123456789abcdef"
	for name, c := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"a known refusal":   {fmt.Errorf("%s: %w", secret, ErrNodeState), http.StatusServiceUnavailable, "node_state"},
		"unknown account":   {fmt.Errorf("%s: %w", secret, ErrUnknownAccount), http.StatusConflict, "unknown_account"},
		"a bad request":     {badRequest{errors.New(secret)}, http.StatusBadRequest, "invalid"},
		"anything else":     {errors.New("open " + secret), http.StatusInternalServerError, "failed"},
		"the folder itself": {errNodeDir, http.StatusInternalServerError, "failed"},
	} {
		rec := httptest.NewRecorder()
		refuseNode(rec, c.err)
		var body NodeErrorReply
		if rec.Code != c.status || DecodeStrict(rec.Body, NodeMaxErrorReply, &body) != nil || body.Code != c.code || body.Error == "" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
		if strings.Contains(body.Error, "home") || strings.Contains(body.Error, "0123456789abcdef") {
			t.Errorf("%s: the text carries %q", name, body.Error)
		}
	}
}

func TestNodeQueryIntsAreCanonicalAndSingle(t *testing.T) {
	for raw, want := range map[string]bool{
		"user=1": true, "user=907": true, "user=0": true, "user=-4": true,
		"user=01": false, "user=%2B1": false, "user=": false, "user=1&user=1": false, "": false, "user=1.0": false,
		"user=-0": false, "user=99999999999999999999": false, "user= 1": false,
	} {
		q, _ := url.ParseQuery(raw)
		if _, ok := queryInt(q, "user"); ok != want {
			t.Errorf("%q: %v", raw, ok)
		}
	}
}

func TestNodeEventsPageFitsWhatTheGuardExpects(t *testing.T) {
	page := eventsPage(append(eventsOf(2, "x"), Event{Seq: 3, Type: EventDone, Status: StatusOK}), true)
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	var back NodeEventsPage
	if err := DecodeStrict(strings.NewReader(string(raw)), NodeMaxEventsReply, &back); err != nil {
		t.Fatal(err)
	}
	if err := checkPageShape(0, back); err != nil {
		t.Fatal(err)
	}
}

func TestNodeEventsKeepTheirPlaceWhenTheyCannotBeEncoded(t *testing.T) {
	far := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	events := []Event{
		{Seq: 1, Type: EventText, Text: "a"},
		{Seq: 2, Type: EventUsage, Limits: []Limit{{Window: "primary", ResetsAt: &far}}},
		{Seq: 3, Type: EventDone, Status: StatusOK},
	}
	page := eventsPage(events, true)
	if len(page.Events) != 3 || !page.Done || page.Events[1].Type != EventNotice || page.Events[1].Seq != 2 {
		t.Fatalf("page = %+v", page)
	}
	if _, err := json.Marshal(page); err != nil {
		t.Fatal(err)
	}
}

func TestNodeTurnsPublishOnlyEventsTheGuardAndAPageCanTake(t *testing.T) {
	far := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	turn := &Turn{work: new(os.File), changed: make(chan struct{}), ended: make(chan struct{}), cancel: func() {}}
	turn.emit(Event{Type: EventSession, Session: strings.Repeat("s", 2<<20)})
	turn.emit(Event{Type: EventTool, Tool: &Tool{ID: strings.Repeat("i", 300), Name: strings.Repeat("n", 300), Status: strings.Repeat("s", 300), Input: strings.Repeat("x", 4096), Output: strings.Repeat("y", 4096)}})
	turn.emit(Event{Type: EventPermission, Permission: &Permission{ID: strings.Repeat("p", 300), Tool: strings.Repeat("t", 300), Input: strings.Repeat("z", 4096), Reason: strings.Repeat("r", 4096)}})
	turn.emit(Event{Type: EventUsage, Limits: []Limit{{Window: "primary", ResetsAt: &far}}})
	turn.finish(Event{Status: StatusOK})
	events, done, _ := turn.Events(0)
	if !done || len(events) != 4 {
		t.Fatalf("%d events, done %v: %+v", len(events), done, events)
	}
	for i, e := range events {
		if e.Seq != i+1 {
			t.Fatalf("event %d has seq %d", i, e.Seq)
		}
	}
	page := eventsPage(events, done)
	raw, err := json.Marshal(page)
	if err != nil || len(raw) > NodePageBytes {
		t.Fatalf("page: %d bytes, %v", len(raw), err)
	}
	for _, e := range page.Events {
		if e.Type == EventNotice && e.Text == "an event of the CLI could not be shown" {
			t.Fatalf("an event was left for the page to replace: %+v", e)
		}
	}
	guard := NewNodeEventGuard(Codex, "", "", nil)
	if _, err := guard.Page(0, page); err != nil {
		t.Fatalf("the strict client refused the page: %v", err)
	}
}
