package cliworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const streamAsk = `{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"path":"report"}}}`
const streamSuccess = `{"type":"result","session_id":"s1","subtype":"success","result":"ok"}`

func TestWindowsStreamApprovals(t *testing.T) {
	for _, action := range []string{"allow", "deny", "cancel", "log-failure"} {
		t.Run(action, func(t *testing.T) {
			a := cliowner.Account{User: 1, Identity: strings.Repeat("1", 32)}
			dir := t.TempDir()
			f, err := os.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			turn := &Turn{work: f, acct: account{id: a.Identity, user: a.User}, spec: TurnSpec{ID: "turn", User: 1, CLI: Claude, Session: "s1", Conversation: 5, Prompt: "private prompt"}, ended: make(chan struct{}), changed: make(chan struct{})}
			w := &Worker{cfg: Config{AskTimeout: time.Second}, node: &nodeState{bound: &nodePair{User: 1, Identity: a.Identity}}, accounts: map[string]accountRecord{a.Identity: {User: 1}}, turns: map[string]*Turn{"turn": turn}}
			h, err := NewNodeHandler(w, a)
			if err != nil {
				t.Fatal(err)
			}
			s := httptest.NewServer(h)
			defer s.Close()
			client := NewRemoteWith(&http.Client{Transport: streamTransport{s.URL}})
			var send bytes.Buffer
			done := make(chan error, 1)
			go func() {
				_, err := w.claudeStream(ctx, turn, &send, strings.NewReader(streamAsk+"\n"+streamSuccess), func(event string) error {
					if action == "log-failure" && event == "permission-allowed" {
						return io.ErrClosedPipe
					}
					return nil
				})
				done <- err
			}()
			var q PermissionRequest
			for q.ID == "" {
				qs, err := client.NodePermissions(ctx, a, 5)
				if err != nil {
					t.Fatal(err)
				}
				if len(qs) == 1 {
					q = qs[0]
				}
			}
			if q.Tool != "Write" || q.Input != `{"path":"report"}` || q.Kind != ActionEdit {
				t.Fatal(q)
			}
			other := a
			other.User++
			if client.NodeAnswer(ctx, other, 5, q.ID, true) == nil || client.NodeAnswer(ctx, a, 6, q.ID, true) == nil || client.NodeAnswer(ctx, a, 5, q.ID+"x", true) == nil {
				t.Fatal("accepted a foreign answer")
			}
			if action == "cancel" {
				cancel()
			} else if err := client.NodeAnswer(ctx, a, 5, q.ID, action != "deny"); err != nil {
				t.Fatal(err)
			}
			err = <-done
			if (action == "log-failure" || action == "cancel") != (err != nil) {
				t.Fatal(err)
			}
			if strings.Contains(send.String(), `"behavior":"allow"`) != (action == "allow") || strings.Contains(send.String(), `"behavior":"deny"`) != (action == "deny") {
				t.Fatal(send.String())
			}
		})
	}
}

type streamTransport struct{ url string }

func (s streamTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Host = strings.TrimPrefix(s.url, "http://")
	return http.DefaultTransport.RoundTrip(r)
}

func TestWindowsStreamRefusesMalformedQuestions(t *testing.T) {
	for _, line := range []string{
		strings.Replace(streamAsk, "can_use_tool", "other", 1),
		strings.Replace(streamAsk, `"Write"`, `"Write","tool_name":"Read"`, 1),
		strings.Replace(streamAsk, `"report"`, `"report","path":"another"`, 1),
		strings.Replace(streamAsk, "report", strings.Repeat("a", maxPermissionInput), 1),
		strings.Replace(streamSuccess, "s1", "s2", 1),
		`{"type":"control_cancel_request"}`,
		strings.Repeat("a", NodeMaxEventsReply+1),
	} {
		var sent bytes.Buffer
		_, err := new(Worker).claudeStream(t.Context(), &Turn{spec: TurnSpec{Session: "s1"}}, &sent, strings.NewReader(line), func(string) error { t.Fatal("question reached owner"); return nil })
		if !errors.Is(err, errStream) || strings.Contains(sent.String(), "control_response") {
			t.Fatal(err)
		}
	}
}

func TestWindowsStreamRefusesFileToolsOnTheNodesStateWithoutAsking(t *testing.T) {
	state := t.TempDir()
	work := filepath.Join(state, "work", "key", "c5")
	secret := filepath.Join(state, "cli", "claude", "credentials")
	for _, dir := range []string{work, filepath.Dir(secret)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(work, "notes.txt")
	cases := []struct {
		name, tool, input string
		asked             bool
	}{
		{"read of the credential", "Read", `{"file_path":` + quote(secret) + `}`, false},
		{"relative path out of the folder", "Read", `{"file_path":` + quote(filepath.Join("..", "..", "cli", "claude", "credentials")) + `}`, false},
		{"glob over the state", "Glob", `{"pattern":` + quote(filepath.Join(state, "cli", "**")) + `}`, false},
		{"grep path in the state", "Grep", `{"path":` + quote(state) + `,"pattern":"x"}`, false},
		{"write to the state", "Write", `{"file_path":` + quote(filepath.Join(state, "bin", "taskto.exe")) + `}`, false},
		{"a path that is not a string", "Read", `{"file_path":["x"]}`, false},
		{"read inside the conversation folder", "Read", `{"file_path":` + quote(inside) + `}`, true},
		{"relative path in the folder", "Read", `{"file_path":"notes.txt"}`, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := cliowner.Account{User: 1, Identity: strings.Repeat("1", 32)}
			f, err := os.Open(work)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			turn := &Turn{work: f, dir: work, acct: account{id: a.Identity, user: a.User}, spec: TurnSpec{ID: "turn", User: 1, CLI: Claude, Session: "s1", Conversation: 5}, ended: make(chan struct{}), changed: make(chan struct{})}
			w := &Worker{cfg: Config{AskTimeout: 50 * time.Millisecond}, node: &nodeState{denied: state, bound: &nodePair{User: 1, Identity: a.Identity}}, accounts: map[string]accountRecord{a.Identity: {User: 1}}, turns: map[string]*Turn{"turn": turn}}
			ask := `{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"` + c.tool + `","input":` + c.input + `}}`
			var events []string
			var send bytes.Buffer
			_, err = w.claudeStream(t.Context(), turn, &send, strings.NewReader(ask+"\n"+streamSuccess), func(event string) error {
				events = append(events, event)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			asked := slices.Contains(events, "ask-read") || slices.Contains(events, "ask-edit")
			if asked != c.asked {
				t.Fatalf("asked %v, want %v: %v", asked, c.asked, events)
			}
			if !c.asked && (!slices.Contains(events, "permission-denied") || !strings.Contains(send.String(), `"behavior":"deny"`)) {
				t.Fatalf("not refused: %v %s", events, send.String())
			}
		})
	}
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
