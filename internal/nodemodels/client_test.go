package nodemodels

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type toServer struct {
	base *url.URL
	next http.RoundTripper
}

func (s toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = s.base.Scheme, s.base.Host
	r.Header.Set(IdentityHeader, testIdentity)
	return s.next.RoundTrip(r)
}

func clientOf(t *testing.T, address string, limits Limits) *Client {
	t.Helper()
	base, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	return NewClient(toServer{base, http.DefaultTransport}, 7, limits)
}

func fakeNode(t *testing.T, reply http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(reply)
	t.Cleanup(srv.Close)
	return srv.URL
}

func chatOf(t *testing.T, body string) Chat {
	t.Helper()
	chat, err := ParseChat(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return chat
}

func collect(ctx context.Context, c *Client, chat Chat) (string, error) {
	var out strings.Builder
	err := c.Chat(ctx, chat, func(data []byte) error {
		out.Write(data)
		out.WriteByte('\n')
		return nil
	})
	return out.String(), err
}

const finished = `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`

func TestTheClientReadsTheComputersListAndReply(t *testing.T) {
	f, r := ollamaRig(t)
	c := clientOf(t, r.srv.URL, ClientLimits)
	list, err := c.List(t.Context())
	if err != nil || list.Program != Ollama || len(list.Models) == 0 || list.Models[0].ID != "llama3.2:latest" || *list.Models[0].Context != 8192 {
		t.Fatalf("%+v %v", list, err)
	}
	f.chats(stream(`data: {"id":"x","system_fingerprint":"private","choices":[{"index":0,"delta":{"role":"assistant","content":"hel","extra":1},"logprobs":{}}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"read_doc","arguments":"{}"}}]}}]}`,
		finished, `data: {"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`, "data: [DONE]"))
	got, err := collect(t.Context(), c, chatOf(t, hello))
	want := `{"choices":[{"index":0,"delta":{"role":"assistant","content":"hel"},"finish_reason":null}]}
{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"read_doc","arguments":"{}"}}]},"finish_reason":null}]}
{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}
{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}
`
	if err != nil || got != want {
		t.Fatalf("%v\n%s", err, got)
	}
}

func TestUnreportedCountsAreLeftOutOfAReply(t *testing.T) {
	for _, usage := range []string{`{}`, `{"prompt_tokens":3}`, `{"prompt_tokens":-1,"completion_tokens":2}`, `null`, `{"prompt_tokens":3,"completion_tokens":null}`} {
		got, _, err := rebuiltChunk([]byte(`{"choices":[],"usage":` + usage + `}`))
		if err != nil || string(got) != `{"choices":[]}` {
			t.Errorf("%s: %s %v", usage, got, err)
		}
	}
}

func TestTheClientRefusesAnUntrustedReply(t *testing.T) {
	limits := ClientLimits
	limits.Event, limits.Reply = 4<<10, 16<<10
	delta := func(d string) string { return `data: {"choices":[{"index":0,"delta":` + d + `}]}` }
	for name, tc := range map[string]struct {
		reply http.HandlerFunc
		want  error
	}{
		"another content type": {say(200, "application/json", `{}`), ErrBadNode},
		"no JSON":              {stream("data: {", "data: [DONE]"), ErrBadNode},
		"another line":         {stream("id: 1", finished, "data: [DONE]"), ErrBadNode},
		"two choices":          {stream(`data: {"choices":[{"index":0,"delta":{}},{"index":1,"delta":{}}]}`, finished, "data: [DONE]"), ErrBadNode},
		"another index":        {stream(`data: {"choices":[{"index":1,"delta":{}}]}`, finished, "data: [DONE]"), ErrBadNode},
		"another role":         {stream(delta(`{"role":"system","content":"x"}`), finished, "data: [DONE]"), ErrBadNode},
		"another call type":    {stream(delta(`{"tool_calls":[{"index":0,"type":"shell"}]}`), finished, "data: [DONE]"), ErrBadNode},
		"a call's index":       {stream(delta(`{"tool_calls":[{"index":-1}]}`), finished, "data: [DONE]"), ErrBadNode},
		"another finish":       {stream(`data: {"choices":[{"index":0,"delta":{},"finish_reason":"elsewhere"}]}`, "data: [DONE]"), ErrBadNode},
		"an error":             {stream(`data: {"error":{"message":"private words"}}`), ErrBadNode},
		"text of another type": {stream(delta(`{"content":{"a":1}}`), finished, "data: [DONE]"), ErrBadNode},
		"an end with no word":  {stream(word("x"), "data: [DONE]"), ErrBadNode},
		"no end":               {stream(word("x"), finished), ErrCut},
		"nothing":              {stream(), ErrCut},
		"a long event":         {stream(word(strings.Repeat("a", 5<<10)), finished, "data: [DONE]"), errLong},
		"a long reply":         {stream(strings.Repeat(word(strings.Repeat("a", 1<<10))+"\n\n", 20), finished, "data: [DONE]"), errLong},
		"a redirect":           {func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/models/users/7", http.StatusFound) }, ErrBadNode},
		"an unknown code":      {say(409, "application/json", `{"error":"x","code":"elsewhere"}`), ErrBadNode},
		"another status":       {say(500, "application/json", `{"error":"x","code":"paused"}`), ErrBadNode},
		"an unknown field":     {say(409, "application/json", `{"error":"x","code":"paused","url":"http://192.0.2.1"}`), ErrBadNode},
		"a long refusal":       {say(409, "application/json", `{"code":"paused","error":"`+strings.Repeat("a", 5<<10)+`"}`), ErrBadNode},
		"an older node":        {say(404, "application/json", `{"error":"not found","code":"not_found"}`), ErrUnsupported},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := collect(t.Context(), clientOf(t, fakeNode(t, tc.reply), limits), chatOf(t, hello)); !errors.Is(err, tc.want) {
				t.Errorf("%v, want %v", err, tc.want)
			}
		})
	}
}

func TestTheClientRefusesAnUntrustedList(t *testing.T) {
	model := func(fields string) string { return `{"program":"ollama","models":[{` + fields + `}]}` }
	good := `"id":"a","name":"a","context":null,"context_max":null,"tools":null,"images":null`
	for name, body := range map[string]string{
		"another program":  strings.Replace(model(good), "ollama", "elsewhere", 1),
		"no list":          `{"program":"ollama","models":null}`,
		"the same twice":   `{"program":"ollama","models":[{` + good + `},{` + good + `}]}`,
		"no id":            model(strings.Replace(good, `"id":"a"`, `"id":""`, 1)),
		"a negative size":  model(strings.Replace(good, `"context":null`, `"context":-1`, 1)),
		"an address":       model(good + `,"url":"http://192.0.2.1"`),
		"text of controls": model(strings.Replace(good, `"name":"a"`, `"name":"a\u0000"`, 1)),
		"a second value":   model(good) + `{}`,
		"too much":         `{"program":"ollama","models":[]` + strings.Repeat(" ", 2<<20) + `}`,
	} {
		if list, err := clientOf(t, fakeNode(t, say(200, "application/json", body)), ClientLimits).List(t.Context()); !errors.Is(err, ErrBadNode) {
			t.Errorf("%s: %+v %v", name, list, err)
		}
	}
	if _, err := clientOf(t, fakeNode(t, say(200, "application/json", model(good))), ClientLimits).List(t.Context()); err != nil {
		t.Errorf("a good list: %v", err)
	}
}

func TestEveryCodeOfTheComputerIsKnownToTheClient(t *testing.T) {
	for _, r := range refusals {
		c := clientOf(t, fakeNode(t, say(r.status, "application/json", fmt.Sprintf(`{"error":"x","code":%q}`, r.code))), ClientLimits)
		if _, err := collect(t.Context(), c, chatOf(t, hello)); !errors.Is(err, r.err) || Code(err) != r.code {
			t.Errorf("%s: %v", r.code, err)
		}
	}
}

func TestTheClientEndsASlowReplyAndACancelledOne(t *testing.T) {
	left := make(chan struct{}, 2)
	address := fakeNode(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", eventStream)
		_, _ = io.WriteString(w, word("x")+"\n\n")
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
		left <- struct{}{}
	})
	limits := ClientLimits
	limits.Between = 50 * time.Millisecond
	if _, err := collect(t.Context(), clientOf(t, address, limits), chatOf(t, hello)); !errors.Is(err, errSlow) {
		t.Errorf("a silent reply: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	err := clientOf(t, address, ClientLimits).Chat(ctx, chatOf(t, hello), func([]byte) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled reply: %v", err)
	}
	for range 2 {
		select {
		case <-left:
		case <-time.After(soon):
			t.Fatal("the computer still answers")
		}
	}
}

func TestToolsNeedAModelAndAContextThatFitThem(t *testing.T) {
	yes, no, small, large := true, false, int64(MinToolContext-1), int64(MinToolContext)
	for _, tc := range []struct {
		m    Model
		want ToolsOff
	}{
		{Model{}, ToolsUnsupported},
		{Model{Tools: &no, Context: &large}, ToolsUnsupported},
		{Model{Tools: &yes}, ToolsContextUnknown},
		{Model{Tools: &yes, ContextMax: &small}, ToolsContextSmall},
		{Model{Tools: &yes, Context: &small, ContextMax: &large}, ToolsContextSmall},
		{Model{Tools: &yes, Context: &large, ContextMax: &large}, ToolsOn},
	} {
		if got := tc.m.ToolsOff(); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.m, got, tc.want)
		}
	}
}

func TestAContextSeenOnceIsRememberedWhileTheModelIsNotLoaded(t *testing.T) {
	seen, max, fresh := int64(40_000), int64(20_000), int64(8_000)
	before := List{Program: Ollama, Models: []Model{{ID: "a", Context: &seen}, {ID: "b", Context: &seen}, {ID: "c", Context: &seen}}}
	after := List{Program: Ollama, Models: []Model{{ID: "a"}, {ID: "b", ContextMax: &max}, {ID: "c", Context: &fresh}, {ID: "d"}}}.Remembering(before)
	for _, p := range []Program{LMStudio, Other} {
		if got := (List{Program: p, Models: []Model{{ID: "a"}}}).Remembering(before); got.Models[0].Context != nil {
			t.Errorf("%s has the context another program said", p)
		}
	}
	stated := List{Program: Other, Models: []Model{{ID: "a", Context: &seen}}}
	if got := (List{Program: Other, Models: []Model{{ID: "a"}}}).Remembering(stated); got.Models[0].Context != nil {
		t.Error("a context the person no longer states is kept")
	}
	if *after.Models[0].Context != seen || *after.Models[1].Context != max || *after.Models[2].Context != fresh || after.Models[3].Context != nil {
		t.Errorf("%+v", after)
	}
}
