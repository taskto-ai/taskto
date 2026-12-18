package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestADoctorReplyMustBeInsideTheClosedLists(t *testing.T) {
	good := `{"checks":[{"check":"program","state":"ok"},{"check":"chrome","state":"not-checked"}]}`
	if lines, err := parseDoctor([]byte(good)); err != nil || len(lines) != 2 {
		t.Fatal(lines, err)
	}
	for name, body := range map[string]string{
		"an unknown check":     `{"checks":[{"check":"/home/a/secret","state":"ok"}]}`,
		"an unknown state":     `{"checks":[{"check":"program","state":"fine"}]}`,
		"a repeated check":     `{"checks":[{"check":"program","state":"ok"},{"check":"program","state":"failed"}]}`,
		"an empty report":      `{"checks":[]}`,
		"an unknown field":     `{"checks":[{"check":"program","state":"ok","note":"x"}]}`,
		"a field beside":       `{"checks":[{"check":"program","state":"ok"}],"host":"a"}`,
		"a missing state":      `{"checks":[{"check":"program"}]}`,
		"text in the state":    `{"checks":[{"check":"program","state":"ok: /usr/bin"}]}`,
		"more than the closed": `{"checks":[` + strings.Repeat(`{"check":"program","state":"ok"},`, 40) + `{"check":"chrome","state":"ok"}]}`,
		"not an object":        `[]`,
		"too large":            `{"checks":[{"check":"program","state":"ok"}],"pad":"` + strings.Repeat("a", doctorReplyLimit) + `"}`,
	} {
		if _, err := parseDoctor([]byte(body)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestEveryCheckAndStateTheNodeCanSayIsInTheClosedLists(t *testing.T) {
	raw := []string{
		"kind", "privileges", "program", "service", "linger", "state", "credential", "clis", "chrome", "display", "awake",
		"systemd", "kernel", "handoff", "unit", "account", "records", "supervisor",
		"platform", "sip", "background-items", "accounts", "gate-state", "log", "session", "sandbox",
		"install-kind", "not-privileged", "keep-awake", "windows", "uac", "node-token", "gate-hidden", "gate-rights",
		"gate-process", "node-session", "node-state", "process-protection", "desktop", "git",
	}
	for _, code := range raw {
		if _, ok := doctorCheckOf(code); !ok {
			t.Errorf("%q is not a check the server knows", code)
		}
	}
	for _, code := range []string{"tunnel", "server", "update", "something-else"} {
		if _, ok := doctorCheckOf(code); ok {
			t.Errorf("%q is reported", code)
		}
	}
	for word, want := range map[string]DoctorState{"ok": DoctorOK, "failed": DoctorFailed, "not-checked": DoctorNotChecked, "needs-admin": DoctorNeedsAdmin, "needs-root": DoctorNeedsAdmin, "disabled": DoctorNotChecked, "": DoctorNotChecked} {
		if got := doctorStateOf(word); got != want {
			t.Errorf("%q is %q", word, got)
		}
	}
	lines := doctorLinesOf([][2]string{{"kind", "ok"}, {"tunnel", "ok"}, {"/etc/passwd", "ok"}, {"install-kind", "failed"}, {"kernel", "ok"}})
	if len(lines) != 2 || lines[0] != (DoctorLine{"install-kind", DoctorOK}) || lines[1] != (DoctorLine{"platform", DoctorOK}) {
		t.Fatal(lines)
	}
	if !validDoctor(lines) {
		t.Fatal("a mapped report is not valid")
	}
}

func TestTheNodesDoctorRouteAnswersOnlyWhatTheClosedListsAllow(t *testing.T) {
	defer func(old func(ctx context.Context) []DoctorLine) { localDoctor = old }(localDoctor)
	mux := http.NewServeMux()
	doctorMount()(mux)
	ask := func(method string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/doctor", nil))
		return w
	}
	localDoctor = func(context.Context) []DoctorLine { return []DoctorLine{{"program", DoctorOK}} }
	if w := ask("GET"); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || strings.TrimSpace(w.Body.String()) != `{"checks":[{"check":"program","state":"ok"}]}` {
		t.Fatal(w.Code, w.Body)
	}
	if w := ask("POST"); w.Code != 405 {
		t.Fatal(w.Code)
	}
	localDoctor = func(context.Context) []DoctorLine { return []DoctorLine{{"/tmp/x", DoctorOK}} }
	if w := ask("GET"); w.Code != 503 || w.Body.Len() != 0 {
		t.Fatal("a line outside the lists was sent", w.Code, w.Body)
	}
	localDoctor = func(context.Context) []DoctorLine { return nil }
	if w := ask("GET"); w.Code != 503 {
		t.Fatal(w.Code)
	}
}

func doctorNode(reply func() string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = io.WriteString(w, goodHealth)
		case "/doctor":
			_, _ = io.WriteString(w, reply())
		default:
			http.NotFound(w, r)
		}
	})
}

const doctorGood = `{"checks":[{"check":"program","state":"ok"},{"check":"chrome","state":"not-checked"},{"check":"credential","state":"needs-admin"}]}`

func (e *tunnelEnv) doctorOf(user int, node int64) *NodeDoctor {
	e.t.Helper()
	return e.listed(user, node).Doctor
}

func TestTheServerReadsTheDoctorOnConnectAndOnlyTheOwnerSeesIt(t *testing.T) {
	e := newTunnelEnv(t)
	mustExec(t, e.s.db, `INSERT INTO memberships(workspace_id,user_id,role) VALUES(3,2,'admin')`)
	id := e.node.NodeID
	if e.doctorOf(1, id) != nil {
		t.Fatal("a computer that never connected has a report")
	}
	e.upHealthy(1, id, e.node.Credential, doctorNode(func() string { return doctorGood }))
	eventually(t, "the report on connect", func() bool { return e.doctorOf(1, id) != nil })
	d := e.doctorOf(1, id)
	if d.Stale || len(d.Checks) != 3 || d.Checks[0] != (DoctorLine{"program", DoctorOK}) || d.Checks[2].State != DoctorNeedsAdmin {
		t.Fatal(d)
	}
	if d.ReadAt != clockBase.UTC().Format(time.RFC3339) {
		t.Fatal(d.ReadAt)
	}
	w := e.request("GET", "/api/me/nodes", "", 2, owner)
	if w.Code != 200 || strings.Contains(w.Body.String(), "program") || strings.Contains(w.Body.String(), "needs-admin") {
		t.Fatal("another person's list holds the report", w.Code, w.Body)
	}
	for _, user := range []int{2, 0} {
		w := e.request("POST", fmt.Sprintf("/api/me/nodes/%d/doctor", id), "", user, owner)
		if w.Code != 404 && w.Code != 401 {
			t.Fatalf("user %d refreshed another person's report: %d", user, w.Code)
		}
	}
	e.advance(31 * time.Minute)
	if !e.doctorOf(1, id).Stale {
		t.Fatal("an old report is not stale")
	}
}

func TestTheOwnerRefreshesTheDoctorAndABadReplyChangesNothing(t *testing.T) {
	e := newTunnelEnv(t)
	id := e.node.NodeID
	var calls atomic.Int32
	reply := func() string {
		switch calls.Add(1) {
		case 1:
			return doctorGood
		case 2:
			return `{"checks":[{"check":"program","state":"failed"}]}`
		}
		return `{"checks":[{"check":"/etc/shadow","state":"ok"}]}`
	}
	path := fmt.Sprintf("/api/me/nodes/%d/doctor", id)
	e.upHealthy(1, id, e.node.Credential, doctorNode(reply))
	eventually(t, "the first report", func() bool { return e.doctorOf(1, id) != nil })
	e.advance(time.Minute)
	w := e.request("POST", path, "", 1, owner)
	var got NodeDoctor
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Checks) != 1 || got.Checks[0].State != DoctorFailed {
		t.Fatal(w.Code, w.Body)
	}
	if got.ReadAt != clockBase.Add(time.Minute).UTC().Format(time.RFC3339) {
		t.Fatal(got.ReadAt)
	}
	w = e.request("POST", path, "", 1, owner)
	if w.Code != 502 || !strings.Contains(w.Body.String(), "node_doctor_unavailable") {
		t.Fatal(w.Code, w.Body)
	}
	if d := e.doctorOf(1, id); len(d.Checks) != 1 || d.Checks[0].State != DoctorFailed {
		t.Fatal("a refused reply replaced the last report", d)
	}
}

func TestADoctorOfAnOfflineOrRemovedComputerIsRefusedAndRemovalDeletesTheReport(t *testing.T) {
	e := newTunnelEnv(t)
	id := e.node.NodeID
	path := fmt.Sprintf("/api/me/nodes/%d/doctor", id)
	if w := e.request("POST", path, "", 1, owner); w.Code != 409 || !strings.Contains(w.Body.String(), "node_offline") {
		t.Fatal(w.Code, w.Body)
	}
	e.upHealthy(1, id, e.node.Credential, doctorNode(func() string { return doctorGood }))
	eventually(t, "the report", func() bool { return e.doctorOf(1, id) != nil })
	if n := e.count(`SELECT COUNT(*) FROM node_doctor WHERE node_id=?`, id); n != 1 {
		t.Fatal(n)
	}
	if w := e.request("DELETE", fmt.Sprintf("/api/me/nodes/%d", id), fmt.Sprintf(`{"password":%q}`, testPassword), 1, owner); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM node_doctor WHERE node_id=?`, id); n != 0 {
		t.Fatal("the removed computer's report stayed", n)
	}
}
