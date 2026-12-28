package nodemodels

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

const (
	nodeHost          = "http://node"
	refusalReplyLimit = 4 << 10
	listReplyLimit    = 1 << 20
	loadWord          = "hi"
)

var (
	ErrOffline     = errors.New("the computer did not answer")
	ErrUnsupported = errors.New("the computer's taskto offers no models")
	ErrBadNode     = errors.New("the computer's answer was not valid")
	ErrCut         = errors.New("the computer's answer was cut before its end")

	ClientLimits = Limits{
		Request: DefaultLimits.Request,
		Reply:   DefaultLimits.Reply + 1<<20,
		Event:   DefaultLimits.Event + 1<<10,
		First:   DefaultLimits.First + DefaultLimits.Wait + time.Minute,
		Between: DefaultLimits.Between + 10*time.Second,
		Whole:   DefaultLimits.Whole + DefaultLimits.Wait + 2*time.Minute,
		List:    DefaultLimits.List + 5*time.Second,
	}
)

func Code(err error) string {
	for _, r := range refusals {
		if errors.Is(err, r.err) {
			return r.code
		}
	}
	return ""
}

type Client struct {
	to     http.RoundTripper
	user   int64
	limits Limits
}

func NewClient(to http.RoundTripper, user int64, limits Limits) *Client {
	return &Client{to: to, user: user, limits: limits}
}

type Chat struct{ req chatRequest }

func ParseChat(body io.Reader) (Chat, error) {
	req, err := parseChat(body, ClientLimits.Request)
	return Chat{req}, err
}

func LoadChat(model string) (Chat, error) {
	word, one, always := loadWord, int64(1), true
	req := chatRequest{Model: model, Messages: []message{{Role: "user", Content: content{text: &word}}}, MaxTokens: &one, Stream: &always}
	if !req.valid() {
		return Chat{}, errInvalid
	}
	return Chat{req}, nil
}

func (c Chat) Model() string { return c.req.Model }

func (c Chat) OffersTools() bool { return len(c.req.Tools) > 0 }

func (c Chat) ShowsImages() bool {
	return slices.ContainsFunc(c.req.Messages, func(m message) bool {
		return slices.ContainsFunc(m.Content.parts, func(p part) bool { return p.ImageURL != nil })
	})
}

func (c *Client) send(ctx context.Context, method, path, accept string, body []byte) (*http.Response, error) {
	var sent io.Reader
	if body != nil {
		sent = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, nodeHost+"/models/users/"+strconv.FormatInt(c.user, 10)+path, sent)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.to.RoundTrip(req)
	if err != nil {
		return nil, failed(ctx, ErrOffline)
	}
	if res.StatusCode != http.StatusOK {
		defer func() { _ = res.Body.Close() }()
		return nil, failed(ctx, refusedBy(res))
	}
	return res, nil
}

func refusedBy(res *http.Response) error {
	var said Refusal
	if cliworker.DecodeStrict(res.Body, refusalReplyLimit, &said) == nil {
		for _, r := range refusals {
			if r.code == said.Code && r.status == res.StatusCode {
				return r.err
			}
		}
		if res.StatusCode == http.StatusNotFound && said.Code == "not_found" {
			return ErrUnsupported
		}
	}
	return ErrBadNode
}

func (c *Client) List(ctx context.Context) (List, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, c.limits.List, errSlow)
	defer cancel()
	res, err := c.send(ctx, http.MethodGet, "", "application/json", nil)
	if err != nil {
		return List{}, err
	}
	defer func() { _ = res.Body.Close() }()
	var list List
	if err := cliworker.DecodeStrict(res.Body, listReplyLimit, &list); err != nil || !list.valid() {
		return List{}, failed(ctx, ErrBadNode)
	}
	return list, nil
}

func (l List) valid() bool {
	if !l.Program.Known() || l.Models == nil || len(l.Models) > maxModels {
		return false
	}
	seen := map[string]bool{}
	for _, m := range l.Models {
		if !m.valid() || seen[m.ID] {
			return false
		}
		seen[m.ID] = true
	}
	return true
}

func (m Model) valid() bool {
	fits := func(n *int64) bool { return n == nil || tokens(*n) != nil }
	return validModelName(m.ID) && validDisplayName(m.Name) && fits(m.Context) && fits(m.ContextMax)
}

func (c *Client) Chat(ctx context.Context, chat Chat, event func(data []byte) error) error {
	ctx, stop := context.WithTimeoutCause(ctx, c.limits.Whole, errSlow)
	defer stop()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	quiet := time.AfterFunc(c.limits.First, func() { cancel(errSlow) })
	defer quiet.Stop()

	body, err := plainJSON(chat.req)
	if err != nil {
		return errInvalid
	}
	if int64(len(body)) > c.limits.Request {
		return errTooLarge
	}
	res, err := c.send(ctx, http.MethodPost, "/chat", eventStream, body)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	var next []byte
	finished := false
	events, err := readEvents(res, c.limits, func(data []byte) (err error) {
		var last bool
		next, last, err = rebuiltChunk(data)
		finished = finished || last
		return err
	})
	if err != nil {
		return ErrBadNode
	}
	for {
		_, done, err := events.next(ctx)
		if err != nil {
			return failed(ctx, clientStreamError(events, err))
		}
		if done && !finished {
			return ErrBadNode
		}
		if done {
			return nil
		}
		quiet.Stop()
		if err := event(next); err != nil {
			return failed(ctx, err)
		}
		quiet.Reset(c.limits.Between)
	}
}

func clientStreamError(events *events, err error) error {
	switch {
	case errors.Is(err, errLong):
		return err
	case events.ended:
		return ErrCut
	}
	return ErrBadNode
}
