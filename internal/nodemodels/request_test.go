package nodemodels

import (
	"strings"
	"testing"
)

const everyField = `{"model":"llama3.2:latest","messages":[` +
	`{"role":"system","content":"<be> & brief"},` +
	`{"role":"user","content":[{"type":"text","text":"what is this"},{"type":"image_url","image_url":{"url":"data:image/png;base64,aGVsbG8="}}]},` +
	`{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{}"}}],"reasoning":"hm"},` +
	`{"role":"tool","content":"text","tool_call_id":"c1"}],` +
	`"tools":[{"type":"function","function":{"name":"read","description":"reads","parameters":{"type":"object","properties":{"a":{"$ref":"#/$defs/a"}}},"strict":false}}],` +
	`"stream":true,"stream_options":{"include_usage":true},"max_tokens":100,"temperature":0.5,"top_p":0.9,"stop":["a"],"seed":1,` +
	`"response_format":{"type":"json_schema","json_schema":{"name":"s","schema":{"type":"object"},"strict":true}}}`

func TestEveryFieldOfTheClosedListArrivesUnchanged(t *testing.T) {
	f, r := ollamaRig(t)
	if g := r.chat(everyField); g.status != 200 || g.err != nil {
		t.Fatalf("%+v", g)
	}
	calls := f.saw()
	if last := calls[len(calls)-1]; last.path != chatPath || last.body != everyField {
		t.Fatalf("the program saw %s\n%s", last.path, last.body)
	}
}

func TestARequestOutsideTheClosedListIsRefusedBeforeTheProgramIsAsked(t *testing.T) {
	f, r := ollamaRig(t)
	with := func(field string) string { return strings.TrimSuffix(hello, "}") + "," + field + "}" }
	message := func(m string) string { return `{"model":"llama3.2:latest","messages":[` + m + `]}` }
	image := func(url string) string {
		return message(`{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + url + `"}}]}`)
	}
	schema := func(s string) string {
		return with(`"tools":[{"type":"function","function":{"name":"a","parameters":` + s + `}}]`)
	}
	for name, body := range map[string]string{
		"empty": "", "null": "null", "list": "[]", "two values": hello + hello, "not JSON": "{", "not text": "\xff",
		"no model": `{"messages":[{"role":"user","content":"hi"}]}`, "no messages": `{"model":"llama3.2:latest","messages":[]}`,
		"unknown field": with(`"options":{"num_ctx":9}`), "another case": with(`"Stream":true`), "a field twice": with(`"model":"other"`),
		"address": with(`"address":"192.0.2.1:80"`), "host": with(`"host":"192.0.2.1"`), "port": with(`"port":80`), "path": with(`"path":"/api/pull"`), "url": with(`"base_url":"http://192.0.2.1"`),
		"headers": with(`"headers":{"a":"b"}`), "store": with(`"store":true`), "keep alive": with(`"keep_alive":-1`), "tool servers": with(`"integrations":[]`),
		"no stream": with(`"stream":false`), "no tokens": with(`"max_tokens":0`), "hot": with(`"temperature":3`), "top": with(`"top_p":2`),
		"stops": with(`"stop":["` + strings.Repeat(`a","`, maxStops) + `b"]`), "format": with(`"response_format":{"type":"grammar"}`),
		"stream option":   with(`"stream_options":{"include_usage":true,"x":1}`),
		"role":            message(`{"role":"developer","content":"x"}`),
		"message field":   message(`{"role":"user","content":"x","images":["a"]}`),
		"part":            message(`{"role":"user","content":[{"type":"file","text":"x"}]}`),
		"part field":      message(`{"role":"user","content":[{"type":"text","text":"x","file":"/etc/passwd"}]}`),
		"two in a part":   message(`{"role":"user","content":[{"type":"text","text":"x","image_url":{"url":"data:image/png;base64,aA=="}}]}`),
		"calls of a user": message(`{"role":"user","content":"x","tool_calls":[{"id":"a","type":"function","function":{"name":"a","arguments":""}}]}`),
		"call of nothing": message(`{"role":"tool","content":"x"}`),
		"tool kind":       with(`"tools":[{"type":"mcp","function":{"name":"a"}}]`),
		"tool server":     with(`"tools":[{"type":"function","server_url":"http://192.0.2.1","function":{"name":"a"}}]`),
		"http image":      image("http://192.0.2.1/a.png"), "https image": image("https://192.0.2.1/a.png"), "file image": image("file:///etc/passwd"), "path image": image("/etc/passwda"),
		"svg image": image("data:image/svg+xml;base64,aA=="), "not base64": image("data:image/png;base64,http://192.0.2.1"), "empty image": image("data:image/png;base64,"),
		"image detail":  message(`{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,aA==","detail":"low"}}]}`),
		"schema to web": schema(`{"properties":{"a":[{"$ref":"http://192.0.2.1/s"}]}}`), "schema to file": schema(`{"$ref":"/etc/passwd"}`), "schema list": schema(`[]`),
	} {
		r.refuses(name, r.chat(body), 400, "invalid")
	}
	if calls := f.saw(); len(calls) != 0 {
		t.Fatalf("the program was asked %v", calls)
	}
}

func TestARequestOverTheLimitIsRefused(t *testing.T) {
	f := startFake(t)
	limits := quickLimits()
	limits.Request = int64(len(hello))
	r := newRig(t, Declared{Program: Ollama, Address: f.address()}, limits)
	if g := r.chat(hello); g.status != 200 {
		t.Fatalf("a request at the limit: %+v", g)
	}
	asked := len(f.saw())
	r.refuses("one byte over", r.chat(hello+" "), 413, "too_large")
	if len(f.saw()) != asked {
		t.Fatal("the program was asked")
	}
}
