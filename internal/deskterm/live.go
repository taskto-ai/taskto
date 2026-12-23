package deskterm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/apierr"
)

const (
	firstFrameWait = 15 * time.Second
	writeWait      = 5 * time.Second
	frameLimit     = 256 << 10
	inputQueue     = 4
)

type Event struct {
	Type   string `json:"type"`
	ID     string `json:"id,omitempty"`
	Start  int64  `json:"start,omitempty"`
	Data   []byte `json:"data,omitempty"`
	Reason Reason `json:"reason,omitempty"`
}

type frame struct {
	Op    string `json:"op"`
	After int64  `json:"after"`
	Cols  uint16 `json:"cols"`
	Rows  uint16 `json:"rows"`
	Data  string `json:"data"`
}

func SameOrigin(r *http.Request, scheme string) bool {
	origin := r.Header.Values("Origin")
	site := r.Header.Get("Sec-Fetch-Site")
	return len(origin) == 1 && strings.EqualFold(origin[0], scheme+"://"+r.Host) && (site == "" || site == "same-origin")
}

func (h *Hub) Live(w http.ResponseWriter, r *http.Request, scheme string, owner Owner, id string) {
	if !SameOrigin(r, scheme) {
		apierr.Write(w, http.StatusForbidden, apierr.CodeCrossOrigin, "cross-origin request refused")
		return
	}
	if _, ok := w.(http.Hijacker); !ok || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "websocket required")
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		w.Header().Set("Connection", "close")
		http.Error(w, "shutting down", http.StatusServiceUnavailable)
		return
	}
	h.wg.Add(1)
	h.mu.Unlock()
	defer h.wg.Done()
	websocket.Handler(func(ws *websocket.Conn) { h.live(r.Context(), ws, owner, id) }).ServeHTTP(w, r)
}

func receive(ws *websocket.Conn) (frame, error) {
	var raw []byte
	var f frame
	if err := websocket.Message.Receive(ws, &raw); err != nil {
		return f, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&f); err != nil {
		return f, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return f, errors.New("data after the frame")
	}
	return f, nil
}

func send(ws *websocket.Conn, e Event) bool {
	return ws.SetWriteDeadline(time.Now().Add(writeWait)) == nil && websocket.JSON.Send(ws, e) == nil
}

func (h *Hub) attach(owner Owner, id string, detach context.CancelFunc) *terminal {
	h.mu.Lock()
	defer h.mu.Unlock()
	for t := range h.open {
		if id == "" || t.id != id || t.req.Owner != owner || t.finished() {
			continue
		}
		if t.detach != nil {
			t.detach()
		}
		t.detach = detach
		return t
	}
	return nil
}

func (h *Hub) live(ctx context.Context, ws *websocket.Conn, owner Owner, id string) {
	ws.MaxPayloadBytes = frameLimit
	page, detach := context.WithCancel(ctx)
	defer detach()
	wake := context.AfterFunc(page, func() { _ = ws.SetReadDeadline(time.Now()) })
	defer wake()
	stopped := context.AfterFunc(h.ctx, func() { _ = ws.SetReadDeadline(time.Now()) })
	defer stopped()
	if ws.SetReadDeadline(time.Now().Add(firstFrameWait)) != nil {
		return
	}
	first, err := receive(ws)
	size := Size{Cols: first.Cols, Rows: first.Rows}
	if err != nil || first.Op != "attach" || first.After < 0 || first.Data != "" || !size.Valid() {
		return
	}
	t := h.attach(owner, id, detach)
	if t == nil {
		send(ws, Event{Type: "gone"})
		return
	}
	stopped()
	if ws.SetReadDeadline(time.Time{}) != nil || page.Err() != nil || h.ctx.Err() != nil {
		return
	}
	err = t.allowed(page)
	if err == nil {
		err = t.shell.Resize(page, size)
	}
	if err != nil {
		h.sayEnd(page, ws, t, err)
		return
	}
	if !send(ws, Event{Type: "ready", ID: id}) {
		return
	}
	typed := make(chan struct{})
	defer func() {
		detach()
		_ = ws.Close()
		<-typed
	}()
	go func() {
		defer close(typed)
		defer detach()
		t.take(page, ws)
	}()
	h.show(page, ws, t, first.After)
}

func (h *Hub) sayEnd(page context.Context, ws *websocket.Conn, t *terminal, err error) {
	if !t.ending(err) {
		return
	}
	late := time.NewTimer(h.opts.CloseWait + h.opts.Every)
	defer late.Stop()
	select {
	case <-t.over:
		send(ws, Event{Type: "ended", Reason: t.reason})
	case <-page.Done():
	case <-late.C:
	}
}

func (h *Hub) show(page context.Context, ws *websocket.Conn, t *terminal, pos int64) {
	reading, stop := context.WithCancel(page)
	defer stop()
	cut := context.AfterFunc(t.ctx, func() {
		if errors.As(context.Cause(t.ctx), new(ending)) {
			stop()
		}
	})
	defer cut()
	watched := make(chan struct{})
	defer func() {
		stop()
		<-watched
	}()
	go func() {
		defer close(watched)
		select {
		case <-reading.Done():
			return
		case <-t.over:
		}
		drain := time.NewTimer(h.opts.DrainWait)
		defer drain.Stop()
		select {
		case <-reading.Done():
		case <-drain.C:
			stop()
		}
	}()
	for {
		start, data, err := t.shell.Read(reading, pos)
		if page.Err() != nil {
			return
		}
		if reading.Err() != nil {
			err = ErrEnded
		}
		if err != nil {
			h.sayEnd(page, ws, t, err)
			return
		}
		if len(data) == 0 {
			pos = max(pos, start)
			continue
		}
		if !send(ws, Event{Type: "output", Start: start, Data: data}) {
			return
		}
		pos = start + int64(len(data))
	}
}

func (t *terminal) take(page context.Context, ws *websocket.Conn) {
	queue := make(chan []byte, inputQueue)
	pumped := make(chan struct{})
	typing, stop := context.WithCancelCause(page)
	go func() {
		defer close(pumped)
		for data := range queue {
			err := t.allowed(typing)
			if err == nil {
				err = t.shell.Input(typing, data)
			}
			if err != nil {
				stop(err)
				return
			}
		}
	}()
	defer func() {
		if t.ending(context.Cause(typing)) {
			<-page.Done()
		}
		close(queue)
		stop(nil)
		<-pumped
	}()
	for {
		f, err := receive(ws)
		if err != nil || page.Err() != nil || t.ctx.Err() != nil {
			return
		}
		switch f.Op {
		case "input":
			if len(f.Data) == 0 || len(f.Data) > Chunk {
				return
			}
			select {
			case queue <- []byte(f.Data):
			case <-typing.Done():
				return
			}
		case "resize":
			size := Size{Cols: f.Cols, Rows: f.Rows}
			if !size.Valid() {
				return
			}
			err := t.allowed(page)
			if err == nil {
				err = t.shell.Resize(page, size)
			}
			if err != nil {
				stop(err)
				return
			}
		case "close":
			t.end(ending{Closed})
			return
		default:
			return
		}
	}
}

func (t *terminal) ending(err error) bool {
	return t.ctx.Err() != nil || errors.Is(err, ErrEnded) || errors.Is(err, ErrAccess)
}
