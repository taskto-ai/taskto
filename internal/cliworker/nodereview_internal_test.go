package cliworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestASingleCaseVariantFieldIsRefused(t *testing.T) {
	cases := map[string]string{
		"top level": strings.Replace(validHealth(), `"protocol":1`, `"Protocol":1`, 1),
		"nested":    strings.Replace(validHealth(), `"found":true`, `"Found":true`, 1),
		"upper":     strings.Replace(validHealth(), `"boot":"boot-1"`, `"BOOT":"boot-1"`, 1),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { writeJSON(rw, 200, body) }))
			if h, err := c.NodeHealth(context.Background()); !errors.Is(err, ErrBadReply) {
				t.Fatalf("health = %+v err = %v", h, err)
			}
		})
	}
}

func TestAMalformedReplyNeverCarriesTheNodesWords(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
	}{
		"error body, unknown key":         {500, `{"node_chosen_marker":"x"}`},
		"error body, duplicate key":       {500, `{"NODE_CHOSEN_MARKER":1,"node_chosen_marker":2}`},
		"error body, case variant":        {500, `{"ERROR_node_chosen_marker":1}`},
		"success body, unknown key":       {200, `{"node_chosen_marker":"x"}`},
		"success body, duplicate key":     {200, `{"node_chosen_marker":1,"NODE_CHOSEN_MARKER":2}`},
		"success body, nested unknown":    {200, `{"clis":{"claude":{"node_chosen_marker":1}}}`},
		"success body, duplicate map key": {200, `{"clis":{"NODE_CHOSEN_MARKER":{"found":true},"node_chosen_marker":{"found":true}}}`},
		"success body, bad syntax":        {200, `{"version":node_chosen_marker}`},
		"error body, bad syntax":          {500, `{"error":node_chosen_marker}`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { writeJSON(rw, tc.status, tc.body) }))
			_, err := c.NodeHealth(context.Background())
			if err == nil || strings.Contains(strings.ToLower(err.Error()), "node_chosen_marker") {
				t.Fatalf("err = %v", err)
			}
			if tc.status == 200 && !errors.Is(err, ErrBadReply) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestAValueTheDecoderRefusesNeverCarriesTheNodesWords(t *testing.T) {
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		writeJSON(rw, 200, `{"requests":[{"id":"q","turn":"t1","cli":"claude","tool":"Bash","asked_at":"node_chosen_marker"}]}`)
	}))
	_, err := c.NodePermissions(context.Background(), nodeAccount(), 9)
	if !errors.Is(err, ErrBadReply) || strings.Contains(err.Error(), "node_chosen_marker") {
		t.Fatalf("err = %v", err)
	}
}

func TestStartAndStopRepliesMustAnswerBeforeTheyAreBelieved(t *testing.T) {
	for name, body := range map[string]string{"null": `null`, "empty object": `{}`, "null field": `{"x":null}`} {
		t.Run(name, func(t *testing.T) {
			c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				if body == `{"x":null}` {
					field := "attached"
					if strings.HasSuffix(r.URL.Path, "/stop") {
						field = "over"
					}
					writeJSON(rw, 200, `{"`+field+`":null}`)
					return
				}
				writeJSON(rw, 200, body)
			}))
			if got, err := c.StartNodeTurn(context.Background(), validSpec()); !errors.Is(err, ErrBadReply) || got {
				t.Fatalf("start = %v %v", got, err)
			}
			if got, err := c.StopNodeTurn(context.Background(), nodeAccount(), "t1"); !errors.Is(err, ErrBadReply) || got {
				t.Fatalf("stop = %v %v", got, err)
			}
		})
	}
	for name, tc := range map[string]struct {
		body string
		want bool
	}{"false": {`false`, false}, "true": {`true`, true}} {
		t.Run(name, func(t *testing.T) {
			c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/stop") {
					writeJSON(rw, 200, `{"over":`+tc.body+`}`)
					return
				}
				writeJSON(rw, 200, `{"attached":`+tc.body+`}`)
			}))
			if got, err := c.StartNodeTurn(context.Background(), validSpec()); err != nil || got != tc.want {
				t.Fatalf("start = %v %v", got, err)
			}
			if got, err := c.StopNodeTurn(context.Background(), nodeAccount(), "t1"); err != nil || got != tc.want {
				t.Fatalf("stop = %v %v", got, err)
			}
		})
	}
}

func TestAReplayCannotReplaceTheFinishedPage(t *testing.T) {
	cases := map[string]NodeEventsPage{
		"text at both places, not done": page(0, false, text("a"), text("b")),
		"done earlier":                  page(0, true, finish()),
		"done at the wrong place":       page(0, true, text("a"), finish(), finish()),
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			g := newGuard(Claude)
			if _, err := g.Page(0, page(0, true, text("a"), finish())); err != nil {
				t.Fatal(err)
			}
			if got, err := g.Page(0, p); !errors.Is(err, ErrEventPage) {
				t.Fatalf("got = %+v err = %v", got, err)
			}
		})
	}
	g := newGuard(Claude)
	if _, err := g.Page(0, page(0, true, text("a"), finish())); err != nil {
		t.Fatal(err)
	}
	if got, err := g.Page(1, page(1, true, finish())); err != nil || len(got) != 1 || got[0].Type != EventDone {
		t.Fatalf("a genuine repeat of the tail: %+v %v", got, err)
	}
}

func TestARejectedPageCannotPinACodexSession(t *testing.T) {
	session := func(id string) Event { return Event{Type: EventSession, Session: id} }
	g := newGuard(Codex)
	if _, err := g.Page(0, page(0, false, session("thread-9"), Event{Type: EventTool})); !errors.Is(err, ErrEventPage) {
		t.Fatalf("err = %v", err)
	}
	got, err := g.Page(0, page(0, false, session("thread-10")))
	if err != nil || len(got) != 1 || got[0].Session != "thread-10" {
		t.Fatalf("a rejected page pinned the session: %+v %v", got, err)
	}
}

func TestANodeRemoteNeverSendsAContainerTurnSpec(t *testing.T) {
	var hits atomic.Int32
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		writeJSON(rw, 200, `{"attached":true}`)
	}))
	spec := TurnSpec{
		ID: "c7-1", User: 7, Identity: nodeIdentity(), CLI: Claude, Conversation: 7, Session: "sess-1", Prompt: "hi",
		Proxy: &Proxy{URL: "http://proxy.invalid", Token: strings.Repeat("p", 32)},
	}
	if _, _, err := c.StartTurn(spec); err == nil || hits.Load() != 0 {
		t.Fatalf("err = %v hits = %d", err, hits.Load())
	}
}

func TestANodeNeverGetsAnOpenCodeTurnWhateverElseIsValid(t *testing.T) {
	var hits atomic.Int32
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		writeJSON(rw, 200, `{"attached":true}`)
	}))
	for name, mutate := range map[string]func(*NodeTurnSpec){
		"fresh":   func(s *NodeTurnSpec) { s.Session, s.FallbackSession, s.Resume = "", "", false },
		"resumed": func(s *NodeTurnSpec) { s.FallbackSession, s.Resume = "", true },
	} {
		t.Run(name, func(t *testing.T) {
			s := validSpec()
			s.CLI = OpenCode
			mutate(&s)
			if err := s.Check(); err == nil {
				t.Fatal("accepted")
			}
			if _, err := c.StartNodeTurn(context.Background(), s); err == nil || hits.Load() != 0 {
				t.Fatalf("err = %v hits = %d", err, hits.Load())
			}
		})
	}
}

func TestATimeToLiveThatWrapsToAValidDurationIsRefused(t *testing.T) {
	for _, ttl := range []int64{1<<58 + 1000, 1<<59 + 1000, 1<<63 - 1} {
		s := validSpec()
		s.TTLMillis = ttl
		if err := s.Check(); err == nil {
			t.Fatalf("%d accepted", ttl)
		}
	}
}

func TestACodexSessionMustBeWellFormed(t *testing.T) {
	g := newGuard(Codex)
	got, err := g.Page(0, page(0, false, Event{Type: EventSession, Session: "has space"}))
	if err != nil || len(got) != 0 {
		t.Fatalf("got = %+v %v", got, err)
	}
	got, err = g.Page(0, page(0, false, Event{Type: EventSession, Session: "thread-9"}))
	if err != nil || len(got) != 1 {
		t.Fatalf("a good id after a malformed one: %+v %v", got, err)
	}
}

func TestUsageTextAndWindowAreCutAtTheirLimits(t *testing.T) {
	long := strings.Repeat("d", maxLimitText+1)
	atLimit := strings.Repeat("d", maxLimitText)
	for name, l := range map[string]Limit{
		"detail": {Window: "plan", Detail: long},
		"status": {Window: "plan", Status: long},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := newGuard(Claude).Page(0, page(0, false, Event{Type: EventUsage, Limits: []Limit{l}}))
			if err != nil || len(got[0].Limits) != 0 {
				t.Fatalf("got = %+v %v", got, err)
			}
		})
	}
	got, err := newGuard(Claude).Page(0, page(0, false, Event{Type: EventUsage, Limits: []Limit{{Window: "plan", Detail: atLimit, Status: atLimit, WindowMinutes: 1 << 40}}}))
	if err != nil || len(got[0].Limits) != 1 || got[0].Limits[0].WindowMinutes != 60*24*60 {
		t.Fatalf("got = %+v %v", got, err)
	}
}

func TestTheClientRunsEveryEventsPageThroughTheGuardAndTheEventsCap(t *testing.T) {
	var body atomic.Value
	body.Store(`{"events":[{"seq":1,"type":"text","text":"a"},{"seq":3,"type":"text","text":"c"}],"done":false}`)
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { writeJSON(rw, 200, body.Load().(string)) }))
	g := newGuard(Claude)
	if _, _, err := c.NodeEvents(context.Background(), nodeAccount(), "t1", 0, g); !errors.Is(err, ErrEventPage) {
		t.Fatalf("a page with a gap: %v", err)
	}
	var big []string
	for i := 1; i <= NodeMaxEventsReply/maxEventText+1; i++ {
		big = append(big, fmt.Sprintf(`{"seq":%d,"type":"text","text":%q}`, i, strings.Repeat("a", maxEventText)))
	}
	body.Store(`{"events":[` + strings.Join(big, ",") + `],"done":false}`)
	if _, _, err := c.NodeEvents(context.Background(), nodeAccount(), "t1", 0, newGuard(Claude)); !errors.Is(err, ErrReplyTooLarge) {
		t.Fatalf("a reply past the cap: %v", err)
	}
	body.Store(`{"events":[{"seq":1,"type":"text","text":"a"}],"done":false}`)
	events, done, err := c.NodeEvents(context.Background(), nodeAccount(), "t1", 0, newGuard(Claude))
	if err != nil || done || len(events) != 1 {
		t.Fatalf("a good page: %+v %v %v", events, done, err)
	}
}

func TestPollersReadingThePageTogetherCountItOnce(t *testing.T) {
	g := newGuard(Claude)
	p := page(0, false, text("a"), text("b"), Event{Type: "surprise"})
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if _, err := g.Page(0, p); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if g.events != 3 || g.text != 2 || g.Dropped() != 1 {
		t.Fatalf("counted %d events %d bytes %d dropped", g.events, g.text, g.Dropped())
	}
}

func TestAnExactFieldNameIsRequiredInsideAnEventsArray(t *testing.T) {
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		writeJSON(rw, 200, `{"events":[{"Seq":1,"type":"text","text":"a"}],"done":false}`)
	}))
	if events, _, err := c.NodeEvents(context.Background(), nodeAccount(), "t1", 0, newGuard(Claude)); !errors.Is(err, ErrBadReply) {
		t.Fatalf("events = %+v err = %v", events, err)
	}
}

type shadowInner struct {
	Label string `json:"label"`
}

type shadowPromoted struct {
	Note string `json:"note"`
}

type shadowBase struct {
	Value shadowPromoted `json:"value"`
}

type shadowReply struct {
	Value shadowInner `json:"value"`
	shadowBase
}

func TestAnOuterFieldShadowsAnEmbeddedOneAsGoDecodesIt(t *testing.T) {
	var out shadowReply
	if err := DecodeStrict(strings.NewReader(`{"value":{"label":"fine"}}`), 1<<10, &out); err != nil || out.Value.Label != "fine" {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	if err := DecodeStrict(strings.NewReader(`{"value":{"note":"x"}}`), 1<<10, &out); !errors.Is(err, ErrBadReply) {
		t.Fatalf("the shadowed field's own names: %v", err)
	}
}

type deepNote struct {
	Value shadowPromoted `json:"value"`
}

type deepOne struct{ deepNote }

type deepTwo struct{ deepOne }

type shallowLabel struct {
	Value shadowInner `json:"value"`
}

type shallowOne struct{ shallowLabel }

type promotedBranches struct {
	deepTwo
	shallowOne
}

func TestTheShallowerOfTwoPromotedFieldsIsTheOneNamed(t *testing.T) {
	var sample promotedBranches
	sample.Value.Label = "fine"
	wire, err := json.Marshal(sample)
	if err != nil || string(wire) != `{"value":{"label":"fine"}}` {
		t.Fatalf("wire = %s err = %v", wire, err)
	}
	var out promotedBranches
	if err := DecodeStrict(bytes.NewReader(wire), 1<<10, &out); err != nil || out.Value.Label != "fine" {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	if err := DecodeStrict(strings.NewReader(`{"value":{"note":"x"}}`), 1<<10, &out); !errors.Is(err, ErrBadReply) {
		t.Fatalf("the deeper field's names: %v", err)
	}
}

type sharedLeaf struct {
	Value shadowInner `json:"value"`
}

type sharedMiddle struct{ sharedLeaf }

type sharedLeft struct{ sharedMiddle }

type sharedRight struct{ sharedMiddle }

type sharedBranches struct {
	sharedLeft
	sharedRight
}

func TestAnIntermediateEmbeddedByTwoBranchesNamesItsFieldOnce(t *testing.T) {
	var sample sharedBranches
	sample.sharedLeft.Value.Label = "left"
	wire, err := json.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	var out sharedBranches
	if err := DecodeStrict(bytes.NewReader(wire), 1<<10, &out); err != nil {
		t.Fatalf("%s: %v", wire, err)
	}
	var twice struct {
		sharedLeft
		sharedRight
		Value shadowInner `json:"value"`
	}
	if err := DecodeStrict(strings.NewReader(`{"value":{"label":"outer"}}`), 1<<10, &twice); err != nil {
		t.Fatalf("the outer field over both branches: %v", err)
	}
}
