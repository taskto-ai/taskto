package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
)

const nodeInstructions = `taskto.ai: the knowledge base (Markdown documents in spaces), the boards (cards in columns) and the personal apps of the workspace this conversation is in, as the user whose conversation it is, with exactly their access. Start with list_spaces: every other tool takes a space_id from it. Documents are read with read_doc and changed with write_doc, move_doc, delete_doc and restore_doc (doc_history lists a document's commits), passing the version read; cards are changed with the version last read. A change waits for the user's approval.`

type NodeAdmit func(ctx context.Context, name string, args json.RawMessage) (agenttools.Caller, error)

type admitKey struct{}

type approvalKey struct{}

type requestKey struct{}

const nodePageSize = 6

type NodeServer struct{ h http.Handler }

func ForNodes(version string, tools *agenttools.Service) *NodeServer {
	resolve := func(ctx context.Context, name string, args json.RawMessage) (agenttools.Caller, error) {
		admit, ok := ctx.Value(admitKey{}).(NodeAdmit)
		if !ok {
			return agenttools.Caller{}, errors.New("no admission")
		}
		c, err := admit(ctx, name, args)
		c.OnComputer = true
		return c, err
	}
	return &NodeServer{h: serve(version, nodeInstructions, tools, false, true, true, nodePageSize, resolve, func(next http.Handler) http.Handler { return next })}
}

func (n *NodeServer) Bind(admit NodeAdmit) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil || checkNodeMessage(body) != nil {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "this message is not accepted")
			return
		}
		body, err = canonicalJSON(body)
		approval, approvalOK := approvalHeader(r, body)
		if err != nil || !approvalOK {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "this message is not accepted")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		r.Header.Set("Accept", "application/json, text/event-stream")
		waiting := new(atomic.Bool)
		ctx := context.WithValue(context.WithValue(context.WithValue(r.Context(), admitKey{}, admit), approvalKey{}, waiting), requestKey{}, r.Context())
		if approval != "" {
			ctx = agenttools.WithApproval(ctx, approval)
		}
		reply := &bufferedReply{header: http.Header{}}
		n.h.ServeHTTP(reply, r.WithContext(ctx))
		status := reply.status
		if status == 0 {
			status = http.StatusOK
		}
		if status == http.StatusOK && waiting.Load() {
			status = http.StatusConflict
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(reply.body.Bytes())
	})
}

const approvalHeaderName = "X-Taskto-Approval"

func approvalHeader(r *http.Request, body []byte) (string, bool) {
	values := r.Header.Values(approvalHeaderName)
	if len(values) == 0 {
		return "", true
	}
	if len(values) != 1 || !validApproval(values[0]) {
		return "", false
	}
	var call struct {
		Method string `json:"method"`
	}
	if json.Unmarshal(body, &call) != nil || call.Method != "tools/call" {
		return "", false
	}
	return values[0], true
}

func validApproval(id string) bool {
	if len(id) != 35 || id[:3] != "na_" {
		return false
	}
	for i := 3; i < len(id); i++ {
		if c := id[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func canonicalJSON(body []byte) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(out.Bytes(), "\n"), nil
}

type bufferedReply struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *bufferedReply) Header() http.Header { return b.header }

func (b *bufferedReply) WriteHeader(code int) {
	if b.status == 0 {
		b.status = code
	}
}

func (b *bufferedReply) Write(p []byte) (int, error) {
	b.WriteHeader(http.StatusOK)
	return b.body.Write(p)
}

var errNodeMessage = errors.New("a message the paired computer's endpoint does not take")

const maxNodeDepth = 64

func checkNodeMessage(body []byte) error {
	if !utf8.Valid(body) {
		return errNodeMessage
	}
	d := json.NewDecoder(bytes.NewReader(body))
	if err := checkKeys(d, 0); err != nil {
		return err
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return errNodeMessage
	}
	for key := range envelope {
		switch key {
		case "jsonrpc", "id", "method", "params":
		default:
			return errNodeMessage
		}
	}
	var method string
	if json.Unmarshal(envelope["method"], &method) != nil {
		return errNodeMessage
	}
	id, hasID := envelope["id"]
	hasID = hasID && !bytes.Equal(bytes.TrimSpace(id), []byte("null"))
	switch method {
	case "notifications/initialized":
		if _, present := envelope["id"]; present {
			return errNodeMessage
		}
	case "initialize", "ping", "tools/list":
		if !hasID {
			return errNodeMessage
		}
	case "tools/call":
		if !hasID {
			return errNodeMessage
		}
		return checkCall(envelope["params"])
	default:
		return errNodeMessage
	}
	return nil
}

func checkCall(params json.RawMessage) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(params, &fields) != nil {
		return errNodeMessage
	}
	for key := range fields {
		switch key {
		case "name", "arguments", "_meta":
		default:
			return errNodeMessage
		}
	}
	var name string
	if json.Unmarshal(fields["name"], &name) != nil {
		return errNodeMessage
	}
	return nil
}

func foldKey(key string) string { return strings.ToLower(strings.ToUpper(key)) }

func checkKeys(d *json.Decoder, depth int) error {
	if depth > maxNodeDepth {
		return errNodeMessage
	}
	t, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := t.(json.Delim)
	if !ok {
		return nil
	}
	if delim == '[' {
		for d.More() {
			if err := checkKeys(d, depth+1); err != nil {
				return err
			}
		}
		_, err := d.Token()
		return err
	}
	seen := map[string]bool{}
	for d.More() {
		kt, err := d.Token()
		key, isKey := kt.(string)
		if err != nil || !isKey || seen[foldKey(key)] {
			return errNodeMessage
		}
		seen[foldKey(key)] = true
		if err := checkKeys(d, depth+1); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}

func withRequestEnd(ctx context.Context) (context.Context, context.CancelFunc) {
	request, ok := ctx.Value(requestKey{}).(context.Context)
	if !ok {
		return ctx, func() {}
	}
	bounded, cancel := context.WithCancelCause(ctx)
	if deadline, has := request.Deadline(); has {
		var stop context.CancelFunc
		bounded, stop = context.WithDeadline(bounded, deadline)
		prev := cancel
		cancel = func(err error) { stop(); prev(err) }
	}
	if err := request.Err(); err != nil {
		cancel(err)
	}
	release := afterRequest(request, func() { cancel(request.Err()) })
	return bounded, func() { release(); cancel(context.Canceled) }
}

var afterRequest = context.AfterFunc

func requestEnded(ctx context.Context) error {
	if request, ok := ctx.Value(requestKey{}).(context.Context); ok {
		return request.Err()
	}
	return nil
}
