package nodemodels

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"unicode/utf8"
)

type events struct {
	check func(data []byte) error
	lines *bufio.Scanner
	left  *io.LimitedReader
	ended bool
}

func (d Declared) events(reply *http.Response, limits Limits) (*events, error) {
	return readEvents(reply, limits, d.checkEvent)
}

func readEvents(reply *http.Response, limits Limits, check func(data []byte) error) (*events, error) {
	if kind, _, err := mime.ParseMediaType(reply.Header.Get("Content-Type")); err != nil || kind != eventStream {
		return nil, errReply
	}
	left := &io.LimitedReader{R: reply.Body, N: limits.Reply + 1}
	lines := bufio.NewScanner(left)
	lines.Buffer(make([]byte, 0, min(4<<10, limits.Event)), limits.Event)
	return &events{check: check, lines: lines, left: left}, nil
}

func (e *events) next(ctx context.Context) (data []byte, done bool, err error) {
	for e.lines.Scan() {
		if e.left.N <= 0 {
			return nil, false, errLong
		}
		line := e.lines.Bytes()
		if len(line) == 0 || line[0] == ':' || bytes.HasPrefix(line, []byte("event:")) {
			continue
		}
		data, found := bytes.CutPrefix(line, []byte("data:"))
		if !found {
			return nil, false, errReply
		}
		data = bytes.TrimSpace(data)
		if string(data) == "[DONE]" {
			return nil, true, nil
		}
		return data, false, e.check(data)
	}
	e.ended = true
	switch {
	case e.left.N <= 0 || errors.Is(e.lines.Err(), bufio.ErrTooLong):
		return nil, false, errLong
	default:
		return nil, false, failed(ctx, errReply)
	}
}

func (d Declared) checkEvent(data []byte) error {
	var fields map[string]json.RawMessage
	if !utf8.Valid(data) || json.Unmarshal(data, &fields) != nil || fields == nil || d.Key.in(string(data)) {
		return errReply
	}
	if said, found := fields["error"]; found && string(said) != "null" {
		d.log(200, string(said))
		return errProgram
	}
	return nil
}
