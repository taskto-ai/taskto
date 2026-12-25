package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/deskterm"
)

const (
	terminalStartHeader = "X-Taskto-Start"
	terminalReplyLimit  = 4 << 10
	terminalListLimit   = 64
	terminalKindShell   = "shell"
	terminalKindSignIn  = "sign_in"
	terminalHome        = "home"
)

var (
	errTerminalOffline     = errors.New("the computer did not answer")
	errTerminalBadReply    = errors.New("the computer's answer was not valid")
	errTerminalUnsupported = errors.New("the computer has no terminals")

	remoteTerminalID = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

type terminalRefusal struct {
	code   string
	reason deskterm.Reason
}

func (e *terminalRefusal) Error() string { return "the computer refused: " + e.code }

var terminalRefusals = map[string]int{
	"invalid": http.StatusBadRequest, "terminals_off": http.StatusForbidden, "root": http.StatusForbidden,
	"not_found": http.StatusNotFound, "folder_gone": http.StatusNotFound, "sequence": http.StatusConflict,
	"cursor": http.StatusConflict, "limit": http.StatusConflict, "closed": http.StatusConflict, "busy": http.StatusConflict, "paused": http.StatusConflict, "unsafe_account": http.StatusConflict,
	"ended": http.StatusGone, "not_started": http.StatusInternalServerError, "failed": http.StatusInternalServerError,
	"kind_unsupported": http.StatusNotImplemented, "unsupported": http.StatusNotImplemented,
}

var terminalEndings = []deskterm.Reason{deskterm.Exited, deskterm.Closed, deskterm.Idle, deskterm.Expired, deskterm.Lost,
	deskterm.Off, deskterm.Lease, deskterm.NoGrant, deskterm.Removed}

type terminalWaits struct {
	list, call, output time.Duration
	renew, retry, lost time.Duration
}

var usualTerminalWaits = terminalWaits{
	list: 5 * time.Second, call: 15 * time.Second, output: 40 * time.Second,
	renew: 30 * time.Second, retry: 500 * time.Millisecond, lost: 2 * time.Minute,
}

type terminalClient struct {
	user  int64
	to    func() http.RoundTripper
	waits terminalWaits
}

type terminalCall struct {
	method, path string
	query        url.Values
	body         any
	raw          []byte
	want         int
	limit        int64
	optional     bool
}

func (c *terminalClient) do(ctx context.Context, wait time.Duration, call terminalCall) (http.Header, []byte, error) {
	to := c.to()
	if to == nil {
		return nil, nil, errTerminalOffline
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	target := "http://node/terminals" + call.path
	if call.query != nil {
		target += "?" + call.query.Encode()
	}
	data, contentType := call.raw, "application/octet-stream"
	if call.body != nil {
		var err error
		if data, err = json.Marshal(call.body); err != nil {
			return nil, nil, err
		}
		contentType = "application/json"
	}
	req, err := http.NewRequestWithContext(ctx, call.method, target, bytes.NewReader(data))
	if err != nil {
		return nil, nil, err
	}
	if len(data) > 0 {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := to.RoundTrip(req)
	if err != nil {
		return nil, nil, errTerminalOffline
	}
	defer func() { _ = res.Body.Close() }()
	if call.optional && res.StatusCode == http.StatusNotFound {
		return nil, nil, errTerminalUnsupported
	}
	limit := call.limit
	if res.StatusCode != call.want {
		limit = terminalReplyLimit
	}
	reply, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, nil, errTerminalOffline
	}
	if int64(len(reply)) > limit {
		return nil, nil, errTerminalBadReply
	}
	if res.StatusCode != call.want {
		return nil, nil, terminalFailure(res.StatusCode, reply)
	}
	return res.Header, reply, nil
}

func terminalDecode(reply []byte, v any) error {
	if cliworker.DecodeStrict(bytes.NewReader(reply), terminalReplyLimit, v) != nil {
		return errTerminalBadReply
	}
	return nil
}

func terminalFailure(status int, reply []byte) error {
	var refusal struct {
		Error  string          `json:"error"`
		Code   string          `json:"code"`
		Reason deskterm.Reason `json:"reason"`
		Seq    *int64          `json:"seq"`
	}
	if err := terminalDecode(reply, &refusal); err != nil {
		return err
	}
	want, known := terminalRefusals[refusal.Code]
	if !known || want != status {
		return errTerminalBadReply
	}
	if refusal.Code == "ended" && !slices.Contains(terminalEndings, refusal.Reason) {
		return errTerminalBadReply
	}
	return &terminalRefusal{code: refusal.Code, reason: refusal.Reason}
}

func (c *terminalClient) userQuery() url.Values {
	return url.Values{"user": {strconv.FormatInt(c.user, 10)}}
}

type terminalReport struct {
	on  bool
	ids []string
}

func (c *terminalClient) list(ctx context.Context) (terminalReport, error) {
	_, reply, err := c.do(ctx, c.waits.list, terminalCall{method: http.MethodGet, query: c.userQuery(), want: http.StatusOK, limit: 4 * terminalReplyLimit, optional: true})
	if err != nil {
		return terminalReport{}, err
	}
	var out struct {
		On        *bool `json:"on"`
		Terminals []struct {
			ID         string `json:"id"`
			Kind       string `json:"kind"`
			AgeSeconds int64  `json:"age_seconds"`
		} `json:"terminals"`
	}
	if err := cliworker.DecodeStrict(bytes.NewReader(reply), 4*terminalReplyLimit, &out); err != nil || out.On == nil || len(out.Terminals) > terminalListLimit {
		return terminalReport{}, errTerminalBadReply
	}
	report := terminalReport{on: *out.On}
	for _, t := range out.Terminals {
		if !remoteTerminalID.MatchString(t.ID) || t.AgeSeconds < 0 || (t.Kind != terminalKindShell && t.Kind != terminalKindSignIn) || slices.Contains(report.ids, t.ID) {
			return terminalReport{}, errTerminalBadReply
		}
		report.ids = append(report.ids, t.ID)
	}
	return report, nil
}

type terminalStart struct {
	kind   string
	folder string
	cli    cliworker.CLI
	number int
	check  func(context.Context) error
}

func (c *terminalClient) open(ctx context.Context, start terminalStart, size deskterm.Size) (string, error) {
	body := map[string]any{"user": c.user, "kind": start.kind, "folder": start.folder, "cols": size.Cols, "rows": size.Rows}
	if start.kind == terminalKindSignIn {
		body["cli"], body["slot"] = start.cli, start.number
	}
	_, reply, err := c.do(ctx, c.waits.call, terminalCall{method: http.MethodPost, want: http.StatusOK, limit: terminalReplyLimit, body: body})
	if err != nil {
		return "", err
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := terminalDecode(reply, &out); err != nil {
		return "", err
	}
	if !remoteTerminalID.MatchString(out.ID) {
		return "", errTerminalBadReply
	}
	return out.ID, nil
}

func (c *terminalClient) output(ctx context.Context, id string, after int64) (int64, []byte, error) {
	query := c.userQuery()
	query.Set("after", strconv.FormatInt(after, 10))
	header, data, err := c.do(ctx, c.waits.output, terminalCall{method: http.MethodGet, path: "/" + id + "/output", query: query, want: http.StatusOK, limit: deskterm.Chunk})
	if err != nil {
		return 0, nil, err
	}
	given := header.Values(terminalStartHeader)
	if len(given) != 1 {
		return 0, nil, errTerminalBadReply
	}
	start, err := strconv.ParseInt(given[0], 10, 64)
	if err != nil || start < after || start > math.MaxInt64-deskterm.Chunk {
		return 0, nil, errTerminalBadReply
	}
	return start, data, nil
}

func (c *terminalClient) input(ctx context.Context, id string, seq int64, data []byte) (int, error) {
	query := c.userQuery()
	query.Set("seq", strconv.FormatInt(seq, 10))
	_, reply, err := c.do(ctx, c.waits.call, terminalCall{method: http.MethodPost, path: "/" + id + "/input", query: query, raw: data, want: http.StatusOK, limit: terminalReplyLimit})
	if err != nil {
		return 0, err
	}
	var out struct {
		Seq   *int64 `json:"seq"`
		Taken *int   `json:"taken"`
	}
	if err := terminalDecode(reply, &out); err != nil {
		return 0, err
	}
	if out.Seq == nil || out.Taken == nil || *out.Seq != seq || *out.Taken < 0 || *out.Taken > len(data) {
		return 0, errTerminalBadReply
	}
	return *out.Taken, nil
}

func (c *terminalClient) resize(ctx context.Context, id string, size deskterm.Size) error {
	_, _, err := c.do(ctx, c.waits.call, terminalCall{method: http.MethodPost, path: "/" + id + "/resize", want: http.StatusNoContent,
		body: map[string]any{"user": c.user, "cols": size.Cols, "rows": size.Rows}})
	return err
}

func (c *terminalClient) renew(ctx context.Context, id string) error {
	_, _, err := c.do(ctx, c.waits.call, terminalCall{method: http.MethodPost, path: "/" + id + "/renew", want: http.StatusNoContent, body: map[string]any{"user": c.user}})
	return err
}

func (c *terminalClient) close(ctx context.Context, id string) error {
	_, reply, err := c.do(ctx, c.waits.call, terminalCall{method: http.MethodPost, path: "/" + id + "/close", want: http.StatusOK, limit: terminalReplyLimit, body: map[string]any{"user": c.user}})
	if err != nil {
		return err
	}
	var out struct {
		Reason deskterm.Reason `json:"reason"`
	}
	if err := terminalDecode(reply, &out); err != nil {
		return err
	}
	if !slices.Contains(terminalEndings, out.Reason) {
		return errTerminalBadReply
	}
	return nil
}
