package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/live"
	"taskto.ai/taskto/internal/whiteboard"
)

const presenceBoard = "plan.whiteboard.json"

func (w *wbStack) cursor(cookie string, space int64, path string, body any) (int, map[string]any) {
	w.t.Helper()
	return w.browser(cookie, http.MethodPost, w.route(space, path, "/cursor"), body)
}

func at(x, y float64) map[string]any { return map[string]any{"x": x, "y": y} }

func (w *wbStack) advance(d time.Duration) {
	w.mu.Lock()
	w.now = w.now.Add(d)
	w.mu.Unlock()
}

func (w *wbStack) tableRows() map[string]int64 {
	w.t.Helper()
	rows, err := w.sqlDB.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		w.t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			w.t.Fatal(err)
		}
		names = append(names, n)
	}
	_ = rows.Close()
	out := map[string]int64{}
	for _, n := range names {
		out[n] = w.count(`SELECT count(*) FROM "` + n + `"`)
	}
	return out
}

func (s *liveStream) expectEvent(typ string, user int64) map[string]any {
	s.t.Helper()
	ev := s.next()
	_, data := s.decode(ev)
	if ev.Type != typ || data["user"] != float64(user) {
		s.t.Fatalf("event = %s %v, want %s of user %d", ev.Type, data, typ, user)
	}
	return data
}

func (s *liveStream) decode(ev live.Event) (string, map[string]any) {
	s.t.Helper()
	var data map[string]any
	if len(ev.Data) > 0 {
		if err := json.Unmarshal(ev.Data, &data); err != nil {
			s.t.Fatal(err)
		}
	}
	return ev.Type, data
}

func (s *liveStream) expectOps() {
	s.t.Helper()
	ev := s.next()
	if ev.Type != whiteboard.EventOps {
		s.t.Fatalf("event = %s %s, want ops and nothing before it", ev.Type, ev.Data)
	}
}

func TestPresenceAndCursorsReachOnlyPeopleWhoCanReadTheSpace(t *testing.T) {
	w := newWBStack(t)
	w.addViewer(w.secret, w.bob)
	w.create(w.carol.cookie, w.secret, presenceBoard)
	w.create(w.bob.cookie, w.team, presenceBoard)

	carols := w.watch(w.carol.cookie, w.secret, presenceBoard)
	if got := w.status(w.alice.cookie, w.base+w.route(w.secret, presenceBoard, "/live")); got != http.StatusNotFound {
		t.Fatalf("an admin outside the space opened the live stream: %d", got)
	}
	bobs := w.watch(w.bob.cookie, w.secret, presenceBoard)
	carols.expectEvent(live.TypeJoin, w.bob.id)

	for name, c := range map[string]struct {
		cookie string
		space  int64
		want   int
	}{
		"no login":                       {"", w.secret, http.StatusUnauthorized},
		"an admin outside the space":     {w.alice.cookie, w.secret, http.StatusNotFound},
		"a member of other spaces only":  {w.carol.cookie, w.team, http.StatusNotFound},
		"somebody's private space":       {w.bob.cookie, w.alice.private, http.StatusNotFound},
		"a viewer, who may only look on": {w.bob.cookie, w.secret, http.StatusNoContent},
	} {
		if code, body := w.cursor(c.cookie, c.space, presenceBoard, at(5, 6)); code != c.want {
			t.Errorf("%s: cursor = %d %v, want %d", name, code, body, c.want)
		}
	}
	data := carols.expectEvent(whiteboard.EventCursor, w.bob.id)
	if data["x"] != float64(5) || data["y"] != float64(6) {
		t.Fatalf("the viewer's cursor arrived as %v", data)
	}
	w.draw(w.carol.cookie, w.secret, presenceBoard, "a")
	carols.expectOps()
	if ev := bobs.next(); ev.Type != whiteboard.EventOps {
		t.Fatalf("the viewer's own stream got %s %s, want ops: no cursor of its own", ev.Type, ev.Data)
	}
}

func TestACursorGoesToEveryoneButItsSenderAndCarriesOnlyWhoWhereAndNothingIsStored(t *testing.T) {
	w := newWBStack(t)
	w.create(w.bob.cookie, w.team, presenceBoard)
	bobs := w.watch(w.bob.cookie, w.team, presenceBoard)
	alices := w.watch(w.alice.cookie, w.team, presenceBoard)
	bobs.expectEvent(live.TypeJoin, w.alice.id)
	before := w.tableRows()
	saves := w.saves()

	for i := range 5 {
		if code, body := w.cursor(w.alice.cookie, w.team, presenceBoard, at(12.5+float64(i), -3)); code != http.StatusNoContent {
			t.Fatalf("cursor = %d %v", code, body)
		}
	}
	for i := range 5 {
		ev := bobs.next()
		typ, data := bobs.decode(ev)
		keys := []string{}
		for k := range data {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if typ != whiteboard.EventCursor || strings.Join(keys, ",") != "user,x,y" || data["x"] != 12.5+float64(i) || data["y"] != float64(-3) {
			t.Fatalf("cursor %d arrived as %s %v: it may carry the person, x and y only", i, typ, data)
		}
	}
	after := w.tableRows()
	for table, n := range before {
		if after[table] != n {
			t.Errorf("table %s went from %d to %d rows while people moved their pointers", table, n, after[table])
		}
	}
	if w.saves() != saves {
		t.Errorf("pointer moves scheduled a save")
	}
	w.draw(w.bob.cookie, w.team, presenceBoard, "a")
	alices.expectOps()
}

func TestCursorsAreRefusedPastTheLimitPerPersonAndTheLimitPasses(t *testing.T) {
	w := newWBStack(t)
	w.create(w.bob.cookie, w.team, presenceBoard)
	bobs := w.watch(w.bob.cookie, w.team, presenceBoard)
	alices := w.watch(w.alice.cookie, w.team, presenceBoard)
	bobs.expectEvent(live.TypeJoin, w.alice.id)

	for i := range 20 {
		if code, body := w.cursor(w.alice.cookie, w.team, presenceBoard, at(float64(i), 0)); code != http.StatusNoContent {
			t.Fatalf("cursor %d = %d %v", i, code, body)
		}
	}
	code, body := w.cursor(w.alice.cookie, w.team, presenceBoard, at(99, 0))
	if code != http.StatusTooManyRequests || body["code"] != "whiteboard_cursor_rate_limited" {
		t.Fatalf("the 21st cursor in a second = %d %v", code, body)
	}
	if code, _ := w.cursor(w.bob.cookie, w.team, presenceBoard, at(1, 1)); code != http.StatusNoContent {
		t.Fatalf("another person was refused too: %d", code)
	}
	w.advance(2 * time.Second)
	if code, _ := w.cursor(w.alice.cookie, w.team, presenceBoard, at(100, 0)); code != http.StatusNoContent {
		t.Fatalf("after the window = %d", code)
	}
	for i := range 20 {
		if data := bobs.expectEvent(whiteboard.EventCursor, w.alice.id); data["x"] != float64(i) {
			t.Fatalf("cursor %d arrived as %v", i, data)
		}
	}
	if data := bobs.expectEvent(whiteboard.EventCursor, w.alice.id); data["x"] != float64(100) {
		t.Fatalf("the refused cursor was sent anyway, got %v", data)
	}
	alices.expectEvent(whiteboard.EventCursor, w.bob.id)
}

func TestACursorWithAnythingButTwoBoundedNumbersIsRefusedAndSentToNoOne(t *testing.T) {
	w := newWBStack(t)
	w.create(w.bob.cookie, w.team, presenceBoard)
	bobs := w.watch(w.bob.cookie, w.team, presenceBoard)
	w.watch(w.alice.cookie, w.team, presenceBoard)
	bobs.expectEvent(live.TypeJoin, w.alice.id)
	for name, body := range map[string]any{
		"free text":     map[string]any{"x": 1, "y": 2, "text": "hello"},
		"a name":        map[string]any{"x": 1, "y": 2, "name": "Mallory"},
		"a missing y":   map[string]any{"x": 1},
		"x as text":     map[string]any{"x": "1", "y": 2},
		"too far":       at(2e6, 0),
		"too far above": at(0, -2e6),
		"not an object": []int{1, 2},
	} {
		if code, _ := w.cursor(w.alice.cookie, w.team, presenceBoard, body); code != http.StatusBadRequest {
			t.Errorf("%s: cursor = %d, want 400", name, code)
		}
	}
	if code, _ := w.cursor(w.alice.cookie, w.team, "plan.md", at(1, 1)); code != http.StatusNotFound {
		t.Errorf("a cursor on a path that is not a whiteboard = %d, want 404", code)
	}
	w.draw(w.alice.cookie, w.team, presenceBoard, "a")
	bobs.expectOps()
}

func TestTheOthersAreToldOnceWhenAPersonsLastStreamClosesAndACursorAfterwardsReachesNoOne(t *testing.T) {
	w := newWBStack(t)
	w.create(w.bob.cookie, w.team, presenceBoard)
	bobs := w.watch(w.bob.cookie, w.team, presenceBoard)
	first := w.watch(w.alice.cookie, w.team, presenceBoard)
	bobs.expectEvent(live.TypeJoin, w.alice.id)
	second := w.watch(w.alice.cookie, w.team, presenceBoard)

	_ = first.body.Close()
	if code, _ := w.cursor(w.alice.cookie, w.team, presenceBoard, at(1, 1)); code != http.StatusNoContent {
		t.Fatalf("a cursor from the second tab = %d", code)
	}
	bobs.expectEvent(whiteboard.EventCursor, w.alice.id)
	_ = second.body.Close()
	bobs.expectEvent(live.TypeLeave, w.alice.id)
	if code, _ := w.cursor(w.alice.cookie, w.team, presenceBoard, at(2, 2)); code != http.StatusNoContent {
		t.Fatalf("a late cursor = %d, want it ignored with 204", code)
	}
	w.draw(w.bob.cookie, w.team, presenceBoard, "a")
	bobs.expectOps()
}

func TestAPersonWithNoOpenStreamHasNoPointerOnTheBoard(t *testing.T) {
	w := newWBStack(t)
	w.create(w.bob.cookie, w.team, presenceBoard)
	bobs := w.watch(w.bob.cookie, w.team, presenceBoard)
	if code, _ := w.cursor(w.alice.cookie, w.team, presenceBoard, at(1, 1)); code != http.StatusNoContent {
		t.Fatalf("a cursor with no stream = %d", code)
	}
	w.draw(w.bob.cookie, w.team, presenceBoard, "a")
	bobs.expectOps()
}

func TestAPersonWhoLosesTheSpaceGetsNothingMoreAndLeavesForTheOthers(t *testing.T) {
	w := newWBStack(t)
	w.create(w.bob.cookie, w.team, presenceBoard)
	bobs := w.watch(w.bob.cookie, w.team, presenceBoard)
	alices := w.watch(w.alice.cookie, w.team, presenceBoard)
	bobs.expectEvent(live.TypeJoin, w.alice.id)

	w.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, w.team, w.bob.id)
	if code, _ := w.cursor(w.alice.cookie, w.team, presenceBoard, at(7, 7)); code != http.StatusNoContent {
		t.Fatalf("cursor = %d", code)
	}
	bobs.endedWithoutData()
	alices.expectEvent(live.TypeLeave, w.bob.id)
	if code, _ := w.cursor(w.bob.cookie, w.team, presenceBoard, at(8, 8)); code != http.StatusNotFound {
		t.Fatalf("the removed person's cursor = %d, want 404", code)
	}
	w.draw(w.alice.cookie, w.team, presenceBoard, "a")
	alices.expectOps()
}

func TestRemovingAMemberThroughTheAPIEndsTheirStreamAndLeavesForTheOthers(t *testing.T) {
	w := newWBStack(t)
	w.create(w.bob.cookie, w.team, presenceBoard)
	bobs := w.watch(w.bob.cookie, w.team, presenceBoard)
	alices := w.watch(w.alice.cookie, w.team, presenceBoard)
	bobs.expectEvent(live.TypeJoin, w.alice.id)
	if code, body := w.browser(w.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/members/%d", w.one, w.team, w.bob.id), nil); code != http.StatusNoContent {
		t.Fatalf("remove = %d %v", code, body)
	}
	bobs.endedWithoutData()
	alices.expectEvent(live.TypeLeave, w.bob.id)
}

func TestTheListAMemberGetsOnConnectNamesOnlyThePeopleHere(t *testing.T) {
	w := newWBStack(t)
	w.create(w.bob.cookie, w.team, presenceBoard)
	w.watch(w.bob.cookie, w.team, presenceBoard)
	s := w.connectTo(w.alice.cookie, w.base+w.route(w.team, presenceBoard, "/live"))
	ev := s.next()
	_, data := s.decode(ev)
	members, _ := data["members"].([]any)
	if ev.Type != live.TypePresence || len(members) != 2 {
		t.Fatalf("list = %s %v", ev.Type, data)
	}
	for _, m := range members {
		m := m.(map[string]any)
		if len(m) != 3 || m["name"] == "" || !slices.Contains([]string{"amber", "blue", "green", "pink", "teal", "violet"}, m["color"].(string)) {
			t.Fatalf("member %v carries more or less than a person, a name and a colour role", m)
		}
	}
}

func (w *wbStack) rawCursor(cookie string, space int64, path, body string) int {
	w.t.Helper()
	r := httptest.NewRequest(http.MethodPost, w.route(space, path, "/cursor"), strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	sameOrigin(cookie)(r)
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	return rec.Code
}

func TestACursorWithAnythingAfterTheJSONValueIsRefusedAndSentToNoOne(t *testing.T) {
	w := newWBStack(t)
	w.create(w.bob.cookie, w.team, presenceBoard)
	bobs := w.watch(w.bob.cookie, w.team, presenceBoard)
	w.watch(w.alice.cookie, w.team, presenceBoard)
	bobs.expectEvent(live.TypeJoin, w.alice.id)
	for name, body := range map[string]string{
		"a second value":    `{"x":1,"y":2} null`,
		"a second object":   `{"x":1,"y":2}{"x":3,"y":4}`,
		"text after":        `{"x":1,"y":2} nope`,
		"a trailing number": `{"x":1,"y":2}1`,
	} {
		if code := w.rawCursor(w.alice.cookie, w.team, presenceBoard, body); code != http.StatusBadRequest {
			t.Errorf("%s: cursor = %d, want 400", name, code)
		}
	}
	if code := w.rawCursor(w.alice.cookie, w.team, presenceBoard, "{\"x\":1,\"y\":2}\n"); code != http.StatusNoContent {
		t.Fatalf("a value followed by a newline = %d, want 204", code)
	}
	if data := bobs.expectEvent(whiteboard.EventCursor, w.alice.id); data["x"] != float64(1) {
		t.Fatalf("the refused bodies reached the board: %v", data)
	}
	w.draw(w.alice.cookie, w.team, presenceBoard, "a")
	bobs.expectOps()
}

func TestACursorBodyOverTheCapIsRefusedEvenWhenItIsValidJSON(t *testing.T) {
	w := newWBStack(t)
	w.create(w.bob.cookie, w.team, presenceBoard)
	bobs := w.watch(w.bob.cookie, w.team, presenceBoard)
	w.watch(w.alice.cookie, w.team, presenceBoard)
	bobs.expectEvent(live.TypeJoin, w.alice.id)
	padded := `{"x":1,` + strings.Repeat(" ", 200) + `"y":2}`
	if len(padded) <= 128 || !json.Valid([]byte(padded)) {
		t.Fatalf("the test body must be valid JSON over 128 bytes")
	}
	if code := w.rawCursor(w.alice.cookie, w.team, presenceBoard, padded); code != http.StatusBadRequest {
		t.Fatalf("a %d byte body = %d, want 400", len(padded), code)
	}
	w.draw(w.alice.cookie, w.team, presenceBoard, "a")
	bobs.expectOps()
}
