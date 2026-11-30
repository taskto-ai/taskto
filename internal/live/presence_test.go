package live

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func (g *rig) present(session string, user int64) *stream {
	g.t.Helper()
	res := g.open(session, "present=1&user="+strconv.FormatInt(user, 10))
	g.t.Cleanup(func() { _ = res.Body.Close() })
	if res.StatusCode != http.StatusOK {
		g.t.Fatalf("connect = %d", res.StatusCode)
	}
	s := &stream{t: g.t, res: res, r: bufio.NewReader(res.Body)}
	s.line()
	s.line()
	if ev := s.event(); ev.Type != TypeReady {
		g.t.Fatalf("first event = %+v, want ready", ev)
	}
	return s
}

func (s *stream) members() []int64 {
	s.t.Helper()
	ev := s.event()
	if ev.Type != TypePresence {
		s.t.Fatalf("event = %+v, want the presence list", ev)
	}
	var body struct {
		Members []struct {
			User int64 `json:"user"`
		} `json:"members"`
	}
	if err := json.Unmarshal(ev.Data, &body); err != nil {
		s.t.Fatal(err)
	}
	out := []int64{}
	for _, m := range body.Members {
		out = append(out, m.User)
	}
	return out
}

func (s *stream) expect(typ string, user int64) {
	s.t.Helper()
	ev := s.event()
	var body struct {
		User int64 `json:"user"`
	}
	_ = json.Unmarshal(ev.Data, &body)
	if ev.Type != typ || body.User != user {
		s.t.Fatalf("event = %+v, want %s of %d", ev, typ, user)
	}
}

func (s *stream) marker(g *rig, name string) {
	s.t.Helper()
	g.publish(`{"m":"` + name + `"}`)
	if ev := s.event(); ev.Type != "stroke" || string(ev.Data) != `{"m":"`+name+`"}` {
		s.t.Fatalf("event = %+v, want the marker %s and nothing before it", ev, name)
	}
}

func TestANewcomerGetsTheListAndOthersAreToldOnceWhenThePersonFirstArrivesAndLastLeaves(t *testing.T) {
	g := newRig(t, Config{})
	a := g.present("a", 1)
	if got := a.members(); fmt.Sprint(got) != "[1]" {
		t.Fatalf("the first list = %v", got)
	}
	b := g.present("b", 2)
	if got := b.members(); fmt.Sprint(got) != "[1 2]" {
		t.Fatalf("the second list = %v", got)
	}
	a.expect(TypeJoin, 2)

	second := g.present("b2", 2)
	if got := second.members(); fmt.Sprint(got) != "[1 2]" {
		t.Fatalf("the list for a second stream of the same person = %v", got)
	}
	a.marker(g, "after-second-stream")

	g.endSession("b")
	b.ended()
	a.marker(g, "after-first-close")
	g.endSession("b2")
	second.ended()
	a.expect(TypeLeave, 2)
	a.marker(g, "after-leave")
}

func TestAStreamWhoseCheckFailsOnConnectIsNeverAnnounced(t *testing.T) {
	g := newRig(t, Config{})
	a := g.present("a", 1)
	a.members()
	g.denied.Store(2)
	res := g.open("b", "present=1&user=2")
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusOK {
		t.Fatal("a person whose check failed was served")
	}
	g.waitSubscribers(1)
	a.marker(g, "nothing-before")
	if g.hub.Present(room, 2) {
		t.Fatal("a refused person is present")
	}
}

func TestAPersonWhoseAccessEndedLeavesAtTheNextEventAndOthersAreTold(t *testing.T) {
	g := newRig(t, Config{})
	a := g.present("a", 1)
	a.members()
	b := g.present("b", 2)
	b.members()
	a.expect(TypeJoin, 2)
	g.denied.Store(2)
	g.publish(`{"secret":1}`)
	b.endedWithoutData()
	if ev := a.event(); ev.Type != "stroke" {
		t.Fatalf("event = %+v", ev)
	}
	a.expect(TypeLeave, 2)
	if g.hub.Present(room, 2) {
		t.Fatal("a person who lost access is still present")
	}
}

func TestEndingAPersonsAccessOnTheHubAnnouncesTheirLeaveToTheOthers(t *testing.T) {
	g := newRig(t, Config{})
	a := g.present("a", 1)
	a.members()
	b := g.present("b", 2)
	b.members()
	a.expect(TypeJoin, 2)
	g.hub.EndUserIn(room.SpaceID, 2)
	b.ended()
	a.expect(TypeLeave, 2)
}

func TestAnEventPublishedExceptForAPersonIsNotSentToThemOnAnyStream(t *testing.T) {
	g := newRig(t, Config{})
	a := g.present("a", 1)
	a.members()
	b := g.present("b", 2)
	b.members()
	a.expect(TypeJoin, 2)
	b2 := g.present("b2", 2)
	b2.members()
	if _, err := g.hub.PublishExcept(room, "cursor", json.RawMessage(`{"user":2}`), 2); err != nil {
		t.Fatal(err)
	}
	if ev := a.event(); ev.Type != "cursor" {
		t.Fatalf("event = %+v", ev)
	}
	g.publish(`{"m":"x"}`)
	for _, s := range []*stream{b, b2} {
		if ev := s.event(); ev.Type != "stroke" {
			t.Fatalf("the excluded person got %+v", ev)
		}
	}
}

func presentSub(t *testing.T, h *Hub, user int64) *subscriber {
	t.Helper()
	who := json.RawMessage(`{"user":` + strconv.FormatInt(user, 10) + `}`)
	s, err := h.subscribe(room, user, who, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.unsubscribe(s) })
	h.announce(s)
	return s
}

func fill(s *subscriber) {
	for len(s.ch) < cap(s.ch) {
		s.ch <- Event{Type: "filler"}
	}
}

func TestTwoPresentStreamsThatFellBehindAtOnceAreCutOnceEachWithoutHangingTheHub(t *testing.T) {
	h := New(Config{Buffer: 4})
	var subs []*subscriber
	for user := int64(1); user <= 3; user++ {
		subs = append(subs, presentSub(t, h, user))
		for _, s := range subs {
			for len(s.ch) > 0 {
				<-s.ch
			}
		}
	}
	a, b, c := subs[0], subs[1], subs[2]
	fill(a)
	fill(b)
	done := make(chan struct{})
	go func() {
		defer close(done)
		publish(t, h, room, "stroke", `{}`)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the hub hung cutting two streams that fell behind in one publish")
	}
	if h.Present(room, 1) || h.Present(room, 2) || !h.Present(room, 3) {
		t.Fatal("exactly the two streams that fell behind should be gone")
	}
	var leaves []int64
	for ev := range c.ch {
		if ev.Type == TypeLeave {
			var body struct {
				User int64 `json:"user"`
			}
			_ = json.Unmarshal(ev.Data, &body)
			leaves = append(leaves, body.User)
		}
		if len(c.ch) == 0 {
			break
		}
	}
	if len(leaves) != 2 {
		t.Fatalf("the reader was told of %v, want one leave for each of the two", leaves)
	}
}

func TestAReaderKeepingUpIsToldWhenAStreamThatFellBehindIsCut(t *testing.T) {
	h := New(Config{Buffer: 4})
	reader := presentSub(t, h, 1)
	slow := presentSub(t, h, 2)
	var seen []Event
	drain := func() {
		for len(reader.ch) > 0 {
			seen = append(seen, <-reader.ch)
		}
	}
	for range 5 {
		publish(t, h, room, "stroke", `{}`)
		drain()
	}
	h.mu.Lock()
	cut := slow.detached
	h.mu.Unlock()
	if !cut || h.Present(room, 2) {
		t.Fatal("the stream nobody read was never cut")
	}
	leaves := 0
	for _, ev := range seen {
		if ev.Type == TypeLeave && string(ev.Data) == `{"user":2}` {
			leaves++
		}
	}
	if leaves != 1 {
		t.Fatalf("the reader got %d leaves of the cut stream, want 1 (events %+v)", leaves, seen)
	}
}

func TestPresentAnswersOnlyForAPersonWithAnAnnouncedStreamOnThatTopic(t *testing.T) {
	h := New(Config{})
	_, _, stop, err := h.Subscribe(context.Background(), room, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if h.Present(room, 5) {
		t.Fatal("a plain subscriber is present")
	}
	s, err := h.subscribe(room, 6, json.RawMessage(`{"user":6}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.unsubscribe(s)
	if h.Present(room, 6) {
		t.Fatal("a stream that was not announced is present")
	}
	h.announce(s)
	if !h.Present(room, 6) || h.Present(Topic{Kind: "board", SpaceID: 7, Generation: 4, ResourceID: 11}, 6) {
		t.Fatal("presence is not by topic and generation")
	}
}

func TestAPersonWhoIsExcludedNeverSeesAGapInTheNumbersTheyAreSent(t *testing.T) {
	g := newRig(t, Config{})
	a := g.present("a", 1)
	a.members()
	b := g.present("b", 2)
	b.members()
	a.expect(TypeJoin, 2)
	if _, err := g.hub.PublishExcept(room, "cursor", json.RawMessage(`{"user":2}`), 2); err != nil {
		t.Fatal(err)
	}
	a.expect("cursor", 2)
	g.publish(`{"m":"everyone"}`)
	for name, s := range map[string]*stream{"the excluded person": b, "the one who saw it all": a} {
		if ev := s.event(); ev.Type != "stroke" || ev.Seq != 1 {
			t.Fatalf("%s: next event = %+v, want the first numbered event, seq 1: nothing they were not sent may use a number", name, ev)
		}
	}
	g.publish(`{"m":"again"}`)
	for name, s := range map[string]*stream{"the excluded person": b, "the one who saw it all": a} {
		if ev := s.event(); ev.Seq != 2 {
			t.Fatalf("%s: next event = %+v, want seq 2", name, ev)
		}
	}
}

func TestEveryoneOnATopicIsInTheListANewcomerGetsHoweverManyThereAre(t *testing.T) {
	h := New(Config{Buffer: 1024})
	const here = 250
	for user := int64(1); user <= here; user++ {
		presentSub(t, h, user)
	}
	newcomer := presentSub(t, h, here+1)
	<-newcomer.ch
	ev := <-newcomer.ch
	var list struct {
		Members []struct {
			User int64 `json:"user"`
		} `json:"members"`
	}
	if err := json.Unmarshal(ev.Data, &list); err != nil || ev.Type != TypePresence {
		t.Fatalf("event = %+v, %v", ev, err)
	}
	if len(list.Members) != here+1 {
		t.Fatalf("the newcomer was told of %d people, want all %d", len(list.Members), here+1)
	}
}
