package opencodeacp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

const guard = 10 * time.Second

type scriptedWriter struct {
	calls atomic.Int64
	msgs  chan message
	fail  error
	enter func(message)
}

func (w *scriptedWriter) Write(p []byte) (int, error) {
	w.calls.Add(1)
	var msg message
	if err := json.Unmarshal(p, &msg); err != nil {
		return 0, err
	}
	if w.enter != nil {
		w.enter(msg)
	}
	if w.fail != nil && msg.Method == "" {
		return 0, w.fail
	}
	w.msgs <- msg
	return len(p), nil
}

type outcome struct {
	result Result
	err    error
}

type peer struct {
	t      *testing.T
	stdout *io.PipeWriter
	w      *scriptedWriter
	x      *exchange
	cancel context.CancelFunc
	done   chan outcome
	probes int
	fed    int64
	reads  *atomic.Int64
}

type tracedReader struct {
	r     io.Reader
	reads *atomic.Int64
}

func (t tracedReader) Read(p []byte) (int, error) {
	t.reads.Add(1)
	return t.r.Read(p)
}

func (p *peer) feed(lines ...string) {
	p.t.Helper()
	for _, l := range lines {
		p.fed += int64(len(l)) + 1
		wrote := make(chan error, 1)
		go func() {
			_, err := io.WriteString(p.stdout, l+"\n")
			wrote <- err
		}()
		select {
		case err := <-wrote:
			if err != nil {
				p.t.Fatalf("feeding %.60s: %v", l, err)
			}
		case <-time.After(guard):
			_ = p.stdout.Close()
			p.t.Fatalf("the exchange did not read %.60s", l)
		}
	}
}

func (p *peer) next() message {
	p.t.Helper()
	select {
	case m := <-p.w.msgs:
		return m
	case <-time.After(guard):
		p.t.Fatal("the exchange wrote nothing")
	}
	return message{}
}

func (p *peer) settle() {
	p.t.Helper()
	p.probes++
	id := fmt.Sprintf(`"probe-%d"`, p.probes)
	p.feed(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":"probe","params":{}}`, id))
	if m := p.next(); string(m.ID) != id {
		p.t.Fatalf("probe reply = %+v", m)
	}
}

func (p *peer) expect(id, option string) {
	p.t.Helper()
	wantReply(p.t, p.next(), id, option)
	p.settle()
}

func (p *peer) finish() outcome {
	p.t.Helper()
	select {
	case o := <-p.done:
		return o
	case <-time.After(guard):
		p.t.Fatal("the exchange did not end")
	}
	return outcome{}
}

func (p *peer) readEverythingFed() {
	p.t.Helper()
	deadline := time.Now().Add(guard)
	for p.x.received.Load() < p.fed {
		if time.Now().After(deadline) {
			p.t.Fatalf("the reader took %d bytes, want %d", p.x.received.Load(), p.fed)
		}
		runtime.Gosched()
	}
}

func startPrompt(t *testing.T, turn Turn, h Handler, w *scriptedWriter) *peer {
	t.Helper()
	if w == nil {
		w = &scriptedWriter{}
	}
	w.msgs = make(chan message, 64)
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	reads := new(atomic.Int64)
	x := newExchange(tracedReader{pr, reads}, w, h)
	x.session = "ses_test"
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	p := &peer{t: t, stdout: pw, w: w, x: x, cancel: cancel, done: make(chan outcome, 1), reads: reads}
	go func() {
		r, err := x.prompt(ctx, turn)
		p.done <- outcome{r, err}
	}()
	if m := p.next(); m.Method != "session/prompt" {
		t.Fatalf("first message = %+v", m)
	}
	return p
}

func checked() Turn { return Turn{CheckApprovals: true} }

func update(id, status, kind string) string {
	k := ""
	if kind != "" {
		k = fmt.Sprintf(`,"kind":%q`, kind)
	}
	return fmt.Sprintf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_test","update":{"sessionUpdate":"tool_call_update","toolCallId":%q,"status":%q%s}}}`, id, status, k)
}

func perm(rpc, id, kind string, options ...string) string {
	if options == nil {
		options = []string{"allow", "deny"}
	}
	list := ""
	for i, o := range options {
		k := map[string]string{"allow": "allow_once", "deny": "reject_once", "always": "allow_always"}[o]
		if i > 0 {
			list += ","
		}
		list += fmt.Sprintf(`{"optionId":%q,"kind":%q}`, id+"-"+o, k)
	}
	k := ""
	if kind != "" {
		k = fmt.Sprintf(`,"kind":%q`, kind)
	}
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":"session/request_permission","params":{"sessionId":"ses_test","toolCall":{"toolCallId":%q%s},"options":[%s]}}`, rpc, id, k, list)
}

const endTurn = `{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`

func yes(ToolCall) func(context.Context) bool { return func(context.Context) bool { return true } }

func wantReply(t *testing.T, m message, id, option string) {
	t.Helper()
	want := fmt.Sprintf(`{"outcome":{"optionId":%q,"outcome":"selected"}}`, option)
	if option == "" {
		want = `{"outcome":{"outcome":"cancelled"}}`
	}
	if string(m.ID) != id || string(m.Result) != want {
		t.Fatalf("reply = id %s %s, want id %s %s", m.ID, m.Result, id, want)
	}
}

func isBypass(err error) bool { return errors.Is(err, ErrApprovalBypass) }
