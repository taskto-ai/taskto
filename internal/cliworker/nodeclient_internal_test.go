package cliworker

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

func nodeIdentity() string { return hex.EncodeToString(bytes.Repeat([]byte{0xab}, 16)) }

func nodeAccount() cliowner.Account { return cliowner.Account{User: 7, Identity: nodeIdentity()} }

func nodeClient(t *testing.T, h http.Handler) *Remote {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	tr := &http.Transport{DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
		if strings.HasPrefix(target, "node:") {
			target = addr
		}
		return (&net.Dialer{}).DialContext(ctx, network, target)
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return NewRemoteWith(&http.Client{Transport: tr})
}

func writeJSON(rw http.ResponseWriter, status int, body string) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_, _ = rw.Write([]byte(body))
}

func validHealth() string {
	return `{"version":"1.2.3","protocol":1,"os":"darwin","arch":"arm64","boot":"boot-1","clis":{"claude":{"found":true,"version":"2.0.0"}},"allow_unprompted":false}`
}

func TestStrictClientAcceptsAValidReplyAndSendsTheIdentity(t *testing.T) {
	var identity atomic.Value
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		identity.Store(r.Header.Get(identityHeader))
		if r.URL.Path == "/health" {
			writeJSON(rw, 200, validHealth())
			return
		}
		writeJSON(rw, 200, `{"turns":[{"id":"t1","over":true}]}`)
	}))
	h, err := c.NodeHealth(context.Background())
	if err != nil || !h.CLIs[Claude].Found || h.Boot != "boot-1" {
		t.Fatalf("health = %+v %v", h, err)
	}
	turns, err := c.NodeTurns(context.Background(), nodeAccount())
	if err != nil || len(turns) != 1 || !turns[0].Over || identity.Load() != nodeIdentity() {
		t.Fatalf("turns = %+v %v identity = %v", turns, err, identity.Load())
	}
}

func TestStrictClientRefusesWhatItShouldNotRead(t *testing.T) {
	big := strings.Repeat("x", NodeMaxHealthReply)
	cases := map[string]struct {
		status int
		body   string
		want   error
	}{
		"oversized reply":       {200, `{"version":"` + big + `"}`, ErrReplyTooLarge},
		"unknown field":         {200, strings.Replace(validHealth(), `"protocol":1`, `"protocol":1,"extra":true`, 1), ErrBadReply},
		"duplicate key":         {200, strings.Replace(validHealth(), `"protocol":1`, `"protocol":1,"protocol":2`, 1), ErrBadReply},
		"case variant key":      {200, strings.Replace(validHealth(), `"protocol":1`, `"protocol":1,"Protocol":2`, 1), ErrBadReply},
		"trailing data":         {200, validHealth() + ` {}`, ErrBadReply},
		"trailing garbage":      {200, validHealth() + `x`, ErrBadReply},
		"two values":            {200, validHealth() + validHealth(), ErrBadReply},
		"folded duplicate key":  {200, strings.Replace(validHealth(), `"os":"darwin"`, `"os":"darwin","o\u017f":"linux"`, 1), ErrBadReply},
		"empty":                 {200, ``, ErrBadReply},
		"invalid content":       {200, strings.Replace(validHealth(), `"protocol":1`, `"protocol":0`, 1), ErrBadReply},
		"unknown cli":           {200, strings.Replace(validHealth(), `"claude"`, `"opencode"`, 1), ErrBadReply},
		"oversized error":       {500, `{"error":"` + strings.Repeat("y", NodeMaxErrorReply) + `"}`, ErrReplyTooLarge},
		"error unknown field":   {500, `{"error":"x","stack":"y"}`, ErrBadReply},
		"error trailing data":   {500, `{"error":"x"} {}`, ErrBadReply},
		"error duplicate field": {500, `{"error":"x","error":"y"}`, ErrBadReply},
		"not modified":          {304, ``, ErrRedirect},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				writeJSON(rw, tc.status, tc.body)
			}))
			_, err := c.NodeHealth(context.Background())
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestStrictClientMapsAKnownErrorCodeAndSaysNothingElse(t *testing.T) {
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/turns/missing" {
			writeJSON(rw, 404, `{"error":"unknown turn"}`)
			return
		}
		writeJSON(rw, 409, `{"error":"private words","code":"turn_clash"}`)
	}))
	if _, err := c.NodeTurn(context.Background(), nodeAccount(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := c.NodeTurn(context.Background(), nodeAccount(), "t1"); !errors.Is(err, ErrTurnClash) || strings.Contains(err.Error(), "private") {
		t.Fatalf("clash: %v", err)
	}
	c = nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		writeJSON(rw, 500, `{"error":"words the node chose"}`)
	}))
	if _, err := c.NodeTurn(context.Background(), nodeAccount(), "t1"); err == nil || strings.Contains(err.Error(), "words the node chose") {
		t.Fatalf("a node's own words reached the error: %v", err)
	}
}

func TestStrictClientNeverFollowsARedirect(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		writeJSON(rw, 200, validHealth())
	}))
	defer target.Close()
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, target.URL+"/health", http.StatusFound)
	}))
	if _, err := c.NodeHealth(context.Background()); !errors.Is(err, ErrRedirect) || !errors.Is(err, ErrBadReply) {
		t.Fatalf("err = %v", err)
	}
	if hits.Load() != 0 {
		t.Fatal("the redirect was followed")
	}
}

func TestStrictClientGivesEveryCallADeadline(t *testing.T) {
	saved := defaultLimit
	defaultLimit.timeout = 50 * time.Millisecond
	defer func() { defaultLimit = saved }()
	release := make(chan struct{})
	c := nodeClient(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer close(release)
	start := time.Now()
	_, err := c.NodeTurn(context.Background(), nodeAccount(), "t1")
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(start))
	}
}

func TestStrictClientNeverSendsAnOversizedBody(t *testing.T) {
	var hits atomic.Int32
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		writeJSON(rw, 200, `{}`)
	}))
	err := c.doLimit(context.Background(), nodeAccount(), http.MethodPost, "/turns", map[string]string{"k": strings.Repeat("z", 100)}, nil, defaultLimit, 50)
	if !errors.Is(err, ErrRequestTooLarge) || hits.Load() != 0 {
		t.Fatalf("err = %v hits = %d", err, hits.Load())
	}
}

func TestTurnRepliesMustNameTheTurnAndUserAsked(t *testing.T) {
	reply := func(id string, user int) string {
		return fmt.Sprintf(`{"id":%q,"user":%d,"conversation":9,"cli":"claude","over":false}`, id, user)
	}
	for name, tc := range map[string]struct {
		body string
		ok   bool
	}{
		"right":           {reply("t1", 7), true},
		"another turn":    {reply("t2", 7), false},
		"another user":    {reply("t1", 8), false},
		"no conversation": {`{"id":"t1","user":7,"conversation":0,"cli":"claude","over":false}`, false},
		"opencode":        {`{"id":"t1","user":7,"conversation":9,"cli":"opencode","over":false}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { writeJSON(rw, 200, tc.body) }))
			info, err := c.NodeTurn(context.Background(), nodeAccount(), "t1")
			if (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrBadReply)) {
				t.Fatalf("info = %+v err = %v", info, err)
			}
		})
	}
}

func TestTurnListAndPermissionsAreBounded(t *testing.T) {
	var turns []string
	for i := 0; i <= NodeMaxListed; i++ {
		turns = append(turns, fmt.Sprintf(`{"id":"t%d","over":false}`, i))
	}
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/permissions") {
			writeJSON(rw, 200, `{"requests":[`+strings.Repeat(`{"id":"q","turn":"t1","cli":"claude","tool":"Bash","asked_at":"2026-01-01T00:00:00Z"},`, NodeMaxListed+1)+`{"id":"z","turn":"t1","cli":"claude","tool":"Bash","asked_at":"2026-01-01T00:00:00Z"}]}`)
			return
		}
		writeJSON(rw, 200, `{"turns":[`+strings.Join(turns, ",")+`]}`)
	}))
	if _, err := c.NodeTurns(context.Background(), nodeAccount()); !errors.Is(err, ErrBadReply) {
		t.Fatalf("turns: %v", err)
	}
	if _, err := c.NodePermissions(context.Background(), nodeAccount(), 9); !errors.Is(err, ErrBadReply) {
		t.Fatalf("permissions: %v", err)
	}
}

func TestNodeQuestionsNeverShadowAServerApprovalAndCollapseDuplicates(t *testing.T) {
	asked := time.Now()
	in := []PermissionRequest{
		{ID: "na_0123", Turn: "t1", CLI: Claude, Tool: "Bash", AskedAt: asked},
		{ID: "q1", Turn: "t1", CLI: Claude, Tool: "Bash", Input: "first", AskedAt: asked},
		{ID: "q1", Turn: "t1", CLI: Claude, Tool: "Bash", Input: "second", AskedAt: asked},
		{ID: "q2", Turn: "t1", CLI: Claude, Tool: "Bash", AskedAt: asked},
	}
	out, err := CleanNodePermissions(in)
	if err != nil || len(out) != 2 || out[0].Input != "first" || out[1].ID != "q2" {
		t.Fatalf("out = %+v %v", out, err)
	}
	if _, err := CleanNodePermissions([]PermissionRequest{{ID: "", Turn: "t1"}}); !errors.Is(err, ErrBadReply) {
		t.Fatalf("an empty id: %v", err)
	}
}

func TestNodeQuestionsRefuseAnUnknownActionKind(t *testing.T) {
	good := []PermissionRequest{{ID: "q1", Turn: "t1", CLI: OpenCode, Tool: "Run a tool", Kind: ActionCommand}}
	if out, err := CleanNodePermissions(good); err != nil || out[0].Kind != ActionCommand {
		t.Fatalf("a known kind: %+v %v", out, err)
	}
	bad := []PermissionRequest{{ID: "q1", Turn: "t1", CLI: OpenCode, Tool: "x", Kind: "rm -rf"}}
	if _, err := CleanNodePermissions(bad); !errors.Is(err, ErrBadReply) {
		t.Fatalf("an unknown kind: %v", err)
	}
}

func validSpec() NodeTurnSpec {
	return NodeTurnSpec{
		ID: "c7-1", User: 7, Identity: nodeIdentity(), CLI: Claude, Conversation: 7,
		Session: "sess-1", FallbackSession: "sess-2", Prompt: "hi", TTLMillis: int64(DefaultTurnTimeout / time.Millisecond),
	}
}

func TestNodeTurnSpecCheck(t *testing.T) {
	if err := validSpec().Check(); err != nil {
		t.Fatal(err)
	}
	codex := validSpec()
	codex.CLI, codex.Session, codex.FallbackSession = Codex, "", ""
	if err := codex.Check(); err != nil {
		t.Fatalf("codex: %v", err)
	}
	for name, mutate := range map[string]func(*NodeTurnSpec){
		"opencode":         func(s *NodeTurnSpec) { s.CLI = OpenCode },
		"shared slot":      func(s *NodeTurnSpec) { s.Slot = "s12" },
		"no ttl":           func(s *NodeTurnSpec) { s.TTLMillis = 0 },
		"negative ttl":     func(s *NodeTurnSpec) { s.TTLMillis = -1 },
		"ttl overflow":     func(s *NodeTurnSpec) { s.TTLMillis = 1<<63 - 1 },
		"ttl too long":     func(s *NodeTurnSpec) { s.TTLMillis = int64(MaxTurnTTL/time.Millisecond) + 1 },
		"codex fallback":   func(s *NodeTurnSpec) { s.CLI, s.Session, s.FallbackSession = Codex, "", "sess-2" },
		"same fallback":    func(s *NodeTurnSpec) { s.FallbackSession = s.Session },
		"bad fallback":     func(s *NodeTurnSpec) { s.FallbackSession = "has space" },
		"bad tools token":  func(s *NodeTurnSpec) { s.ToolsToken = "short" },
		"long tools token": func(s *NodeTurnSpec) { s.ToolsToken = strings.Repeat("a", maxToolsToken+1) },
		"no identity":      func(s *NodeTurnSpec) { s.Identity = "" },
		"bad permissions":  func(s *NodeTurnSpec) { s.Permissions = "everything" },
		"oversized prompt": func(s *NodeTurnSpec) { s.Prompt = strings.Repeat("p", maxPrompt+1) },
		"no conversation":  func(s *NodeTurnSpec) { s.Conversation = 0 },
		"bad turn id":      func(s *NodeTurnSpec) { s.ID = "../x" },
	} {
		t.Run(name, func(t *testing.T) {
			s := validSpec()
			mutate(&s)
			if err := s.Check(); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	s := validSpec()
	s.ToolsToken = strings.Repeat("t", 40)
	if err := s.Check(); err != nil {
		t.Fatalf("tools token: %v", err)
	}
}

func TestNodeTurnSpecHasNoFieldForWhatANodeMustNeverGet(t *testing.T) {
	good := `{"id":"c7-1","user":7,"identity":"` + nodeIdentity() + `","cli":"claude","conversation":7,"prompt":"hi","ttl_ms":1000}`
	var spec NodeTurnSpec
	if err := DecodeStrict(strings.NewReader(good), NodeMaxStartBody, &spec); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"proxy":{"url":"http://x","token":"t"}`, `"boot":"b"`, `"installation":"i"`, `"tools":{"url":"http://x"}`, `"workdir":"/"`} {
		body := strings.Replace(good, `"ttl_ms":1000`, `"ttl_ms":1000,`+field, 1)
		var s NodeTurnSpec
		if err := DecodeStrict(strings.NewReader(body), NodeMaxStartBody, &s); !errors.Is(err, ErrBadReply) {
			t.Fatalf("%s: err = %v", field, err)
		}
	}
	if err := DecodeStrict(strings.NewReader(good), int64(len(good)-1), &spec); !errors.Is(err, ErrReplyTooLarge) {
		t.Fatalf("a cap one byte short: %v", err)
	}
}

func TestStartNodeTurnSendsOnlyAValidSpecAndOnlyItsFields(t *testing.T) {
	var body atomic.Value
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r.Body)
		body.Store(buf.String())
		writeJSON(rw, 200, `{"attached":true}`)
	}))
	bad := validSpec()
	bad.CLI = OpenCode
	if _, err := c.StartNodeTurn(context.Background(), bad); err == nil || body.Load() != nil {
		t.Fatalf("an invalid spec was sent: %v", err)
	}
	attached, err := c.StartNodeTurn(context.Background(), validSpec())
	if err != nil || !attached {
		t.Fatalf("attached = %v %v", attached, err)
	}
	var echoed NodeTurnSpec
	if err := DecodeStrict(strings.NewReader(body.Load().(string)), NodeMaxStartBody, &echoed); err != nil || echoed != validSpec() {
		t.Fatalf("body = %v %v", body.Load(), err)
	}
}

func TestStopReply(t *testing.T) {
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		writeJSON(rw, 200, `{"over":true}`)
	}))
	over, err := c.StopNodeTurn(context.Background(), nodeAccount(), "t1")
	if err != nil || !over {
		t.Fatalf("stop = %v %v", over, err)
	}
}

func TestASuccessWithABodyWhereNoneIsExpectedIsRefused(t *testing.T) {
	for name, body := range map[string]string{"json": `{"ok":true}`, "garbage": `not json`, "large": strings.Repeat("a", NodeMaxSmallReply+1)} {
		t.Run(name, func(t *testing.T) {
			c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { writeJSON(rw, 200, body) }))
			err := c.NodeAnswer(context.Background(), nodeAccount(), 7, "q", true)
			if !errors.Is(err, ErrBadReply) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestANodesQuestionNeverCarriesAnApprovalsClassOrExpiry(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	in := []PermissionRequest{{ID: "q1", Turn: "t1", CLI: OpenCode, Tool: "Bash", Class: "write", ExpiresAt: &past}}
	out, err := CleanNodePermissions(in)
	if err != nil || len(out) != 1 || out[0].Class != "" || out[0].ExpiresAt != nil {
		t.Fatalf("a node's question kept the server's approval fields: %+v %v", out, err)
	}
}
