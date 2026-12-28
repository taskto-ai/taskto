package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/nodemodels"
	"taskto.ai/taskto/internal/providers"
)

const (
	loadedModel  = `{"program":"ollama","models":[{"id":"qwen:8b","name":"qwen:8b","context":40000,"context_max":131072,"tools":true,"images":true}]}`
	restingModel = `{"program":"ollama","models":[{"id":"qwen:8b","name":"qwen:8b","context":null,"context_max":131072,"tools":true,"images":true}]}`
)

type modelRig struct {
	*terminalRig
	mu     sync.Mutex
	status int
	body   string
	asked  int
	chats  []string
	chat   func(w http.ResponseWriter)
	told   int
}

func (m *modelRig) says(status int, body string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status, m.body = status, body
}

func (m *modelRig) heard() (asked, told int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.asked, m.told
}

func newModelRig(t *testing.T) *modelRig {
	t.Helper()
	f := newFixture(t)
	m := &modelRig{terminalRig: &terminalRig{fixture: f}, status: 200, body: loadedModel}
	f.s.OnModelsChanged(func(ctx context.Context) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.told++
		return nil
	})
	m.node = m.confirmed()
	m.join(m.node, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/activity/users/1" {
			http.NotFound(w, r)
			return
		}
		if r.Method == "POST" && r.URL.Path == "/models/users/1/chat" {
			body, _ := io.ReadAll(r.Body)
			m.mu.Lock()
			m.chats = append(m.chats, string(body))
			chat := m.chat
			m.mu.Unlock()
			chat(w)
			return
		}
		if r.Method != "GET" || r.URL.Path != "/models/users/1" || r.URL.RawQuery != "" {
			t.Errorf("the computer was asked %s %s", r.Method, r.URL)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.asked++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(m.status)
		_, _ = fmt.Fprint(w, m.body)
	}))
	t.Cleanup(func() { _ = f.s.Close() })
	return m
}

func (m *modelRig) path(under string) string {
	return fmt.Sprintf("/api/me/nodes/%d/model%s", m.node, under)
}

func (m *modelRig) turnOn() {
	m.t.Helper()
	if w := m.as(laptopLogin, "PUT", m.path(""), `{"password":"`+testPassword+`"}`); w.Code != 204 {
		m.t.Fatalf("turn on: %d %s", w.Code, w.Body)
	}
}

func (m *modelRig) reply(w *httptest.ResponseRecorder) ComputerModels {
	m.t.Helper()
	var out ComputerModels
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		m.t.Fatalf("%d %s", w.Code, w.Body)
	}
	return out
}

func (m *modelRig) rows() int { return m.count(`SELECT count(*) FROM node_models`) }

func TestModelsAreTurnedOnWithThePasswordAndRecordedOnce(t *testing.T) {
	m := newModelRig(t)
	for _, body := range []string{`{}`, `{"password":"wrong"}`, `{"password":"` + testPassword + `","address":"127.0.0.1:1"}`, `{"password":"` + testPassword + `","program":"ollama"}`} {
		if w := m.as(laptopLogin, "PUT", m.path(""), body); w.Code != 400 && w.Code != 403 {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	if m.rows() != 0 || len(m.events("node_model_on")) != 0 {
		t.Fatal("a refused change was made or recorded")
	}
	if w := m.as(laptopLogin, "DELETE", m.path(""), ""); w.Code != 204 || len(m.events("node_model_off")) != 0 {
		t.Fatalf("off while off: %d %v", w.Code, m.events("node_model_off"))
	}
	m.turnOn()
	m.turnOn()
	if w := m.as(laptopLogin, "DELETE", m.path(""), ""); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if on, off := m.events("node_model_on"), m.events("node_model_off"); !slices.Equal(on, []string{`{}`}) || !slices.Equal(off, []string{`{}`}) || m.rows() != 0 {
		t.Fatalf("%v %v %d", on, off, m.rows())
	}
}

func TestAnotherPersonATokenAndAnotherOriginReachNoModels(t *testing.T) {
	m := newModelRig(t)
	calls := [][3]string{{"GET", "", ""}, {"POST", "/refresh", `{}`}, {"PUT", "", `{"password":"` + testPassword + `"}`}, {"DELETE", "", ""}}
	m.turnOn()
	before, _ := m.heard()
	for _, c := range calls {
		if w := m.as(strangers, c[0], m.path(c[1]), c[2]); w.Code != 404 {
			t.Errorf("another person's %s %s: %d %s", c[0], c[1], w.Code, w.Body)
		}
		if w := m.as(laptopLogin, c[0], m.path(c[1]), c[2], "Authorization", "Bearer tk_something"); w.Code != 403 || !strings.Contains(w.Body.String(), "token_refused") {
			t.Errorf("a token's %s %s: %d %s", c[0], c[1], w.Code, w.Body)
		}
		if w := m.as(0, c[0], m.path(c[1]), c[2]); w.Code != 401 {
			t.Errorf("no login's %s %s: %d", c[0], c[1], w.Code)
		}
	}
	if asked, _ := m.heard(); asked != before || m.rows() != 1 {
		t.Errorf("the computer was asked %d times, %d rows", asked-before, m.rows())
	}
}

func TestReadingModelsKeepsNothingAndRefreshingRemembersTheContext(t *testing.T) {
	m := newModelRig(t)
	if got := m.reply(m.as(laptopLogin, "GET", m.path(""), "")); got.On || got.Computer != ModelsOffered || got.Program != "ollama" || len(got.Models) != 1 || got.Models[0].ToolsOff != "" {
		t.Fatalf("%+v", got)
	}
	if got := m.reply(m.as(laptopLogin, "POST", m.path("/refresh"), `{}`)); got.On || m.rows() != 0 {
		t.Fatalf("a refresh turned it on: %+v", got)
	}
	m.says(200, restingModel)
	m.turnOn()
	if got := m.reply(m.as(laptopLogin, "GET", m.path(""), "")); !got.On || got.Models[0].Context != nil || got.Models[0].ToolsOff != "context_unknown" {
		t.Fatalf("%+v", got)
	}
	m.says(200, loadedModel)
	_, told := m.heard()
	m.reply(m.as(laptopLogin, "GET", m.path(""), ""))
	if _, after := m.heard(); after != told || m.count(`SELECT count(*) FROM node_models WHERE models LIKE '%40000%'`) != 0 {
		t.Fatal("a read was kept")
	}
	m.reply(m.as(laptopLogin, "POST", m.path("/refresh"), `{}`))
	if _, after := m.heard(); after != told+1 {
		t.Fatalf("the sidecar's file was written %d times", after-told)
	}
	m.says(200, restingModel)
	if got := m.reply(m.as(laptopLogin, "POST", m.path("/refresh"), `{}`)); got.Models[0].Context == nil || *got.Models[0].Context != 40000 || got.Models[0].ToolsOff != "" {
		t.Fatalf("the context was forgotten: %+v", got.Models)
	}
}

func TestWhyAComputerOffersNoModelsIsSaidInAClosedWord(t *testing.T) {
	m := newModelRig(t)
	refusal := func(code string) string { return fmt.Sprintf(`{"error":"x","code":%q}`, code) }
	for _, tc := range []struct {
		status            int
		body, state, code string
	}{
		{403, refusal("model_off"), ModelsOff, "node_model_off"},
		{403, refusal("model_address"), ModelsOff, "node_model_off"},
		{409, refusal("paused"), ModelsPaused, "node_paused"},
		{409, refusal("unsafe_account"), ModelsUnsafe, "node_account_unsafe"},
		{502, refusal("program_unreachable"), ModelsSilent, "node_model_program"},
		{502, refusal("program_key"), ModelsKey, "node_model_key"},
		{404, refusal("not_found"), ModelsUnsupported, "node_model_unsupported"},
		{502, refusal("elsewhere"), ModelsUnknown, "node_model_unknown"},
		{200, strings.Replace(loadedModel, `"models"`, `"url":"http://192.0.2.1","models"`, 1), ModelsUnknown, "node_model_unknown"},
	} {
		m.says(tc.status, tc.body)
		if got := m.reply(m.as(laptopLogin, "GET", m.path(""), "")); got.Computer != tc.state || len(got.Models) != 0 {
			t.Errorf("%s: %+v", tc.body, got)
		}
		for _, c := range [][3]string{{"POST", "/refresh", `{}`}, {"PUT", "", `{"password":"` + testPassword + `"}`}} {
			if w := m.as(laptopLogin, c[0], m.path(c[1]), c[2]); w.Code != 409 || !strings.Contains(w.Body.String(), `"`+tc.code+`"`) {
				t.Errorf("%s %s: %d %s", c[0], tc.body, w.Code, w.Body)
			}
		}
	}
	if m.rows() != 0 {
		t.Error("a computer that offers nothing was turned on")
	}
}

func TestModelAccessEndsWithTheSwitchTheGrantTheComputerAndTheAccount(t *testing.T) {
	for name, end := range map[string]func(m *modelRig){
		"the switch":     func(m *modelRig) { m.as(laptopLogin, "DELETE", m.path(""), "") },
		"the last grant": func(m *modelRig) { mustExec(m.t, m.raw, `DELETE FROM node_workspaces WHERE node_id=?`, m.node) },
		"the computer":   func(m *modelRig) { m.as(laptopLogin, "DELETE", fmt.Sprintf("/api/me/nodes/%d", m.node), "") },
		"the account": func(m *modelRig) {
			mustExec(m.t, m.raw, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
		},
		"the workspace moved": func(m *modelRig) {
			mustExec(m.t, m.raw, `UPDATE node_workspaces SET workspace_id=3 WHERE node_id=?`, m.node)
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newModelRig(t)
			if _, err := m.s.ModelAccess(t.Context(), 1, 1, m.node); !errors.Is(err, ErrModelRefused) {
				t.Fatalf("before the switch: %v", err)
			}
			m.turnOn()
			if id, err := m.s.ModelAccess(t.Context(), 1, 1, m.node); err != nil || id == 0 {
				t.Fatal(id, err)
			}
			for _, other := range [][2]int64{{2, 1}, {1, 2}} {
				if _, err := m.s.ModelAccess(t.Context(), other[0], other[1], m.node); !errors.Is(err, ErrModelRefused) {
					t.Errorf("user %d in workspace %d: %v", other[0], other[1], err)
				}
			}
			end(m)
			if _, err := m.s.ModelAccess(t.Context(), 1, 1, m.node); !errors.Is(err, ErrModelRefused) {
				t.Errorf("after it: %v", err)
			}
			if list, err := m.s.ComputersWithModels(t.Context(), 1, 1); err != nil || len(list) != 0 {
				t.Errorf("listed after it: %+v %v", list, err)
			}
		})
	}
}

func TestASwitchTurnedOnAgainIsAnotherOne(t *testing.T) {
	m := newModelRig(t)
	m.turnOn()
	first, err := m.s.ModelAccess(t.Context(), 1, 1, m.node)
	if err != nil {
		t.Fatal(err)
	}
	m.as(laptopLogin, "DELETE", m.path(""), "")
	m.turnOn()
	if second, err := m.s.ModelAccess(t.Context(), 1, 1, m.node); err != nil || second == first {
		t.Fatalf("%d then %d %v", first, second, err)
	}
}

func TestTheSidecarsFileAndTheChoicesHoldNoAddress(t *testing.T) {
	m := newModelRig(t)
	m.turnOn()
	list, err := m.s.ComputersWithModels(t.Context(), 1, 1)
	if err != nil || len(list) != 1 || !list[0].Online || list[0].Name != "laptop" || list[0].Program != "ollama" || list[0].Models[0].ContextWindow != 40000 {
		t.Fatalf("%+v %v", list, err)
	}
	all, err := m.s.AllComputersWithModels(t.Context())
	if err != nil || len(all) != 1 {
		t.Fatalf("%+v %v", all, err)
	}
	if provider := providers.ComputerProvider(all[0].User, all[0].Node); !providers.IsComputer(provider) || agentpolicy.ProviderSource(provider) != agentpolicy.SourcePersonalProvider {
		t.Errorf("%s isn't a personal provider", provider)
	}
	if _, err := m.s.ModelAccess(t.Context(), 1, 1, m.node+1); !errors.Is(err, ErrModelRefused) {
		t.Errorf("a computer that doesn't exist: %v", err)
	}
	if err := m.s.ModelChat(t.Context(), 2, m.node, nodemodels.Chat{}, nil); !errors.Is(err, nodemodels.ErrOffline) {
		t.Errorf("another person's call: %v", err)
	}
}

func (m *modelRig) answers(before func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.chat = func(w http.ResponseWriter) {
		before()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"x"},"finish_reason":"length"}]}`+"\n\ndata: [DONE]\n\n")
	}
}

func (m *modelRig) unread(want bool) {
	m.t.Helper()
	if got, err := m.s.ModelUnread(m.t.Context(), 1, m.node, "qwen:8b"); err != nil || got != want {
		m.t.Errorf("unread is %v %v, want %v", got, err, want)
	}
}

func TestLoadingAModelReadsItsContextAndTellsTheSidecar(t *testing.T) {
	m := newModelRig(t)
	m.says(200, restingModel)
	m.unread(false)
	m.turnOn()
	m.unread(true)
	if got, err := m.s.ModelUnread(t.Context(), 2, m.node, "qwen:8b"); err != nil || got {
		t.Errorf("another person's: %v %v", got, err)
	}
	m.answers(func() { m.says(200, loadedModel) })
	_, told := m.heard()
	if err := m.s.LoadModel(t.Context(), 1, m.node, "qwen:8b"); err != nil {
		t.Fatal(err)
	}
	if want := `{"model":"qwen:8b","messages":[{"role":"user","content":"hi"}],"stream":true,"max_tokens":1}`; !slices.Equal(m.chats, []string{want}) {
		t.Errorf("the computer was sent %q", m.chats)
	}
	if _, after := m.heard(); after != told+1 {
		t.Errorf("the sidecar's file was written %d times", after-told)
	}
	m.unread(false)
	if err := m.s.LoadModel(t.Context(), 1, m.node, "qwen:8b"); err != nil || len(m.chats) != 1 {
		t.Errorf("a loaded model was asked again: %v, %d calls", err, len(m.chats))
	}
}

func TestAModelLoadedElsewhereMeanwhileIsOnlyRead(t *testing.T) {
	m := newModelRig(t)
	m.says(200, restingModel)
	m.turnOn()
	m.says(200, loadedModel)
	if err := m.s.LoadModel(t.Context(), 1, m.node, "qwen:8b"); err != nil || len(m.chats) != 0 {
		t.Errorf("%v, %d calls", err, len(m.chats))
	}
	m.unread(false)
}

func TestAFailedLoadLeavesTheListAsItWas(t *testing.T) {
	m := newModelRig(t)
	m.says(200, restingModel)
	m.turnOn()
	m.mu.Lock()
	m.chat = func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(502)
		_, _ = io.WriteString(w, `{"error":"x","code":"program_failed"}`)
	}
	m.mu.Unlock()
	if err := m.s.LoadModel(t.Context(), 1, m.node, "qwen:8b"); nodemodels.Code(err) != "program_failed" {
		t.Errorf("%v", err)
	}
	m.unread(true)
	m.answers(func() {})
	if err := m.s.LoadModel(t.Context(), 1, m.node, "qwen:8b"); err != nil {
		t.Errorf("a program that never says its context: %v", err)
	}
	m.unread(true)
}

func TestAnotherProgramIsKeptAndNamedAndForgetsWhatIsNoLongerStated(t *testing.T) {
	m := newModelRig(t)
	m.says(200, strings.Replace(loadedModel, "ollama", "other", 1))
	m.turnOn()
	list, err := m.s.ComputersWithModels(t.Context(), 1, 1)
	if err != nil || len(list) != 1 || list[0].Program != "other" || list[0].Models[0].ToolsOff != "" {
		t.Fatalf("%+v %v", list, err)
	}
	m.says(200, `{"program":"other","models":[{"id":"qwen:8b","name":"qwen:8b","context":null,"context_max":null,"tools":null,"images":null}]}`)
	if got := m.reply(m.as(laptopLogin, "POST", m.path("/refresh"), `{}`)); got.Program != "other" || got.Models[0].Context != nil || got.Models[0].ToolsOff != "unsupported" {
		t.Fatalf("%+v", got)
	}
}
