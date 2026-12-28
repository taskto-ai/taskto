package nodemodels

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

func (m *Models) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /models/users/{user}", m.paired(m.list))
	mux.HandleFunc("POST /models/users/{user}/chat", m.paired(m.chat))
	return mux
}

func (m *Models) paired(next http.HandlerFunc) http.HandlerFunc {
	user := strconv.FormatInt(m.cfg.Account.User, 10)
	return func(w http.ResponseWriter, r *http.Request) {
		sent := r.Header.Values(IdentityHeader)
		if len(sent) != 1 || subtle.ConstantTimeCompare([]byte(sent[0]), []byte(m.cfg.Account.Identity)) != 1 ||
			r.PathValue("user") != user || r.URL.RawQuery != "" {
			refuse(w, errInvalid)
			return
		}
		next(w, r)
	}
}

func refuse(w http.ResponseWriter, err error) {
	for _, r := range refusals {
		if errors.Is(err, r.err) {
			answer(w, r.status, Refusal{Error: r.err.Error(), Code: r.code})
			return
		}
	}
	slog.Error("nodemodels: a request failed")
	answer(w, http.StatusInternalServerError, Refusal{Error: "the computer could not do that", Code: "failed"})
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (m *Models) list(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeoutCause(r.Context(), m.cfg.Limits.List, errSlow)
	defer cancel()
	select {
	case m.listing <- struct{}{}:
		defer func() { <-m.listing }()
	case <-ctx.Done():
		refuse(w, errBusy)
		return
	}
	declared, err := m.ready()
	if err != nil {
		refuse(w, err)
		return
	}
	models, err := declared.describe(ctx)
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		refuse(w, err)
		return
	}
	answer(w, http.StatusOK, List{Program: declared.Program, Models: models})
}

func (m *Models) chat(w http.ResponseWriter, r *http.Request) {
	if _, err := m.ready(); err != nil {
		refuse(w, err)
		return
	}
	ctx, c, err := m.begin(r.Context())
	if err != nil {
		refuse(w, err)
		return
	}
	defer m.finish(c)
	control := http.NewResponseController(w)
	_ = control.SetReadDeadline(time.Now().Add(m.cfg.Limits.Body))
	req, err := parseChat(r.Body, m.cfg.Limits.Request)
	_ = control.SetReadDeadline(time.Time{})
	if err != nil {
		refuse(w, err)
		return
	}
	release, err := m.slot(ctx)
	if r.Context().Err() != nil {
		if release != nil {
			release()
		}
		panic(http.ErrAbortHandler)
	}
	if err != nil {
		refuse(w, err)
		return
	}
	defer release()
	declared, err := m.ready()
	if err != nil {
		refuse(w, err)
		return
	}
	m.runs(c, declared)
	started, err := m.relay(ctx, c, declared, req, w)
	switch {
	case err == nil:
	case started, r.Context().Err() != nil:
		panic(http.ErrAbortHandler)
	default:
		refuse(w, err)
	}
}

func (m *Models) relay(ctx context.Context, c *call, declared Declared, req chatRequest, w http.ResponseWriter) (started bool, err error) {
	limits := m.cfg.Limits
	ctx, cancel := context.WithTimeoutCause(ctx, limits.Whole, errSlow)
	defer cancel()
	m.wg.Go(func() { m.watch(ctx, declared, c.cancel) })
	quiet := time.AfterFunc(limits.First, func() { c.cancel(errSlow) })
	defer quiet.Stop()

	body, err := plainJSON(req)
	if err != nil {
		return false, errInvalid
	}
	if err := declared.offers(ctx, req.Model); err != nil {
		return false, err
	}
	reply, err := declared.ask(ctx, http.MethodPost, chatPath, eventStream, body)
	if errors.Is(err, errNoSuchPath) {
		return false, errMissing
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = reply.Body.Close() }()
	events, err := declared.events(reply, limits)
	if err != nil {
		return false, err
	}
	out := newReplyWriter(ctx, w)
	defer out.release()
	for {
		data, done, err := events.next(ctx)
		if err != nil {
			return out.started, err
		}
		quiet.Stop()
		if done {
			data = []byte("[DONE]")
		}
		if err := out.event(data); err != nil {
			return true, failed(ctx, errClosing)
		}
		if done {
			return true, nil
		}
		quiet.Reset(limits.Between)
	}
}

type replyWriter struct {
	ctx     context.Context
	w       http.ResponseWriter
	control *http.ResponseController
	disarm  func()
	started bool
}

func newReplyWriter(ctx context.Context, w http.ResponseWriter) *replyWriter {
	return &replyWriter{ctx: ctx, w: w, control: http.NewResponseController(w), disarm: func() {}}
}

func (o *replyWriter) release() { o.disarm() }

func (o *replyWriter) start() {
	o.started = true
	ended := make(chan struct{})
	stop := context.AfterFunc(o.ctx, func() {
		defer close(ended)
		_ = o.control.SetWriteDeadline(time.Now())
	})
	o.disarm = func() {
		if !stop() {
			<-ended
		}
	}
	o.w.Header().Set("Content-Type", eventStream)
	o.w.Header().Set("Cache-Control", "no-store")
	o.w.WriteHeader(http.StatusOK)
}

func (o *replyWriter) event(data []byte) error {
	if !o.started {
		o.start()
	}
	for _, piece := range [][]byte{[]byte("data: "), data, []byte("\n\n")} {
		if _, err := o.w.Write(piece); err != nil {
			return err
		}
	}
	return o.control.Flush()
}
