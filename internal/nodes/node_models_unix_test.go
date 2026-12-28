//go:build linux || darwin

package nodes

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodemodels"
)

const (
	modelHello = `{"model":"qwen","messages":[{"role":"user","content":"hi"}]}`
	modelPart  = `data: {"choices":[{"delta":{"content":"one"}}]}` + "\n\n"
	modelEnd   = "data: [DONE]\n\n"
)

type modelProgram struct {
	*httptest.Server
	asked atomic.Int32
	left  chan struct{}

	mu    sync.Mutex
	reply http.HandlerFunc
	key   string
}

func startModelProgram(t *testing.T) *modelProgram {
	t.Helper()
	p := &modelProgram{left: make(chan struct{}, 8)}
	p.replies(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, modelPart+modelEnd) })
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.asked.Add(1)
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/models":
			_, _ = io.WriteString(w, `{"models":[{"type":"llm","key":"qwen"}]}`)
		case "POST /v1/chat/completions":
			_, _ = io.Copy(io.Discard, r.Body)
			p.mu.Lock()
			reply := p.reply
			p.key = r.Header.Get("Authorization")
			p.mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			reply(w, r)
		default:
			t.Errorf("the program was asked %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *modelProgram) replies(reply http.HandlerFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reply = reply
}

func (p *modelProgram) hangs() {
	p.replies(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, modelPart)
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
		p.left <- struct{}{}
	})
}

func (p *modelProgram) wasLeft(t *testing.T) {
	t.Helper()
	select {
	case <-p.left:
	case <-time.After(10 * time.Second):
		t.Fatal("the program's connection is still open")
	}
}

func (p *modelProgram) declared(t *testing.T) nodemodels.Declared {
	t.Helper()
	declared := testModel(t)
	declared.Address = netip.MustParseAddrPort(strings.TrimPrefix(p.URL, "http://"))
	return declared
}

func (a *activation) openModel(ctx context.Context) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://node/models/users/%d/chat", a.node.UserID), strings.NewReader(modelHello))
	if err != nil {
		return nil, err
	}
	return a.s.Client(a.node.UserID, a.node.NodeID).RoundTrip(req)
}

func (a *activation) runningModel(ctx context.Context) *bufio.Reader {
	a.t.Helper()
	resp, err := a.openModel(ctx)
	if err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(func() { _ = resp.Body.Close() })
	body := bufio.NewReader(resp.Body)
	if line, err := body.ReadString('\n'); err != nil || line+"\n" != modelPart {
		a.t.Fatalf("%d %q %v", resp.StatusCode, line, err)
	}
	return body
}

func modelComputer(t *testing.T) (*activation, *modelProgram) {
	t.Helper()
	a := newActivationWith(t, clitest.Scenario{}, activationOptions{user: true, models: true})
	a.connect()
	p := startModelProgram(t)
	if err := SetNodeModel(a.host.state, p.declared(t)); err != nil {
		t.Fatal(err)
	}
	return a, p
}

func TestAModelAnswersThroughARealTunnel(t *testing.T) {
	a, p := modelComputer(t)
	list, chat := fmt.Sprintf("/models/users/%d", a.node.UserID), fmt.Sprintf("/models/users/%d/chat", a.node.UserID)
	if status, body := a.through("GET", list, ""); status != 200 || !strings.Contains(body, `"id":"qwen"`) {
		t.Fatalf("the list: %d %s", status, body)
	}
	if status, body := a.through("POST", chat, modelHello); status != 200 || body != modelPart+modelEnd {
		t.Fatalf("a reply: %d %s", status, body)
	}
	if p.key != "Bearer "+testModelKey {
		t.Errorf("the program got the key %q", p.key)
	}

	p.hangs()
	ctx, cancel := context.WithCancel(t.Context())
	a.runningModel(ctx)
	cancel()
	p.wasLeft(t)

	big := strings.Repeat(`data: {"a":"`+strings.Repeat("a", 64<<10)+`"}`+"\n\n", 64) + modelEnd
	p.replies(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, big) })
	if status, body := a.through("POST", chat, modelHello); status != 200 || body != big {
		t.Fatalf("a large reply at once: %d, %d bytes of %d", status, len(body), len(big))
	}
	if status, _ := a.through("GET", "/health", ""); status != 200 {
		t.Fatalf("the tunnel after it: %d", status)
	}
}

func TestOffPauseAndRemovalHoldThroughARealTunnel(t *testing.T) {
	a, p := modelComputer(t)
	list, chat := fmt.Sprintf("/models/users/%d", a.node.UserID), fmt.Sprintf("/models/users/%d/chat", a.node.UserID)
	refuses := func(what, code string) {
		t.Helper()
		before := p.asked.Load()
		for method, path := range map[string]string{"GET": list, "POST": chat} {
			if status, body := a.through(method, path, modelHello); status < 400 || !strings.Contains(body, `"code":"`+code+`"`) {
				t.Errorf("%s: %s %d %s", what, method, status, body)
			}
		}
		if p.asked.Load() != before {
			t.Errorf("%s: the program was asked", what)
		}
	}
	p.hangs()
	reply := a.runningModel(t.Context())
	if err := SetNodePaused(a.host.state, true); err != nil {
		t.Fatal(err)
	}
	refuses("paused", "paused")
	if err := ClearNodeModel(a.host.state); err != nil {
		t.Fatal(err)
	}
	if rest, err := io.ReadAll(reply); err == nil || strings.Contains(string(rest), "[DONE]") {
		t.Fatalf("off leaves the reply complete: %q %v", rest, err)
	}
	p.wasLeft(t)
	if err := SetNodePaused(a.host.state, false); err != nil {
		t.Fatal(err)
	}
	refuses("off", "model_off")

	if err := SetNodeModel(a.host.state, p.declared(t)); err != nil {
		t.Fatal(err)
	}
	reply = a.runningModel(t.Context())
	if status := a.asOwner("DELETE", fmt.Sprintf("/api/me/nodes/%d", a.node.NodeID), ""); status != http.StatusNoContent {
		t.Fatalf("remove the computer: %d", status)
	}
	if rest, err := io.ReadAll(reply); err == nil {
		t.Fatalf("removing the computer leaves the reply complete: %q", rest)
	}
	p.wasLeft(t)
}

func TestTheServerCannotChangeTheModelsAddress(t *testing.T) {
	a, p := modelComputer(t)
	state := a.host.state.Root
	other := startModelProgram(t)
	address := strings.TrimPrefix(other.URL, "http://")
	before, err := state.ReadFile(nodeConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	section := `{"model":{"program":"lmstudio","address":"` + address + `"}}`
	mine := fmt.Sprintf("/models/users/%d", a.node.UserID)
	for _, path := range []string{mine, mine + "/chat", mine + "/address", mine + "/" + address, "/models/", "/model", "/settings", "/node.json", "/config"} {
		for _, method := range []string{"PUT", "POST", "PATCH", "DELETE"} {
			for _, body := range []string{section, `{"address":"` + address + `"}`, strings.TrimSuffix(modelHello, "}") + `,"address":"` + address + `"}`} {
				if status, reply := a.through(method, path, body); status < 400 {
					t.Errorf("%s %s with %s: %d %s", method, path, body, status, reply)
				}
			}
		}
	}
	for _, query := range []string{"?address=" + address, "?port=1"} {
		if status, reply := a.through("GET", mine+query, ""); status != 400 {
			t.Errorf("%s: %d %s", query, status, reply)
		}
	}
	if after, err := state.ReadFile(nodeConfigFile); err != nil || !bytes.Equal(before, after) {
		t.Errorf("node.json was %s and is %s %v", before, after, err)
	}
	if p.asked.Load() != 0 || other.asked.Load() != 0 {
		t.Errorf("the programs were asked %d and %d times", p.asked.Load(), other.asked.Load())
	}
}

func TestAModelsReplyIsReportedOnlyToAServerThatAsksForIt(t *testing.T) {
	a, p := modelComputer(t)
	p.hangs()
	a.runningModel(t.Context())
	for _, tc := range []struct {
		asked   []string
		running int
		refuses bool
	}{{nil, 0, false}, {[]string{activityWithRefusal}, 0, true}, {[]string{activityWithRefusal, activityWithModel}, 1, true}} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fmt.Sprintf("http://node/activity/users/%d", a.node.UserID), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header[activityHeader] = tc.asked
		resp, err := a.s.Client(a.node.UserID, a.node.NodeID).RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		reply := decodeActivity(t, string(body))
		if len(*reply.Running) != tc.running || (reply.Refuses != nil) != tc.refuses {
			t.Errorf("asked for %q: %s", tc.asked, body)
		}
		if tc.running == 1 && ((*reply.Running)[0].Kind != nodeactivity.Model || (*reply.Running)[0].Name != "lmstudio") {
			t.Errorf("the reply is reported as %+v", (*reply.Running)[0])
		}
	}
}

func TestTheModelsKeyIsAPrivateFileForItsOwnAddress(t *testing.T) {
	state, _ := newUserHome(t)
	declared := testModel(t)
	set := func(d nodemodels.Declared) {
		t.Helper()
		if err := SetNodeModel(state, d); err != nil {
			t.Fatal(err)
		}
	}
	read := func() nodemodels.Declared {
		t.Helper()
		got, on, err := NodeModel(state.Root)
		if err != nil || !on {
			t.Fatalf("%v %v", on, err)
		}
		return got
	}
	set(declared)
	if got := read(); got != declared {
		t.Fatalf("%+v", got)
	}
	if info, err := state.Root.Lstat(nodeModelKeyFile); err != nil || info.Mode() != 0o600 {
		t.Fatalf("the key's file: %v %v", info, err)
	}
	if config, err := state.Root.ReadFile(nodeConfigFile); err != nil || bytes.Contains(config, []byte(testModelKey)) {
		t.Fatalf("node.json: %s %v", config, err)
	}
	if err := state.Root.WriteFile(nodeConfigFile, []byte(`{"model":{"program":"lmstudio","address":"127.0.0.1:4321"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Key.Set() || got.Address.Port() != 4321 {
		t.Fatalf("another address gets the key: %+v", got)
	}
	set(declared)
	if err := state.Root.WriteFile(nodeModelKeyFile, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, on, err := NodeModel(state.Root); err == nil || on {
		t.Fatalf("a damaged key: %+v %v", got, on)
	}
	declared.Key = nodemodels.Key{}
	set(declared)
	if _, err := state.Root.Lstat(nodeModelKeyFile); !errors.Is(err, fs.ErrNotExist) || read().Key.Set() {
		t.Fatalf("a setting with no key keeps the last one: %v", err)
	}
	if err := ClearNodeModel(state); err != nil {
		t.Fatal(err)
	}
	if config, err := state.Root.ReadFile(nodeConfigFile); err != nil || bytes.Contains(config, []byte("model")) {
		t.Fatalf("a program from before models can't read %s %v", config, err)
	}
	for name, bad := range map[string]nodemodels.Declared{
		"program":        {Program: "elsewhere", Address: declared.Address},
		"stated":         {Program: nodemodels.Ollama, Address: declared.Address, Stated: nodemodels.Stated{Tools: true}},
		"address":        {Program: nodemodels.Ollama, Address: netip.MustParseAddrPort("192.0.2.1:80")},
		"key for ollama": {Program: nodemodels.Ollama, Address: declared.Address, Key: testModel(t).Key},
	} {
		if err := SetNodeModel(state, bad); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
	if _, on, _ := NodeModel(state.Root); on {
		t.Fatal("a refused setting was written")
	}
}

func TestWhatIsStatedOfAnotherProgramIsKeptAtTheComputer(t *testing.T) {
	state, _ := newUserHome(t)
	declared := testModel(t)
	declared.Program, declared.Stated = nodemodels.Other, nodemodels.Stated{Context: 40_000, Tools: true}
	if err := SetNodeModel(state, declared); err != nil {
		t.Fatal(err)
	}
	if got, on, err := NodeModel(state.Root); err != nil || !on || got != declared {
		t.Fatalf("%+v %v %v", got, on, err)
	}
	if report, err := NodeModelReport(state); err != nil || report.Program != "other" || !report.Key || report.Context != 40_000 || !report.Tools || report.Images {
		t.Fatalf("%+v %v", report, err)
	}
}

func TestAnotherProgramAnswersThroughARealTunnel(t *testing.T) {
	a, _ := modelComputer(t)
	hung := make(chan struct{}, 1)
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"qwen"},{"id":"far","owned_by":"remote"}]}`)
		case "POST /v1/chat/completions":
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, modelPart)
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
			hung <- struct{}{}
		default:
			t.Errorf("the program was asked %s %s", r.Method, r.URL)
		}
	}))
	t.Cleanup(p.Close)
	declared := nodemodels.Declared{Program: nodemodels.Other, Address: netip.MustParseAddrPort(strings.TrimPrefix(p.URL, "http://")), Stated: nodemodels.Stated{Context: 40_000, Tools: true}}
	if err := SetNodeModel(a.host.state, declared); err != nil {
		t.Fatal(err)
	}
	want := `{"program":"other","models":[{"id":"qwen","name":"qwen","context":40000,"context_max":null,"tools":true,"images":null}]}` + "\n"
	if status, body := a.through("GET", fmt.Sprintf("/models/users/%d", a.node.UserID), ""); status != 200 || body != want {
		t.Fatalf("%d %s", status, body)
	}
	a.runningModel(t.Context())
	got, err := askActivity(t.Context(), a.s.Client(a.node.UserID, a.node.NodeID), a.node.UserID, 5*time.Second)
	if err != nil || len(got.Running) != 1 || got.Running[0].Name != "other" {
		t.Errorf("the reply is reported as %+v %v", got, err)
	}
	if err := ClearNodeModel(a.host.state); err != nil {
		t.Fatal(err)
	}
	select {
	case <-hung:
	case <-time.After(10 * time.Second):
		t.Fatal("off leaves the program answering")
	}
}

func TestAComputerWithNoFactoryAccountOrPairingServesNoModels(t *testing.T) {
	state, _ := newUserHome(t)
	factory := NewNodeModelsFactory(state)
	if NodeModelsFactory(nil).start(testAccount, testMark) != nil || factory.start(cliowner.Account{}, testMark) != nil || factory.start(testAccount, pairingMark{}) != nil {
		t.Fatal("models were built")
	}
	models := factory.start(testAccount, testMark)
	if models == nil {
		t.Fatal("no models were built")
	}
	models.Close()
}

func TestTheDoctorSaysWhetherAModelAddressIsSet(t *testing.T) {
	for want, answer := range map[string]func() (string, error){
		"no model address is set":              func() (string, error) { return "", nil },
		"taskto can use ollama at 127.0.0.1:1": func() (string, error) { return "ollama at 127.0.0.1:1", nil },
		"failed model":                         func() (string, error) { return "", os.ErrInvalid },
	} {
		eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
			h := newDoctor(t, f, kit)
			h.model = answer
			var out bytes.Buffer
			err := userDoctorOn(h, "", false, &out)
			if !strings.Contains(out.String(), want) || (err != nil) != strings.HasPrefix(want, "failed") {
				t.Errorf("want %q, got %v:\n%s", want, err, out.String())
			}
		})
	}
}
