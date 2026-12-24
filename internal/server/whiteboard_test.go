package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/live"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/search"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/whiteboard"
	"taskto.ai/taskto/internal/whiteboard/scene"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

const (
	emptyBoard  = `{"version":1,"shapes":[]}`
	replacement = `{"version":1,"shapes":[{"id":"restored","type":"ellipse","color":"teal"}]}`
)

type wbStack struct {
	*liveStack
	svc *whiteboard.Service

	mu     sync.Mutex
	timers []*wbTimer
	now    time.Time
	hold   func(path string)
	after  func(path string)
	saved  func(path string)
}

type wbTimer struct {
	f       func()
	stopped bool
}

func newWBStack(t *testing.T, extra ...func(*liveStack, *Options)) *wbStack {
	t.Helper()
	w := &wbStack{now: time.Unix(1_800_000_000, 0)}
	w.liveStack = newLiveStackWith(t, func(l *liveStack, o *Options) {
		o.Whiteboard = whiteboard.Options{
			After: func(_ time.Duration, f func()) func() {
				timer := &wbTimer{f: f}
				w.mu.Lock()
				w.timers = append(w.timers, timer)
				w.mu.Unlock()
				return func() {
					w.mu.Lock()
					timer.stopped = true
					w.mu.Unlock()
				}
			},
			Now: func() time.Time {
				w.mu.Lock()
				defer w.mu.Unlock()
				return w.now
			},
			AfterRead: func(path string) {
				w.mu.Lock()
				after := w.after
				w.after = nil
				w.mu.Unlock()
				if after != nil {
					after(path)
				}
			},
			AfterSnapshotPut: func(path string) {
				w.mu.Lock()
				saved := w.saved
				w.saved = nil
				w.mu.Unlock()
				if saved != nil {
					saved(path)
				}
			},
			BeforeApply: func(path string) {
				w.mu.Lock()
				hold := w.hold
				w.mu.Unlock()
				if hold != nil {
					hold(path)
				}
			},
		}
		o.WhiteboardsReady = func(s *whiteboard.Service) { w.svc = s }
		for _, f := range extra {
			f(l, o)
		}
	})
	return w
}

func (w *wbStack) save() {
	w.t.Helper()
	w.mu.Lock()
	var due []*wbTimer
	for _, timer := range w.timers {
		if !timer.stopped {
			timer.stopped = true
			due = append(due, timer)
		}
	}
	w.mu.Unlock()
	if len(due) == 0 {
		w.t.Fatal("no save was scheduled")
	}
	for _, timer := range due {
		timer.f()
	}
}

func (w *wbStack) saves() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, timer := range w.timers {
		if !timer.stopped {
			n++
		}
	}
	return n
}

func (w *wbStack) route(space int64, path, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/spaces/%d/whiteboards/%s%s", w.one, space, path, tail)
}

func (w *wbStack) doc(space int64, path string) string {
	return fmt.Sprintf("/api/workspaces/%d/spaces/%d/docs/%s", w.one, space, path)
}

func (w *wbStack) put(cookie string, space int64, path, content, base string) (int, map[string]any) {
	w.t.Helper()
	return w.browser(cookie, http.MethodPut, w.doc(space, path), map[string]any{
		"content_base64": base64.StdEncoding.EncodeToString([]byte(content)), "base_version": base,
	})
}

func (w *wbStack) create(cookie string, space int64, path string) string {
	w.t.Helper()
	code, body := w.put(cookie, space, path, emptyBoard, "")
	if code != http.StatusCreated {
		w.t.Fatalf("create %s = %d %v", path, code, body)
	}
	return body["doc"].(map[string]any)["version"].(string)
}

func (w *wbStack) content(cookie string, space int64, path string) scene.Scene {
	w.t.Helper()
	rec := w.stack.request(http.MethodGet, w.doc(space, path), nil, sameOrigin(cookie))
	var doc struct {
		ContentBase64 string `json:"content_base64"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil || rec.Code != http.StatusOK {
		w.t.Fatalf("read %s = %d %s", path, rec.Code, rec.Body)
	}
	raw, err := base64.StdEncoding.DecodeString(doc.ContentBase64)
	if err != nil {
		w.t.Fatal(err)
	}
	b, err := scene.Parse(raw)
	if err != nil {
		w.t.Fatalf("the saved file is not a whiteboard: %v", err)
	}
	return b
}

func addOp(id string) map[string]any {
	return map[string]any{"op": "add", "element": map[string]any{
		"id": id, "type": "rectangle", "index": "a1", "x": 0, "y": 0, "width": 10, "height": 10}}
}

func (w *wbStack) ops(cookie string, space int64, path string, ops ...map[string]any) (int, map[string]any) {
	w.t.Helper()
	return w.browser(cookie, http.MethodPost, w.route(space, path, "/ops"), map[string]any{"format": scene.Version, "ops": ops})
}

func (w *wbStack) draw(cookie string, space int64, path string, ids ...string) {
	w.t.Helper()
	for _, id := range ids {
		if code, body := w.ops(cookie, space, path, addOp(id)); code != http.StatusOK {
			w.t.Fatalf("add %s = %d %v", id, code, body)
		}
	}
}

func (w *wbStack) snapshot(cookie string, space int64, path string) (int, map[string]any) {
	w.t.Helper()
	return w.browser(cookie, http.MethodGet, w.route(space, path, "?format=2"), nil)
}

func shapeIDs(body map[string]any) string {
	var out []string
	list, _ := body["elements"].([]any)
	for _, s := range list {
		out = append(out, s.(map[string]any)["id"].(string))
	}
	return strings.Join(out, ",")
}

func wbIDs(b scene.Scene) string {
	return rawIDs(b.Raw())
}

func rawIDs(elements []json.RawMessage) string {
	var out []string
	for _, raw := range elements {
		var e struct{ ID string }
		_ = json.Unmarshal(raw, &e)
		out = append(out, e.ID)
	}
	return strings.Join(out, ",")
}

func (w *wbStack) count(q string, args ...any) int64 {
	w.t.Helper()
	return w.scalar(q, args...)
}

func (w *wbStack) addViewer(space int64, who person) {
	w.t.Helper()
	if code, body := w.browser(w.alice.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/spaces/%d/members", w.one, space),
		map[string]any{"user_id": who.id, "role": "viewer"}); code != http.StatusNoContent {
		w.t.Fatalf("add a viewer = %d %v", code, body)
	}
}

func (w *wbStack) watch(cookie string, space int64, path string) *liveStream {
	w.t.Helper()
	s := w.connectTo(cookie, w.base+w.route(space, path, "/live"))
	if ev := s.next(); ev.Type != live.TypePresence {
		w.t.Fatalf("the event after ready was %+v, want the presence list", ev)
	}
	return s
}

func (s *liveStream) nextOps() (string, map[string]any) {
	s.t.Helper()
	ev := s.next()
	for ev.Type == live.TypeJoin || ev.Type == live.TypeLeave || ev.Type == live.TypePresence {
		ev = s.next()
	}
	var data map[string]any
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		s.t.Fatalf("event %+v: %v", ev, err)
	}
	return ev.Type, data
}

func TestEveryWhiteboardRouteChecksTheCallersAccess(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.create(w.alice.cookie, w.alice.private, path)
	w.addViewer(w.secret, w.bob)
	w.create(w.carol.cookie, w.secret, path)

	type call struct {
		who    string
		cookie string
		space  int64
		get    int
		live   int
		post   int
	}
	for _, c := range []call{
		{"no login", "", w.team, 401, 401, 401},
		{"an editor", w.bob.cookie, w.team, 200, 200, 200},
		{"the space's owner", w.alice.cookie, w.team, 200, 200, 200},
		{"a member of other spaces only", w.carol.cookie, w.team, 404, 404, 404},
		{"a viewer", w.bob.cookie, w.secret, 200, 200, 403},
		{"somebody's private space", w.bob.cookie, w.alice.private, 404, 404, 404},
		{"an admin who is not in the space", w.alice.cookie, w.secret, 404, 404, 404},
	} {
		if code, _ := w.snapshot(c.cookie, c.space, path); code != c.get {
			t.Errorf("%s: GET = %d, want %d", c.who, code, c.get)
		}
		if got := w.status(c.cookie, w.base+w.route(c.space, path, "/live")); got != c.live {
			t.Errorf("%s: live = %d, want %d", c.who, got, c.live)
		}
		if code, _ := w.ops(c.cookie, c.space, path, addOp("mine")); code != c.post {
			t.Errorf("%s: POST ops = %d, want %d", c.who, code, c.post)
		}
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops WHERE board_id IN (SELECT id FROM whiteboards WHERE space_id = ?)`, w.secret); got != 0 {
		t.Errorf("a refused post left %d ops in the log", got)
	}
	if code, body := w.ops(w.bob.cookie, w.team, "plan.md"); code != http.StatusNotFound {
		t.Errorf("ops on a path that is not a whiteboard = %d %v", code, body)
	}
	if code, body := w.snapshot(w.bob.cookie, w.team, "plan.md"); code != http.StatusBadRequest {
		t.Errorf("a snapshot of a path that is not a whiteboard = %d %v", code, body)
	}
	if code, _ := w.snapshot(w.bob.cookie, w.team, "missing.whiteboard.json"); code != http.StatusNotFound {
		t.Errorf("a snapshot of a missing board = %d", code)
	}
}

func TestEditorsSeeEachOthersShapesWithinTheSameSecond(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	bobs := w.watch(w.bob.cookie, w.team, path)
	alices := w.watch(w.alice.cookie, w.team, path)

	w.draw(w.bob.cookie, w.team, path, "a")
	if code, _ := w.ops(w.alice.cookie, w.team, path, map[string]any{"op": "update", "id": "a", "set": map[string]any{"x": 40}}); code != http.StatusOK {
		t.Fatal("alice's update was refused")
	}
	for name, s := range map[string]*liveStream{"bob": bobs, "alice": alices} {
		typ, first := s.nextOps()
		_, second := s.nextOps()
		if typ != whiteboard.EventOps || first["seq"] != float64(1) || second["seq"] != float64(2) {
			t.Errorf("%s saw %v then %v", name, first, second)
		}
	}
	code, snap := w.snapshot(w.alice.cookie, w.team, path)
	shapesList, _ := snap["elements"].([]any)
	if code != http.StatusOK || snap["seq"] != float64(2) || len(shapesList) != 1 || shapesList[0].(map[string]any)["x"] != float64(40) {
		t.Fatalf("snapshot = %d %v", code, snap)
	}
}

func TestTwoWritersAtOnceGetOneOrderEverybodyAgreesOn(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	watcher := w.watch(w.alice.cookie, w.team, path)
	var wg sync.WaitGroup
	for _, who := range []person{w.bob, w.alice} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 20 {
				code, body := w.ops(who.cookie, w.team, path, addOp(fmt.Sprintf("u%d-%d", who.id, i)))
				if code != http.StatusOK {
					t.Errorf("post = %d %v", code, body)
				}
			}
		}()
	}
	wg.Wait()
	var replay strings.Builder
	for want := 1; want <= 40; want++ {
		_, data := watcher.nextOps()
		if data["seq"] != float64(want) {
			t.Fatalf("event %d carried seq %v", want, data["seq"])
		}
		for _, op := range data["ops"].([]any) {
			replay.WriteString(op.(map[string]any)["element"].(map[string]any)["id"].(string) + ",")
		}
	}
	_, snap := w.snapshot(w.bob.cookie, w.team, path)
	got := strings.Split(strings.TrimSuffix(replay.String(), ","), ",")
	slices.Sort(got)
	if got := strings.Join(got, ","); got != shapeIDs(snap) {
		t.Fatalf("replaying the events gives %s, the snapshot has %s", got, shapeIDs(snap))
	}
}

func TestASnapshotIsACommitOfTheLastEditorAndTheLogGoesWithIt(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.alice.cookie, w.team, path, "a")
	w.draw(w.bob.cookie, w.team, path, "b")
	if got := w.content(w.bob.cookie, w.team, path); len(got.Elements) != 0 {
		t.Fatalf("the document changed before the save: %+v", got)
	}
	w.save()
	if got := w.content(w.bob.cookie, w.team, path); len(got.Elements) != 2 {
		t.Fatalf("the saved document has %+v", got.Elements)
	}
	code, history := w.browser(w.bob.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces/%d/history/%s", w.one, w.team, path), nil)
	commits, _ := history["commits"].([]any)
	if code != http.StatusOK || len(commits) != 2 {
		t.Fatalf("history = %d %v: want the creation and one snapshot", code, history)
	}
	last := commits[0].(map[string]any)
	if last["message"] != whiteboard.SnapshotNote || last["author"].(map[string]any)["name"] != "Bob" {
		t.Fatalf("the snapshot commit is %v", last)
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d ops are still logged after the save", got)
	}
	w.draw(w.bob.cookie, w.team, path, "c")
	if _, snap := w.snapshot(w.bob.cookie, w.team, path); snap["seq"] != float64(3) || shapeIDs(snap) != "a,b,c" {
		t.Fatalf("after the save the board continues: %v", snap)
	}
	if got := w.saves(); got != 1 {
		t.Fatalf("%d saves are scheduled, want 1 for the new edits", got)
	}
}

func TestACrashLosesNothingAndTheLogIsSavedAfterIt(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a", "b")

	restarted := whiteboard.New(w.sqlDB, w.kb, w.hub, w.checker, whiteboard.Options{})
	sp, err := w.checker.Check(context.Background(), w.bob.id, w.team)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := restarted.Snapshot(context.Background(), sp, path)
	if err != nil || len(snap.Elements) != 2 || snap.Seq != 2 {
		t.Fatalf("after a restart: %+v, %v", snap, err)
	}
	if got := w.content(w.bob.cookie, w.team, path); len(got.Elements) != 0 {
		t.Fatal("the document had the shapes before any save")
	}
	restarted.Close(context.Background())
	if got := w.content(w.bob.cookie, w.team, path); len(got.Elements) != 2 {
		t.Fatalf("the shutdown save wrote %+v", got.Elements)
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d ops are still logged", got)
	}
}

func TestAChangeOfTheDocumentWhileTheLogWaitsReplacesTheBoardAtOnceAndAfterARestart(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	base := w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a")
	if code, body := w.put(w.bob.cookie, w.team, path, replacement, base); code != http.StatusOK {
		t.Fatalf("external write = %d %v", code, body)
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d ops of the replaced board are still logged", got)
	}
	restarted := whiteboard.New(w.sqlDB, w.kb, w.hub, w.checker, whiteboard.Options{})
	sp, _ := w.checker.Check(context.Background(), w.bob.id, w.team)
	snap, err := restarted.Snapshot(context.Background(), sp, path)
	if err != nil || len(snap.Elements) != 1 || rawIDs(snap.Elements) != "restored" || snap.Seq != 2 || snap.Discarded != 1 {
		t.Fatalf("snapshot %+v, %v: the log must not be laid over a document it was not made on, and the loss is told", snap, err)
	}
}

func TestAnExternalWriteWinsAtOnceAndTheClientsAreToldWhatWasNotKept(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	base := w.create(w.bob.cookie, w.team, path)
	stream := w.watch(w.alice.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a", "b")
	stream.nextOps()
	stream.nextOps()
	if code, body := w.put(w.bob.cookie, w.team, path, replacement, base); code != http.StatusOK {
		t.Fatalf("external write = %d %v", code, body)
	}
	if typ, data := stream.nextOps(); typ != whiteboard.EventReplaced || data["discarded"] != float64(2) || data["seq"] != float64(3) {
		t.Fatalf("the stream was told %s %v, want the replacement with the 2 batches that were not kept", typ, data)
	}
	code, snap := w.snapshot(w.alice.cookie, w.team, path)
	if code != http.StatusOK || shapeIDs(snap) != "restored" || snap["discarded"] != float64(2) || snap["seq"] != float64(3) {
		t.Fatalf("a client that reconnects reads %d %v", code, snap)
	}
	w.save()
	if got := w.content(w.bob.cookie, w.team, path); len(got.Elements) != 1 || wbIDs(got) != "restored" {
		t.Fatalf("the save overwrote the external write: %+v", got)
	}
	w.draw(w.bob.cookie, w.team, path, "c")
	if typ, data := stream.nextOps(); typ != whiteboard.EventOps || data["seq"] != float64(4) {
		t.Fatalf("the stream carries on from the replacement with %s %v", typ, data)
	}
	if _, snap := w.snapshot(w.bob.cookie, w.team, path); shapeIDs(snap) != "restored,c" || snap["discarded"] != float64(0) {
		t.Fatalf("after the replacement the board continues: %v", snap)
	}
}

func TestReplacingABoardNobodyHasEditedStillReachesReadersAndStreams(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	base := w.create(w.bob.cookie, w.team, path)
	stream := w.watch(w.alice.cookie, w.team, path)
	if code, snap := w.snapshot(w.bob.cookie, w.team, path); code != http.StatusOK || shapeIDs(snap) != "" {
		t.Fatalf("snapshot %d %v", code, snap)
	}
	if code, body := w.put(w.bob.cookie, w.team, path, replacement, base); code != http.StatusOK {
		t.Fatalf("replace = %d %v", code, body)
	}
	if typ, data := stream.nextOps(); typ != whiteboard.EventReplaced || data["discarded"] != float64(0) {
		t.Fatalf("the stream was told %s %v", typ, data)
	}
	if _, snap := w.snapshot(w.bob.cookie, w.team, path); shapeIDs(snap) != "restored" {
		t.Fatalf("a read after the replacement gets %v", snap)
	}
	w.draw(w.bob.cookie, w.team, path, "c")
	if typ, data := stream.nextOps(); typ != whiteboard.EventOps || data["seq"] != float64(2) {
		t.Fatalf("the stream carries on from the replacement with %s %v", typ, data)
	}
}

func TestABoardRecreatedWithTheSameBytesStartsEmpty(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	base := w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "old")
	if code, body := w.browser(w.bob.cookie, http.MethodDelete, w.doc(w.team, path)+"?base_version="+base, nil); code != http.StatusOK && code != http.StatusNoContent {
		t.Fatalf("delete = %d %v", code, body)
	}
	if got := w.create(w.bob.cookie, w.team, path); got != base {
		t.Fatalf("the recreated file has version %s, not the same bytes as %s", got, base)
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d ops of the deleted board are still logged", got)
	}
	restarted := whiteboard.New(w.sqlDB, w.kb, w.hub, w.checker, whiteboard.Options{})
	sp, _ := w.checker.Check(context.Background(), w.bob.id, w.team)
	for name, read := range map[string]func() (int, string){
		"the running server": func() (int, string) {
			code, snap := w.snapshot(w.bob.cookie, w.team, path)
			return code, shapeIDs(snap)
		},
		"after a restart": func() (int, string) {
			snap, err := restarted.Snapshot(context.Background(), sp, path)
			if err != nil {
				return 500, err.Error()
			}
			return 200, rawIDs(snap.Elements)
		},
	} {
		if code, ids := read(); code != http.StatusOK || ids != "" {
			t.Errorf("%s: the recreated board reads %d %q, want it empty", name, code, ids)
		}
	}
	w.save()
	if got := w.content(w.bob.cookie, w.team, path); len(got.Elements) != 0 {
		t.Fatalf("the old board's edits were saved over the new file: %+v", got)
	}
}

func TestADeletedDocumentEndsItsStreamsAndRefusesFurtherOps(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	base := w.create(w.bob.cookie, w.team, path)
	stream := w.watch(w.alice.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a")
	stream.nextOps()
	if code, body := w.browser(w.bob.cookie, http.MethodDelete, w.doc(w.team, path)+"?base_version="+base, nil); code != http.StatusOK && code != http.StatusNoContent {
		t.Fatalf("delete = %d %v", code, body)
	}
	stream.endedWithoutData()
	if code, _ := w.ops(w.bob.cookie, w.team, path, addOp("late")); code != http.StatusNotFound {
		t.Fatalf("an op on a deleted board = %d, want 404", code)
	}
	if code, _ := w.snapshot(w.bob.cookie, w.team, path); code != http.StatusNotFound {
		t.Fatalf("a snapshot of a deleted board = %d, want 404", code)
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d ops of the deleted board remain", got)
	}
}

func TestOnlyAWhiteboardIsEverWrittenAtAWhiteboardPath(t *testing.T) {
	w := newWBStack(t)
	for name, content := range map[string]string{
		"not JSON":       "hello",
		"a wrong shape":  `{"version":1,"shapes":[{"id":"a","type":"star","color":"blue"}]}`,
		"a literal hue":  `{"version":1,"shapes":[{"id":"a","type":"rect","color":"#fff"}]}`,
		"an unknown key": `{"version":1,"shapes":[],"extra":true}`,
		"trailing bytes": emptyBoard + "x",
	} {
		code, body := w.put(w.bob.cookie, w.team, "bad.whiteboard.json", content, "")
		if code != http.StatusBadRequest || body["code"] != "whiteboard_invalid" {
			t.Errorf("%s through the documents route = %d %v", name, code, body)
		}
		if code, got := w.raw(w.bob.cookie, "bad.whiteboard.json", content); code != http.StatusBadRequest || !strings.Contains(got, "whiteboard_invalid") {
			t.Errorf("%s as raw bytes = %d %s", name, code, got)
		}
	}
	if code, _ := w.browser(w.bob.cookie, http.MethodGet, w.doc(w.team, "bad.whiteboard.json"), nil); code != http.StatusNotFound {
		t.Fatalf("a refused write left a document (%d)", code)
	}
	big := `{"version":1,"shapes":[],"pad":"` + strings.Repeat("x", scene.MaxFileBytes) + `"}`
	if code, body := w.put(w.bob.cookie, w.team, "big.whiteboard.json", big, ""); code == http.StatusCreated {
		t.Fatalf("a board over the size limit was stored: %v", body)
	}
	if code, body := w.browser(w.bob.cookie, http.MethodPut, w.doc(w.team, "plain.json"), map[string]any{
		"content_base64": base64.StdEncoding.EncodeToString([]byte("[1]")),
	}); code != http.StatusCreated {
		t.Fatalf("other JSON files are unaffected: %d %v", code, body)
	}
}

func TestAFileMovedOntoAWhiteboardNameIsRefusedWhenOpened(t *testing.T) {
	w := newWBStack(t)
	if code, body := w.browser(w.bob.cookie, http.MethodPut, w.doc(w.team, "notes.md"), map[string]any{"content": "# not a board"}); code != http.StatusCreated {
		t.Fatalf("create = %d %v", code, body)
	}
	if code, body := w.browser(w.bob.cookie, http.MethodPatch, w.doc(w.team, "notes.md"), map[string]any{"to": "now.whiteboard.json"}); code != http.StatusOK {
		t.Fatalf("move = %d %v", code, body)
	}
	if code, body := w.snapshot(w.bob.cookie, w.team, "now.whiteboard.json"); code != http.StatusBadRequest || body["code"] != "whiteboard_invalid" {
		t.Fatalf("opening it = %d %v", code, body)
	}
	if got := w.count(`SELECT count(*) FROM whiteboards`); got != 0 {
		t.Fatalf("a refused open created %d board rows", got)
	}
}

func TestAWriterRemovedWhileItsRequestWaitsWritesNothing(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	for name, lose := range map[string]struct {
		want   int
		change func()
	}{
		"removed from the space": {http.StatusNotFound, func() {
			if code, body := w.browser(w.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/members/%d", w.one, w.team, w.bob.id), nil); code != http.StatusNoContent {
				t.Fatalf("remove = %d %v", code, body)
			}
		}},
		"made a viewer": {http.StatusForbidden, func() {
			w.exec(`UPDATE space_members SET role = 'viewer' WHERE space_id = ? AND user_id = ?`, w.team, w.bob.id)
		}},
	} {
		reached, release := make(chan struct{}), make(chan struct{})
		var releaseOnce sync.Once
		let := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(let)
		w.mu.Lock()
		w.hold = func(string) {
			w.mu.Lock()
			w.hold = nil
			w.mu.Unlock()
			close(reached)
			<-release
		}
		w.mu.Unlock()
		result := make(chan int, 1)
		go func() {
			code, _ := w.ops(w.bob.cookie, w.team, path, addOp("late-"+strings.ReplaceAll(name, " ", "-")))
			result <- code
		}()
		var early int
		select {
		case <-reached:
			lose.change()
			let()
		case early = <-result:
			t.Fatalf("%s: the write answered %d before it reached its transaction", name, early)
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the write never reached its transaction", name)
		}
		if code := <-result; code != lose.want {
			t.Errorf("%s: the waiting write = %d, want %d", name, code, lose.want)
		}
		w.exec(`INSERT OR REPLACE INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.team, w.bob.id)
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d ops of a writer who lost access were logged", got)
	}
	if w.saves() != 0 {
		t.Fatal("a save was scheduled for work that was refused")
	}
}

func TestAStreamEndsWhenItsBoardIsNoLongerThere(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	stream := w.watch(w.alice.cookie, w.team, path)
	w.exec(`DELETE FROM whiteboards`)
	w.tick(0)
	stream.endedWithoutData()
}

func TestOnePersonFloodingDoesNotStopOthersAndTheLimitPasses(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	for i := range 120 {
		if code, body := w.ops(w.bob.cookie, w.team, path, addOp(fmt.Sprint("s", i))); code != http.StatusOK {
			t.Fatalf("batch %d = %d %v", i, code, body)
		}
	}
	code, body := w.ops(w.bob.cookie, w.team, path, addOp("extra"))
	if code != http.StatusTooManyRequests || body["code"] != "whiteboard_rate_limited" {
		t.Fatalf("the 121st batch = %d %v", code, body)
	}
	if code, _ := w.ops(w.alice.cookie, w.team, path, addOp("hers")); code != http.StatusOK {
		t.Fatalf("another person was refused too: %d", code)
	}
	w.mu.Lock()
	w.now = w.now.Add(11 * time.Second)
	w.mu.Unlock()
	if code, _ := w.ops(w.bob.cookie, w.team, path, addOp("later")); code != http.StatusOK {
		t.Fatalf("after the window = %d", code)
	}
}

func TestAnInvalidBatchChangesNothingAndStaysSilent(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	stream := w.watch(w.alice.cookie, w.team, path)
	code, body := w.ops(w.bob.cookie, w.team, path, addOp("ok"), map[string]any{"op": "add", "element": map[string]any{"id": "bad", "type": "image", "x": 0, "y": 0, "width": 1, "height": 1}})
	if code != http.StatusBadRequest || body["code"] != "whiteboard_invalid" {
		t.Fatalf("a bad batch = %d %v", code, body)
	}
	if code, _ := w.browser(w.bob.cookie, http.MethodPost, w.route(w.team, path, "/ops"), map[string]any{"format": scene.Version, "ops": []any{}, "extra": 1}); code != http.StatusBadRequest {
		t.Fatalf("an unknown field = %d", code)
	}
	if code, _ := w.browser(w.bob.cookie, http.MethodPost, w.route(w.team, path, "/ops"), map[string]any{"format": scene.Version, "ops": make([]any, scene.MaxOps+1)}); code != http.StatusBadRequest {
		t.Fatalf("a batch of too many operations = %d", code)
	}
	if _, snap := w.snapshot(w.bob.cookie, w.team, path); snap["seq"] != float64(0) || shapeIDs(snap) != "" {
		t.Fatalf("the board changed: %v", snap)
	}
	w.draw(w.bob.cookie, w.team, path, "fine")
	if _, data := stream.nextOps(); data["seq"] != float64(1) {
		t.Fatalf("the first event the stream got was %v: a refused batch must not be announced", data)
	}
}

func TestTheShutdownSaveWritesWhatWasNotSavedYet(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a")
	w.svc.Close(context.Background())
	if got := w.content(w.bob.cookie, w.team, path); len(got.Elements) != 1 {
		t.Fatalf("the document has %+v", got.Elements)
	}
	w.svc.Close(context.Background())
	code, history := w.browser(w.bob.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces/%d/history/%s", w.one, w.team, path), nil)
	if commits, _ := history["commits"].([]any); code != http.StatusOK || len(commits) != 2 {
		t.Fatalf("a second shutdown save made a commit: %v", history)
	}
}

func TestRemovingASpaceTakesItsBoardsWithIt(t *testing.T) {
	w := newWBStack(t)
	w.create(w.bob.cookie, w.team, "plan.whiteboard.json")
	w.draw(w.bob.cookie, w.team, "plan.whiteboard.json", "a")
	w.kb.SetSpaceCheck(access.SpaceRowCheck(w.sqlDB))
	w.exec(`DELETE FROM spaces WHERE id = ?`, w.team)
	if got := w.count(`SELECT count(*) FROM whiteboards`) + w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d rows of the removed space remain", got)
	}
	w.save()
	if w.saves() != 0 {
		t.Fatal("the save of a removed space was scheduled again")
	}
	if _, err := w.checker.Check(context.Background(), w.bob.id, w.team); err == nil || !strings.Contains(err.Error(), access.ErrNotFound.Error()) {
		t.Fatalf("the space is still there: %v", err)
	}
}

func (w *wbStack) raw(cookie, path, content string) (int, string) {
	w.t.Helper()
	req := httptest.NewRequest(http.MethodPut, w.doc(w.team, path), strings.NewReader(content))
	req.Header.Set("Content-Type", "application/octet-stream")
	sameOrigin(cookie)(req)
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func TestAWhiteboardIsCheckedAndKeptVersionedOnBothSidesOfTheStorageCutoff(t *testing.T) {
	for name, cutoff := range map[string]int64{"a cutoff below the board": 100, "the default cutoff": 0} {
		w := newWBStack(t, func(l *liveStack, o *Options) {
			key, err := serverkey.Load(o.BackupDataDir)
			if err != nil {
				t.Fatal(err)
			}
			l.kb = knowledge.New(o.BackupDataDir, knowledge.Options{LargeFileSize: cutoff})
			o.Search = search.New(l.sqlDB, l.kb, providers.NewStore(l.sqlDB, key), search.Options{})
		})
		board := `{"version":1,"shapes":[{"id":"a","type":"text","color":"blue","text":"` + strings.Repeat("t", 300) + `"}]}`
		if code, body := w.put(w.bob.cookie, w.team, "put.whiteboard.json", board, ""); code != http.StatusCreated || body["doc"].(map[string]any)["versioned"] != true {
			t.Errorf("%s: a valid board through the documents route = %d %v", name, code, body)
		}
		if code, got := w.raw(w.bob.cookie, "raw.whiteboard.json", board); code != http.StatusCreated || strings.Contains(got, `"versioned":false`) {
			t.Errorf("%s: a valid board as raw bytes = %d %s", name, code, got)
		}
		for _, path := range []string{"put.whiteboard.json", "raw.whiteboard.json"} {
			if code, snap := w.snapshot(w.bob.cookie, w.team, path); code != http.StatusOK || len(snap["elements"].([]any)) != 1 {
				t.Errorf("%s: opening %s = %d %v", name, path, code, snap)
			}
		}
		if code, got := w.raw(w.bob.cookie, "junk.whiteboard.json", strings.Repeat("x", 300)); code != http.StatusBadRequest || !strings.Contains(got, "whiteboard_invalid") {
			t.Errorf("%s: junk above the cutoff as raw bytes = %d %s", name, code, got)
		}
		over := `{"version":1,"shapes":[],"pad":"` + strings.Repeat("x", scene.MaxFileBytes) + `"}`
		if code, got := w.raw(w.bob.cookie, "over.whiteboard.json", over); code != http.StatusRequestEntityTooLarge || !strings.Contains(got, "whiteboard_limit") {
			t.Errorf("%s: a board over the limit as raw bytes = %d %.120s", name, code, got)
		}
	}
}

func TestAViewerIsRefusedBeforeItsBodyIsRead(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.addViewer(w.secret, w.bob)
	w.create(w.carol.cookie, w.secret, path)
	if code, body := w.browser(w.bob.cookie, http.MethodPost, w.route(w.secret, path, "/ops"), "this is not a batch"); code != http.StatusForbidden {
		t.Fatalf("a viewer's malformed batch = %d %v, want the refusal for the role before the body is looked at", code, body)
	}
	if code, body := w.browser(w.carol.cookie, http.MethodPost, w.route(w.secret, path, "/ops"), "this is not a batch"); code != http.StatusBadRequest {
		t.Fatalf("an editor's malformed batch = %d %v", code, body)
	}
}

func TestAStreamEndsWhenItsReaderLosesTheSpace(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	stream := w.watch(w.bob.cookie, w.team, path)
	w.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, w.team, w.bob.id)
	w.tick(0)
	stream.endedWithoutData()
}

func TestABatchTooLargeForOneEventIsKeptAndTellsTheStreamsToReadTheBoardAgain(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	stream := w.watch(w.alice.cookie, w.team, path)
	points := make([][2]int, 12_000)
	for i := range points {
		points[i] = [2]int{i, i}
	}
	drawing := map[string]any{"op": "add", "element": map[string]any{"id": "long", "type": "freedraw", "index": "a1",
		"x": 0, "y": 0, "width": 12_000, "height": 12_000, "points": points}}
	if code, body := w.ops(w.bob.cookie, w.team, path, drawing); code != http.StatusOK {
		t.Fatalf("a long drawing = %d %v", code, body)
	}
	if typ, data := stream.nextOps(); typ != whiteboard.EventReload || data["seq"] != float64(1) || len(data) != 1 {
		t.Fatalf("the stream got %s %.200v", typ, data)
	}
	if _, snap := w.snapshot(w.alice.cookie, w.team, path); shapeIDs(snap) != "long" || snap["seq"] != float64(1) {
		t.Fatalf("the board read again has %s", shapeIDs(snap))
	}
	refused := 0
	for i := range 20 {
		drawing["element"].(map[string]any)["id"] = fmt.Sprintf("long-%d", i)
		if code, _ := w.ops(w.bob.cookie, w.team, path, drawing); code == http.StatusTooManyRequests {
			refused++
		}
	}
	if refused == 0 {
		t.Fatal("large batches are not charged by their size")
	}
}

func TestADocumentReplacedWhileItsBoardLoadsIsNotServedFromTheOldBytes(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	base := w.create(w.bob.cookie, w.team, path)
	w.mu.Lock()
	w.after = func(string) {
		if code, body := w.put(w.bob.cookie, w.team, path, replacement, base); code != http.StatusOK {
			t.Errorf("replace = %d %v", code, body)
		}
	}
	w.mu.Unlock()
	if code, snap := w.snapshot(w.bob.cookie, w.team, path); code != http.StatusOK || shapeIDs(snap) != "restored" {
		t.Fatalf("a board that loaded the old bytes was served: %d %v", code, snap)
	}
	w.draw(w.bob.cookie, w.team, path, "c")
	if _, snap := w.snapshot(w.bob.cookie, w.team, path); shapeIDs(snap) != "restored,c" {
		t.Fatalf("the board carries on from the new document: %v", snap)
	}
}

func TestASnapshotSaveFinishedAfterAReplacementAndANewBatchLeavesTheNewBoardAlone(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a")
	sp, err := w.checker.Check(context.Background(), w.bob.id, w.team)
	if err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	w.saved = func(string) {
		cur, err := w.kb.Read(context.Background(), sp, path, "")
		if err != nil {
			t.Errorf("read the snapshot: %v", err)
			return
		}
		if code, body := w.put(w.bob.cookie, w.team, path, replacement, cur.Version); code != http.StatusOK {
			t.Errorf("external write = %d %v", code, body)
			return
		}
		w.draw(w.bob.cookie, w.team, path, "c")
	}
	w.mu.Unlock()
	w.save()
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 1 {
		t.Fatalf("%d ops are logged after the old save finished, want the 1 acknowledged on the new board", got)
	}
	restarted := whiteboard.New(w.sqlDB, w.kb, w.hub, w.checker, whiteboard.Options{})
	snap, err := restarted.Snapshot(context.Background(), sp, path)
	if err != nil || len(snap.Elements) != 2 || rawIDs(snap.Elements) != "restored,c" || snap.Seq != 3 || snap.Discarded != 0 {
		t.Fatalf("after a restart: %+v, %v: the batch acknowledged on the replacing document must be kept", snap, err)
	}
	if got := w.content(w.bob.cookie, w.team, path); len(got.Elements) != 1 || wbIDs(got) != "restored" {
		t.Fatalf("the external document did not win: %+v", got.Elements)
	}
}

func TestABatchWithBytesAfterItsJSONIsRefused(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	post := func(body string) int {
		w.t.Helper()
		req := httptest.NewRequest(http.MethodPost, w.route(w.team, path, "/ops"), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		sameOrigin(w.bob.cookie)(req)
		rec := httptest.NewRecorder()
		w.h.ServeHTTP(rec, req)
		return rec.Code
	}
	batch := `{"format":2,"ops":[{"op":"delete","id":"zz"}]}`
	padding := strings.Repeat(" ", scene.MaxElementBytes+64<<10)
	if code := post(batch + ` x`); code != http.StatusBadRequest {
		t.Errorf("a batch with trailing data = %d, want 400", code)
	}
	if code := post(batch + ` {}`); code != http.StatusBadRequest {
		t.Errorf("a batch with a second JSON value = %d, want 400", code)
	}
	if code := post(batch + ` {}` + padding); code != http.StatusRequestEntityTooLarge {
		t.Errorf("a body over the cap with an early trailing object = %d, want 413", code)
	}
	if code := post(batch + ` x` + padding); code != http.StatusRequestEntityTooLarge {
		t.Errorf("a body over the cap with early trailing junk = %d, want 413", code)
	}
	if code := post(`x` + padding); code != http.StatusRequestEntityTooLarge {
		t.Errorf("a body over the cap that is not JSON = %d, want 413", code)
	}
	if code := post(batch + padding); code != http.StatusRequestEntityTooLarge {
		t.Errorf("a batch over the cap in trailing whitespace = %d, want 413", code)
	}
	if code := post(padding); code != http.StatusRequestEntityTooLarge {
		t.Errorf("a body over the cap that is only whitespace = %d, want 413", code)
	}
	if code := post(batch + " "); code != http.StatusOK {
		t.Errorf("a batch with trailing whitespace = %d, want 200", code)
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 1 {
		t.Fatalf("%d ops are logged, want the accepted batch alone", got)
	}
}

func TestAnUpdateIsCheckedEvenForAShapeThatIsNotThere(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	stream := w.watch(w.alice.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a")
	for name, set := range map[string]map[string]any{
		"a null property":      {"x": nil},
		"a string on a number": {"x": "far"},
		"an unknown property":  {"nope": 1},
	} {
		for _, id := range []string{"ghost", "a"} {
			code, body := w.ops(w.bob.cookie, w.team, path, map[string]any{"op": "update", "id": id, "set": set})
			if code != http.StatusBadRequest || body["code"] != "whiteboard_invalid" {
				t.Errorf("%s on %s = %d %v", name, id, code, body)
			}
		}
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 1 {
		t.Fatalf("%d ops are logged, want the add alone", got)
	}
	w.draw(w.bob.cookie, w.team, path, "fine")
	if _, data := stream.nextOps(); data["seq"] != float64(1) {
		t.Fatalf("the add was not announced: %v", data)
	}
	if _, data := stream.nextOps(); data["seq"] != float64(2) {
		t.Fatalf("the stream's next event is %v: the refused updates must not be announced", data)
	}
}

func TestASaveThatDiesAfterItsCommitIsFinishedByTheNextSave(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a", "b")
	w.exec(`CREATE TRIGGER the_row_was_not_finished AFTER UPDATE ON whiteboards
		WHEN OLD.pending_version <> '' BEGIN SELECT RAISE(ABORT, 'boom'); END`)
	w.save()
	w.exec(`DROP TRIGGER the_row_was_not_finished`)
	if got := w.content(w.bob.cookie, w.team, path); len(got.Elements) != 2 {
		t.Fatalf("the commit the row never saw was not made: %+v", got.Elements)
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 2 {
		t.Fatalf("%d ops are still logged", got)
	}
	if got := w.count(`SELECT count(*) FROM whiteboards WHERE pending_version <> ''`); got != 1 {
		t.Fatalf("%d boards have a snapshot marked in flight", got)
	}
	w.save()
	if _, snap := w.snapshot(w.bob.cookie, w.team, path); snap["seq"] != float64(2) || shapeIDs(snap) != "a,b" || snap["discarded"] != float64(0) {
		t.Fatalf("the board after the recovery reads %v", snap)
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d ops are still logged after the recovery", got)
	}
	if got := w.count(`SELECT count(*) FROM whiteboards WHERE pending_version <> ''`); got != 0 {
		t.Fatal("the recovery left a snapshot marked in flight")
	}
	if w.saves() != 0 {
		t.Fatalf("%d saves are still scheduled", w.saves())
	}
}

func TestASaveThatDiesAfterItsCommitIsFinishedAfterARestart(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a", "b")
	w.exec(`CREATE TRIGGER the_row_was_not_finished AFTER UPDATE ON whiteboards
		WHEN OLD.pending_version <> '' BEGIN SELECT RAISE(ABORT, 'boom'); END`)
	w.save()
	w.exec(`DROP TRIGGER the_row_was_not_finished`)
	restarted := whiteboard.New(w.sqlDB, w.kb, w.hub, w.checker, whiteboard.Options{})
	sp, err := w.checker.Check(context.Background(), w.bob.id, w.team)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := restarted.Snapshot(context.Background(), sp, path)
	if err != nil || len(snap.Elements) != 2 || snap.Seq != 2 || snap.Discarded != 0 {
		t.Fatalf("the restarted board reads %+v, %v: its own commit must be recovered", snap, err)
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d ops are still logged after the restart", got)
	}
	if got := w.count(`SELECT count(*) FROM whiteboards WHERE pending_version <> ''`); got != 0 {
		t.Fatal("the restart left a snapshot marked in flight")
	}
	restarted.Close(context.Background())
	code, history := w.browser(w.bob.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces/%d/history/%s", w.one, w.team, path), nil)
	commits, _ := history["commits"].([]any)
	if code != http.StatusOK || len(commits) != 2 {
		t.Fatalf("history = %d %v: want the creation and the one snapshot, not another", code, history)
	}
}

func TestABoardThatComesBackWithALaterLogKeepsTheBatchesAfterTheSnapshot(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a", "b")
	w.exec(`CREATE TRIGGER the_row_was_not_finished AFTER UPDATE ON whiteboards
		WHEN OLD.pending_version <> '' BEGIN SELECT RAISE(ABORT, 'boom'); END`)
	w.save()
	w.exec(`DROP TRIGGER the_row_was_not_finished`)
	w.draw(w.bob.cookie, w.team, path, "c")
	restarted := whiteboard.New(w.sqlDB, w.kb, w.hub, w.checker, whiteboard.Options{})
	sp, err := w.checker.Check(context.Background(), w.bob.id, w.team)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := restarted.Snapshot(context.Background(), sp, path)
	if err != nil || snap.Seq != 3 || rawIDs(snap.Elements) != "a,b,c" {
		t.Fatalf("the restarted board reads %+v, %v: the batches after the snapshot must be replayed onto it", snap, err)
	}
	restarted.Close(context.Background())
	if got := w.content(w.bob.cookie, w.team, path); wbIDs(got) != "a,b,c" {
		t.Fatalf("the shutdown save wrote %s", wbIDs(got))
	}
	code, history := w.browser(w.bob.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces/%d/history/%s", w.one, w.team, path), nil)
	commits, _ := history["commits"].([]any)
	if code != http.StatusOK || len(commits) != 3 {
		t.Fatalf("history = %d %v: want the creation, the interrupted snapshot and the recovery", code, history)
	}
	if name := commits[0].(map[string]any)["author"].(map[string]any)["name"]; name != "Bob" {
		t.Fatalf("the recovery commit is by %v, want the last editor", name)
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d ops are still logged after the restart", got)
	}
	if got := w.count(`SELECT count(*) FROM whiteboards WHERE pending_version <> ''`); got != 0 {
		t.Fatal("the restart left a snapshot marked in flight")
	}
}

func TestTheNextSaveAdoptsTheSnapshotThatWasCommittedButNotFinished(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a", "b")
	w.exec(`CREATE TRIGGER the_row_was_not_finished AFTER UPDATE ON whiteboards
		WHEN OLD.pending_version <> '' BEGIN SELECT RAISE(ABORT, 'boom'); END`)
	w.save()
	w.exec(`DROP TRIGGER the_row_was_not_finished`)
	w.draw(w.bob.cookie, w.team, path, "c")
	w.save()
	if got := w.content(w.bob.cookie, w.team, path); wbIDs(got) != "a,b,c" {
		t.Fatalf("the save after the interrupted one wrote %s", wbIDs(got))
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d ops are still logged after the recovery save", got)
	}
	if got := w.count(`SELECT count(*) FROM whiteboards WHERE pending_version <> ''`); got != 0 {
		t.Fatal("the recovery save left a snapshot marked in flight")
	}
	if code, snap := w.snapshot(w.bob.cookie, w.team, path); code != http.StatusOK || snap["seq"] != float64(3) || shapeIDs(snap) != "a,b,c" {
		t.Fatalf("the board after the recovery reads %d %v", code, snap)
	}
}

func TestASaveAfterAFailedOneAgreesWithTheRepositoryAboutTheMarker(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a")
	w.kb.SetQuota(func(sp access.Space, adding int64) (func(), error) {
		return nil, fmt.Errorf("the space is over its quota")
	})
	w.save()
	w.kb.SetQuota(nil)
	w.draw(w.bob.cookie, w.team, path, "b")
	w.exec(`CREATE TRIGGER the_save_was_not_finished AFTER UPDATE ON whiteboards
		WHEN OLD.pending_version <> '' AND NEW.pending_version = '' BEGIN SELECT RAISE(ABORT, 'boom'); END`)
	w.save()
	w.exec(`DROP TRIGGER the_save_was_not_finished`)
	w.draw(w.bob.cookie, w.team, path, "c")
	w.save()
	if got := w.content(w.bob.cookie, w.team, path); wbIDs(got) != "a,b,c" {
		t.Fatalf("the save that followed the failed one wrote %s, want every acknowledged batch", wbIDs(got))
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d ops are still logged after the recovery", got)
	}
	if got := w.count(`SELECT count(*) FROM whiteboards WHERE pending_version <> ''`); got != 0 {
		t.Fatal("the recovery left a snapshot marked in flight")
	}
	restarted := whiteboard.New(w.sqlDB, w.kb, w.hub, w.checker, whiteboard.Options{})
	sp, err := w.checker.Check(context.Background(), w.bob.id, w.team)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := restarted.Snapshot(context.Background(), sp, path)
	if err != nil || snap.Seq != 3 || rawIDs(snap.Elements) != "a,b,c" {
		t.Fatalf("after a restart the board reads %+v, %v", snap, err)
	}
}

func TestABoardThatComesBackWithAnUnsavedLogSavesItWithoutANewEdit(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a")
	var mu sync.Mutex
	var due []func()
	recovered := whiteboard.New(w.sqlDB, w.kb, w.hub, w.checker, whiteboard.Options{After: func(_ time.Duration, f func()) func() {
		mu.Lock()
		defer mu.Unlock()
		due = append(due, f)
		return func() {}
	}})
	sp, err := w.checker.Check(context.Background(), w.bob.id, w.team)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := recovered.Snapshot(context.Background(), sp, path)
	if err != nil || len(snap.Elements) != 1 {
		t.Fatalf("the recovered board reads %+v, %v: its log must be replayed", snap, err)
	}
	mu.Lock()
	fires := append([]func(){}, due...)
	mu.Unlock()
	if len(fires) != 1 {
		t.Fatalf("the recovered board scheduled %d saves, want 1", len(fires))
	}
	for _, f := range fires {
		f()
	}
	if got := w.content(w.bob.cookie, w.team, path); len(got.Elements) != 1 {
		t.Fatalf("the recovered log was not saved: %+v", got.Elements)
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d ops are still logged", got)
	}
}

func TestABoardThatStillHasALogIsSavedAtStart(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	const quiet = "quiet.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a", "b")
	w.create(w.bob.cookie, w.team, quiet)
	if _, snap := w.snapshot(w.bob.cookie, w.team, quiet); shapeIDs(snap) != "" {
		t.Fatalf("the quiet board opened as %v", snap)
	}
	var mu sync.Mutex
	var saved []string
	restarted := whiteboard.New(w.sqlDB, knowledge.New(w.dir, knowledge.Options{}), w.hub, w.checker, whiteboard.Options{AfterSnapshotPut: func(p string) {
		mu.Lock()
		saved = append(saved, p)
		mu.Unlock()
	}})
	if err := restarted.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	names, only := append([]string{}, saved...), len(saved) == 1 && saved[0] == path
	mu.Unlock()
	if !only {
		t.Fatalf("the boards saved at start were %v, want only the one with a log", names)
	}
	if got := w.content(w.bob.cookie, w.team, path); wbIDs(got) != "a,b" {
		t.Fatalf("the document after recovery holds %q", wbIDs(got))
	}
	if got := w.content(w.bob.cookie, w.team, quiet); wbIDs(got) != "" {
		t.Fatalf("the board without a log was saved too: %q", wbIDs(got))
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 0 {
		t.Fatalf("%d ops are still logged", got)
	}
	if got := w.count(`SELECT count(*) FROM whiteboards WHERE pending_version <> ''`); got != 0 {
		t.Fatalf("%d saves are still pending", got)
	}
}

func TestABoardInAnArchivedSpaceIsLeftAloneAtStart(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a")
	if code, body := w.browser(w.alice.cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/spaces/%d", w.one, w.team),
		map[string]bool{"archived": true}); code != http.StatusOK {
		t.Fatalf("archive = %d %v", code, body)
	}
	var saved atomic.Bool
	restarted := whiteboard.New(w.sqlDB, w.kb, w.hub, w.checker, whiteboard.Options{AfterSnapshotPut: func(string) {
		saved.Store(true)
	}})
	if err := restarted.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if saved.Load() {
		t.Fatal("a board of an archived space was saved at start")
	}
	if got := w.count(`SELECT count(*) FROM whiteboard_ops`); got != 1 {
		t.Fatalf("%d ops are logged, want the unsaved one still there", got)
	}
}

func TestABoardOfTheFirstFormatOpensConvertedAndItsFileChangesOnlyWithTheFirstEdit(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	old := `{"version":1,"shapes":[{"id":"note","type":"sticky","x":10,"y":20,"w":120,"h":80,"rotation":0,"text":"Ship it","color":"amber"}]}`
	if code, body := w.put(w.bob.cookie, w.team, path, old, ""); code != http.StatusCreated {
		t.Fatalf("create = %d %v", code, body)
	}
	if _, snap := w.snapshot(w.bob.cookie, w.team, path); shapeIDs(snap) != "note,note-text" || snap["version"] != float64(2) {
		t.Fatalf("the board opened as %v", snap)
	}
	if w.saves() != 0 {
		t.Fatal("opening a board scheduled a save")
	}
	if code, body := w.ops(w.bob.cookie, w.team, path, map[string]any{"op": "update", "id": "note", "set": map[string]any{"x": 50}}); code != http.StatusOK {
		t.Fatalf("an edit = %d %v", code, body)
	}
	w.save()
	if got := w.content(w.bob.cookie, w.team, path); wbIDs(got) != "note,note-text" || got.Text() != "Ship it" {
		t.Fatalf("the saved board has %s: %q", wbIDs(got), got.Text())
	}
}

func TestTheUnsavedLogOfAnOlderServerIsAppliedBeforeTheBoardIsConverted(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "later")
	w.exec(`UPDATE whiteboard_ops SET seq = 3`)
	for seq, ops := range []string{
		`[{"op":"add","shape":{"id":"note","type":"sticky","x":1,"y":2,"w":30,"h":40,"rotation":0,"text":"first","color":"blue"}}]`,
		`[{"op":"update","id":"note","set":{"text":"second"}}]`,
	} {
		w.exec(`INSERT INTO whiteboard_ops (board_id, seq, ops) SELECT id, ?, ? FROM whiteboards`, seq+1, ops)
	}
	w.exec(`UPDATE whiteboards SET seq = 3`)
	restarted := whiteboard.New(w.sqlDB, w.kb, w.hub, w.checker, whiteboard.Options{})
	if err := restarted.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := w.content(w.bob.cookie, w.team, path)
	if ids := wbIDs(got); ids != "note,later,note-text" && ids != "note,note-text,later" {
		t.Fatalf("the recovered board has %s", ids)
	}
	if got.Text() != "second" {
		t.Fatalf("the recovered text is %q", got.Text())
	}
	if n := w.count(`SELECT count(*) FROM whiteboard_ops`); n != 0 {
		t.Fatalf("%d batches are still logged", n)
	}
}

func TestAPageOfAnotherFormatIsRefusedAndChangesNothing(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	old := `{"version":1,"shapes":[{"id":"note","type":"sticky","x":10,"y":20,"w":120,"h":80,"rotation":0,"text":"Ship it","color":"amber"}]}`
	if code, body := w.put(w.bob.cookie, w.team, path, old, ""); code != http.StatusCreated {
		t.Fatalf("create = %d %v", code, body)
	}
	for tail, want := range map[string]string{"": "whiteboard_outdated", "?format=1": "whiteboard_outdated", "?format=3": "whiteboard_outdated"} {
		code, body := w.browser(w.bob.cookie, http.MethodGet, w.route(w.team, path, tail), nil)
		if code != http.StatusBadRequest || body["code"] != want {
			t.Errorf("a read with %q = %d %v, want 400 %s", tail, code, body, want)
		}
	}
	stream := w.watch(w.alice.cookie, w.team, path)
	for name, c := range map[string]struct {
		body map[string]any
		want string
	}{
		"the older page's move":   {map[string]any{"ops": []any{map[string]any{"op": "update", "id": "note", "set": map[string]any{"x": 90, "y": 90}}}}, "invalid_json"},
		"the older page's delete": {map[string]any{"ops": []any{map[string]any{"op": "delete", "id": "note"}}}, "invalid_json"},
		"the older page's shape":  {map[string]any{"ops": []any{map[string]any{"op": "add", "shape": map[string]any{"id": "b", "type": "rect"}}}}, "invalid_json"},
		"a later format's delete": {map[string]any{"format": 3, "ops": []any{map[string]any{"op": "delete", "id": "note"}}}, "whiteboard_outdated"},
		"no operations at all":    {map[string]any{"format": 2}, "invalid_json"},
	} {
		code, body := w.browser(w.bob.cookie, http.MethodPost, w.route(w.team, path, "/ops"), c.body)
		if code != http.StatusBadRequest || body["code"] != c.want {
			t.Errorf("%s = %d %v, want 400 %s", name, code, body, c.want)
		}
	}
	if n := w.count(`SELECT count(*) FROM whiteboard_ops`); n != 0 {
		t.Errorf("%d refused batches were logged", n)
	}
	_, snap := w.snapshot(w.bob.cookie, w.team, path)
	if snap["seq"] != float64(0) || shapeIDs(snap) != "note,note-text" || snap["elements"].([]any)[0].(map[string]any)["x"] != float64(10) {
		t.Errorf("a refused batch changed the board: %v", snap)
	}
	w.draw(w.bob.cookie, w.team, path, "fine")
	if kind, data := stream.nextOps(); kind != "ops" || data["seq"] != float64(1) {
		t.Errorf("the stream carried a refused batch: %s %v", kind, data)
	}
}

func TestAnOlderServerRefusesWhatThisOneWrites(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a")
	var logged string
	if err := w.sqlDB.QueryRow(`SELECT ops FROM whiteboard_ops`).Scan(&logged); err != nil {
		t.Fatal(err)
	}
	var olderLog []shapes.Op
	if err := json.Unmarshal([]byte(logged), &olderLog); err == nil {
		t.Fatalf("an older server reads the log %s as its own and would drop what it says", logged)
	}
	w.save()
	saved, err := scene.Encode(w.content(w.bob.cookie, w.team, path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := shapes.Parse(saved); err == nil {
		t.Fatal("an older server takes the saved document for one of its own")
	}
	dec := json.NewDecoder(strings.NewReader(`{"format":2,"ops":[{"op":"delete","id":"a"}]}`))
	dec.DisallowUnknownFields()
	var olderRequest struct {
		Ops []shapes.Op `json:"ops"`
	}
	if err := dec.Decode(&olderRequest); err == nil {
		t.Fatal("an older server accepts a batch of this format")
	}
}

func TestTwoPeopleChangingDifferentPropertiesOfOneElementBothKeepTheirChange(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a")
	for cookie, op := range map[string]map[string]any{
		w.bob.cookie: {"op": "update", "id": "a", "set": map[string]any{"x": 40, "version": 2, "versionNonce": 9},
			"bind": map[string]any{"add": []any{map[string]any{"id": "one", "type": "arrow"}}}},
		w.alice.cookie: {"op": "update", "id": "a", "set": map[string]any{"strokeColor": "#ff0000", "version": 2, "versionNonce": 5},
			"bind": map[string]any{"add": []any{map[string]any{"id": "two", "type": "arrow"}}}},
	} {
		if code, body := w.ops(cookie, w.team, path, op); code != http.StatusOK {
			t.Fatalf("update = %d %v", code, body)
		}
	}
	_, snap := w.snapshot(w.bob.cookie, w.team, path)
	e := snap["elements"].([]any)[0].(map[string]any)
	if e["x"] != float64(40) || e["strokeColor"] != "#ff0000" || len(e["boundElements"].([]any)) != 2 {
		t.Fatalf("the element is %v", e)
	}
}

func TestTheHeaviestTextOfTheFirstFormatIsOpenedEditedAndSaved(t *testing.T) {
	w := newWBStack(t)
	for name, letter := range map[string]string{"markup": "<", "control": "\x01"} {
		path := name + ".whiteboard.json"
		text := strings.Repeat(letter, shapes.MaxText)
		old, err := shapes.Encode(shapes.Board{Version: 1, Shapes: []shapes.Shape{{ID: "note", Type: "sticky", W: 9, H: 9, Color: "amber", Text: text}}})
		if err != nil {
			t.Fatal(err)
		}
		if code, body := w.put(w.bob.cookie, w.team, path, string(old), ""); code != http.StatusCreated {
			t.Fatalf("%s: create = %d %v", name, code, body)
		}
		if code, snap := w.snapshot(w.bob.cookie, w.team, path); shapeIDs(snap) != "note,note-text" {
			t.Fatalf("%s: the board opened as %d %.200v", name, code, snap)
		}
		edit := map[string]any{"op": "update", "id": "note-text", "set": map[string]any{"text": text + "!", "originalText": text + "!"}}
		if code, body := w.ops(w.bob.cookie, w.team, path, edit); code != http.StatusOK {
			t.Fatalf("%s: an edit = %d %v", name, code, body)
		}
		w.save()
		if got := w.content(w.bob.cookie, w.team, path); got.Text() != text+"!" {
			t.Fatalf("%s: %d bytes of text were saved", name, len(got.Text()))
		}
	}
}

func TestWhatIsNotCheckedNeverReachesTheLogOrTheOthers(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	stream := w.watch(w.alice.cookie, w.team, path)
	op := addOp("a")
	op["element"].(map[string]any)["customData"] = map[string]any{"payload": "<unchecked>"}
	if code, body := w.ops(w.bob.cookie, w.team, path, op); code != http.StatusOK {
		t.Fatalf("add = %d %v", code, body)
	}
	if _, data := stream.nextOps(); shapeIDs(map[string]any{"elements": []any{data["ops"].([]any)[0].(map[string]any)["element"]}}) != "a" || strings.Contains(fmt.Sprint(data), "unchecked") {
		t.Fatalf("the stream got %v", data)
	}
	if n := w.count(`SELECT COUNT(*) FROM whiteboard_ops WHERE ops LIKE '%customData%' OR ops LIKE '%unchecked%'`); n != 0 {
		t.Fatalf("%d rows of the log hold what was not checked", n)
	}
}

func TestALargeElementWithASharedIndexIsSaved(t *testing.T) {
	w := newWBStack(t)
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	ops := make([]map[string]any, 70)
	for i := range ops {
		ops[i] = addOp(fmt.Sprintf("e%02d", i))
		ops[i]["element"].(map[string]any)["index"] = "a1"
	}
	if code, body := w.ops(w.bob.cookie, w.team, path, ops...); code != http.StatusOK {
		t.Fatalf("add = %d %v", code, body)
	}
	head := `{"height":1,"id":"z","index":"a1","type":"rectangle","width":1,"x":1.`
	large := head + strings.Repeat("0", scene.MaxElementBytes-len(head)-len(`,"y":0}`)) + `,"y":0}`
	if code, body := w.ops(w.bob.cookie, w.team, path, map[string]any{"op": "add", "element": json.RawMessage(large)}); code != http.StatusOK {
		t.Fatalf("add the large element = %d %v", code, body)
	}
	w.save()
	if n := w.count(`SELECT COUNT(*) FROM whiteboard_ops`); n != 0 {
		t.Fatalf("%d batches are still in the log after the save", n)
	}
	if got := w.content(w.bob.cookie, w.team, path); len(got.Elements) != 71 {
		t.Fatalf("%d elements were saved", len(got.Elements))
	}
}
