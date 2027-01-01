package agentrt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
	"unicode/utf8"
)

type Client struct {
	http *http.Client
}

func New(socketPath string) *Client {
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 5 * time.Second}
			return d.DialContext(ctx, "unix", socketPath)
		},
	}
	return &Client{http: &http.Client{Transport: transport}}
}

type Input struct {
	Unattended     bool         `json:"unattended,omitempty"`
	Speaker        string       `json:"speaker,omitempty"`
	Content        string       `json:"content"`
	WhenBusy       string       `json:"whenBusy,omitempty"`
	RequestID      string       `json:"requestId,omitempty"`
	AdmissionProof string       `json:"admissionProof,omitempty"`
	Capability     string       `json:"capability,omitempty"`
	DeniedClasses  []string     `json:"deniedClasses"`
	OfferedTools   []string     `json:"offeredTools"`
	HiddenTools    []string     `json:"hiddenTools,omitempty"`
	Memory         *bool        `json:"memory,omitempty"`
	Language       string       `json:"language"`
	Today          string       `json:"today"`
	Effort         string       `json:"effort"`
	Agent          string       `json:"agent"`
	Skills         string       `json:"skills"`
	Entry          *InputEntry  `json:"entry,omitempty"`
	Images         []InputImage `json:"images,omitempty"`

	ExpectRevision *int64 `json:"expectRevision,omitempty"`
	AdmitBy        int64  `json:"admitBy,omitempty"`
}

type InputImage struct {
	MIME string `json:"mime"`
	Data []byte `json:"data"`
}

type InputEntry struct {
	Kind string          `json:"kind"`
	Data json.RawMessage `json:"data,omitempty"`
}

type Message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type Settled struct {
	ConversationID int64           `json:"conversationId,omitempty"`
	Outcome        string          `json:"outcome,omitempty"`
	Detail         json.RawMessage `json:"detail,omitempty"`
	Status         string          `json:"status"`
	Reason         string          `json:"reason,omitempty"`
}

type SubmissionStatus struct {
	Outcome        string `json:"outcome,omitempty"`
	Reason         string `json:"reason,omitempty"`
	ConversationID int64  `json:"conversationId"`
	Status         string `json:"status"`
	Answer         int64  `json:"answer,omitempty"`
	RequestID      string `json:"requestId,omitempty"`
	AdmissionProof string `json:"admissionProof,omitempty"`
}

type ModelRef struct {
	Account  string `json:"account,omitempty"`
	Provider string `json:"provider"`
	ModelID  string `json:"modelId"`
}

type Catalog struct {
	Providers []Provider `json:"providers"`
	Default   ModelRef   `json:"default"`
}

type Provider struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Kind   string      `json:"kind"`
	Models []ModelInfo `json:"models"`
}

type ModelInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type StatusError struct {
	Code    int
	Status  string
	Message string
	Reason  string
}

func (e *StatusError) Error() string { return fmt.Sprintf("agentrt: %s: %s", e.Status, e.Message) }

type Event struct {
	Type  string          `json:"type"`
	Value json.RawMessage `json:"value,omitempty"`
	Ops   json.RawMessage `json:"ops,omitempty"`
	Kind  string          `json:"kind,omitempty"`
	Raw   json.RawMessage `json:"-"`
}

func (c *Client) Healthy(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/healthz", nil, nil)
}

type Health struct {
	Status string `json:"status"`
	PID    int    `json:"pid"`
}

func (c *Client) Health(ctx context.Context) (Health, error) {
	var h Health
	err := c.do(ctx, http.MethodGet, "/healthz", nil, &h)
	return h, err
}

func (c *Client) Models(ctx context.Context) (Catalog, error) {
	var out Catalog
	err := c.do(ctx, http.MethodGet, "/models", nil, &out)
	return out, err
}

func (c *Client) ReloadProviders(ctx context.Context) (Catalog, error) {
	var out Catalog
	err := c.do(ctx, http.MethodPost, "/providers/reload", nil, &out)
	return out, err
}

func (c *Client) CreateConversation(ctx context.Context) (int64, error) {
	return c.CreateConversationOn(ctx, ModelRef{})
}

func (c *Client) CreateConversationOn(ctx context.Context, model ModelRef) (int64, error) {
	return c.CreateConversationKeyed(ctx, model, "")
}

func (c *Client) CreateConversationKeyed(ctx context.Context, model ModelRef, key string) (int64, error) {
	var in struct {
		Model     *ModelRef `json:"model,omitempty"`
		RequestID string    `json:"requestId,omitempty"`
	}
	in.RequestID = key
	if model != (ModelRef{}) {
		in.Model = &model
	}
	var out struct {
		ID int64 `json:"id"`
	}
	err := c.do(ctx, http.MethodPost, "/conversations", in, &out)
	return out.ID, err
}

func (c *Client) CreateConversationCopy(ctx context.Context, model ModelRef, history []Message) (int64, error) {
	in := struct {
		Model   *ModelRef `json:"model,omitempty"`
		History []Message `json:"history"`
	}{History: history}
	if model != (ModelRef{}) {
		in.Model = &model
	}
	var out struct {
		ID int64 `json:"id"`
	}
	err := c.do(ctx, http.MethodPost, "/conversation-copies", in, &out)
	return out.ID, err
}

type ConversationInfo struct {
	ID        int64 `json:"id"`
	CreatedAt int64 `json:"createdAt"`
	Retired   bool  `json:"retired"`
}

func (c *Client) Conversations(ctx context.Context) ([]ConversationInfo, error) {
	var out struct {
		Conversations []ConversationInfo `json:"conversations"`
	}
	err := c.do(ctx, http.MethodGet, "/conversations", nil, &out)
	return out.Conversations, err
}

func (c *Client) RetireConversation(ctx context.Context, conversation int64) error {
	return c.do(ctx, http.MethodPost, "/conversations/"+itoa(conversation)+"/retire", nil, nil)
}

func (c *Client) PurgeConversation(ctx context.Context, conversation int64) error {
	return c.do(ctx, http.MethodPost, "/conversations/"+itoa(conversation)+"/purge", nil, nil)
}

type ModelState struct {
	ModelRef
	Revision int64 `json:"revision"`
}

type Admission struct {
	AfterEntry   int64 `json:"afterEntry"`
	SubmissionID int64 `json:"submissionId"`
}

func (c *Client) Attempt(ctx context.Context, conversation int64, attempt string) (Admission, bool, error) {
	var out Admission
	err := c.do(ctx, http.MethodGet, "/conversations/"+itoa(conversation)+"/attempts/"+attempt, nil, &out)
	var se *StatusError
	if errors.As(err, &se) && se.Code == http.StatusNotFound && se.Reason == "unknown_attempt" {
		return Admission{}, false, nil
	}
	return out, err == nil, err
}

func (c *Client) Model(ctx context.Context, conversation int64) (ModelState, error) {
	var out ModelState
	err := c.do(ctx, http.MethodGet, "/conversations/"+itoa(conversation)+"/model", nil, &out)
	return out, err
}

func admitBy(ctx context.Context) int64 {
	if at, ok := ctx.Deadline(); ok {
		return at.UnixMilli()
	}
	return 0
}

func (c *Client) SetModel(ctx context.Context, conversation, revision int64, model ModelRef) (int64, error) {
	in := struct {
		ModelRef
		ExpectRevision int64 `json:"expectRevision"`
	}{model, revision}
	var out struct {
		Revision int64 `json:"revision"`
	}
	err := c.do(ctx, http.MethodPut, "/conversations/"+itoa(conversation)+"/model", in, &out)
	return out.Revision, err
}

type SubmitResult struct {
	SubmissionID   int64  `json:"submissionId"`
	AdmissionProof string `json:"admissionProof,omitempty"`
	Created        bool   `json:"created"`
}

func (c *Client) Submit(ctx context.Context, conversation int64, in Input) (int64, error) {
	out, err := c.SubmitWithProof(ctx, conversation, in)
	return out.SubmissionID, err
}

func (c *Client) SubmitWithProof(ctx context.Context, conversation int64, in Input) (SubmitResult, error) {
	var out SubmitResult
	if !utf8.ValidString(in.Agent) {
		return out, errors.New("invalid UTF-8 in agent guidance")
	}
	in.AdmitBy = admitBy(ctx)
	err := c.do(ctx, http.MethodPost, "/conversations/"+itoa(conversation)+"/submit", in, &out)
	return out, err
}

type ContinueOption func(*ContinueBody)

func WithEffort(effort string) ContinueOption {
	return func(b *ContinueBody) { b.Effort = &effort }
}

type ContinueBody struct {
	LimitSubmission int64    `json:"limitSubmission,omitempty"`
	LimitTurn       string   `json:"limitTurn,omitempty"`
	LimitFresh      bool     `json:"limitFresh,omitempty"`
	EndedSubmission int64    `json:"endedSubmission,omitempty"`
	Model           ModelRef `json:"model"`
	AfterEntry      int64    `json:"afterEntry"`
	ExpectRevision  int64    `json:"expectRevision"`
	AdmitBy         int64    `json:"admitBy,omitempty"`
	AttemptID       string   `json:"attemptId"`
	Effort          *string  `json:"effort,omitempty"`
	DeniedClasses   []string `json:"deniedClasses"`
	HiddenTools     []string `json:"hiddenTools,omitempty"`
	Memory          *bool    `json:"memory,omitempty"`
	Automatic       bool     `json:"automatic,omitempty"`
	Unattended      bool     `json:"unattended,omitempty"`
}

func (c *Client) Continue(ctx context.Context, conversation int64, attempt string, revision int64, model ModelRef, afterEntry int64, opts ...ContinueOption) (int64, ModelRef, error) {
	var out struct {
		SubmissionID int64    `json:"submissionId"`
		Model        ModelRef `json:"model"`
	}
	in := ContinueBody{Model: model, AfterEntry: afterEntry, ExpectRevision: revision, AdmitBy: admitBy(ctx), AttemptID: attempt}
	for _, opt := range opts {
		opt(&in)
	}
	err := c.do(ctx, http.MethodPost, "/conversations/"+itoa(conversation)+"/continue", in, &out)
	return out.SubmissionID, out.Model, err
}

type NoteInput struct {
	Text      string `json:"text"`
	Author    int64  `json:"author"`
	RequestID string `json:"requestId,omitempty"`
	AdmitBy   int64  `json:"admitBy,omitempty"`
}

type NoteResult struct {
	SubmissionID int64 `json:"submissionId"`
	Created      bool  `json:"created"`
}

func (c *Client) Note(ctx context.Context, conversation int64, n NoteInput) (NoteResult, error) {
	var out NoteResult
	n.AdmitBy = admitBy(ctx)
	err := c.do(ctx, http.MethodPost, "/conversations/"+itoa(conversation)+"/note", n, &out)
	return out, err
}

func (c *Client) Wait(ctx context.Context, submission int64) (Settled, error) {
	var out Settled
	err := c.do(ctx, http.MethodPost, "/submissions/"+itoa(submission)+"/wait", nil, &out)
	return out, err
}

func (c *Client) SubmissionStatus(ctx context.Context, submission int64) (SubmissionStatus, error) {
	var out SubmissionStatus
	err := c.do(ctx, http.MethodGet, "/submissions/"+itoa(submission), nil, &out)
	return out, err
}

func (c *Client) FirstInputs(ctx context.Context, ids []int64) (map[string]string, error) {
	var out struct {
		Excerpts map[string]string `json:"excerpts"`
	}
	err := c.do(ctx, http.MethodPost, "/conversation-first-inputs", map[string]any{"ids": ids}, &out)
	return out.Excerpts, err
}

func (c *Client) Messages(ctx context.Context, conversation int64) ([]Message, error) {
	var out []Message
	err := c.do(ctx, http.MethodGet, "/conversations/"+itoa(conversation)+"/messages", nil, &out)
	return out, err
}

func (c *Client) Abort(ctx context.Context, conversation int64) error {
	return c.do(ctx, http.MethodPost, "/conversations/"+itoa(conversation)+"/abort", nil, nil)
}

type SubmissionTarget struct {
	SubmissionID int64  `json:"submissionId,omitempty"`
	RequestID    string `json:"requestId,omitempty"`
}

func (c *Client) AbortSubmission(ctx context.Context, conversation int64, target SubmissionTarget) error {
	return c.do(ctx, http.MethodPost, "/conversations/"+itoa(conversation)+"/abort-submission", target, nil)
}

func (c *Client) Busy(ctx context.Context, conversation int64) (bool, error) {
	var out struct {
		Busy *bool `json:"busy"`
	}
	err := c.do(ctx, http.MethodGet, "/conversations/"+itoa(conversation)+"/busy", nil, &out)
	if err != nil {
		return false, err
	}
	if out.Busy == nil {
		return false, errors.New("missing conversation busy state")
	}
	return *out.Busy, nil
}

func (c *Client) ClearGuidance(ctx context.Context, conversation int64) error {
	return c.do(ctx, http.MethodPost, "/conversations/"+itoa(conversation)+"/clear-guidance", nil, nil)
}

func (c *Client) Entries(ctx context.Context, conversation, before int64, limit int) (json.RawMessage, error) {
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if before > 0 {
		q.Set("before", itoa(before))
	}
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/conversations/"+itoa(conversation)+"/entries?"+q.Encode(), nil, &out)
	return out, err
}

func (c *Client) Watch(ctx context.Context, conversation int64) (*Watch, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://agent/conversations/"+itoa(conversation)+"/watch", nil)
	if err != nil {
		return nil, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		return nil, statusError(res)
	}
	scanner := bufio.NewScanner(res.Body)
	scanner.Buffer(make([]byte, 64*1024), maxWatchLine)
	return &Watch{body: res.Body, scanner: scanner}, nil
}

const maxWatchLine = 16 << 20

var ErrWatchLineTooLong = errors.New("agentrt: watch line over 16 MB")

var ErrWatchMalformed = errors.New("agentrt: malformed watch line")

type Watch struct {
	body    io.ReadCloser
	scanner *bufio.Scanner
}

func (w *Watch) Next() (Event, error) {
	if !w.scanner.Scan() {
		_ = w.body.Close()
		if err := w.scanner.Err(); errors.Is(err, bufio.ErrTooLong) {
			return Event{}, ErrWatchLineTooLong
		} else if err != nil {
			return Event{}, err
		}
		return Event{}, io.EOF
	}
	var ev Event
	if err := json.Unmarshal(w.scanner.Bytes(), &ev); err != nil {
		_ = w.body.Close()
		return Event{}, fmt.Errorf("%w: %w", ErrWatchMalformed, err)
	}
	ev.Raw = bytes.Clone(w.scanner.Bytes())
	return ev, nil
}

func (w *Watch) Close() error { return w.body.Close() }

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		buf, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://agent"+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return statusError(res)
	}
	if out == nil {
		_, err = io.Copy(io.Discard, res.Body)
		return err
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func statusError(res *http.Response) error {
	var e struct {
		Error  string `json:"error"`
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 64*1024)).Decode(&e)
	return &StatusError{Code: res.StatusCode, Status: res.Status, Message: e.Error, Reason: e.Reason}
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }
