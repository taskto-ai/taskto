package nodeterminals

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodefolders"
	"taskto.ai/taskto/internal/ptyio"
	"taskto.ai/taskto/internal/shellterm"
)

func (t *Terminals) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /terminals", t.paired(t.list))
	mux.HandleFunc("POST /terminals", t.paired(t.whileOn(t.open)))
	mux.HandleFunc("GET /terminals/{id}/output", t.paired(t.whileOn(t.output)))
	mux.HandleFunc("POST /terminals/{id}/input", t.paired(t.whileOn(t.input)))
	mux.HandleFunc("POST /terminals/{id}/resize", t.paired(t.whileOn(t.resize)))
	mux.HandleFunc("POST /terminals/{id}/close", t.paired(t.whileOn(t.end)))
	mux.HandleFunc("POST /terminals/{id}/renew", t.paired(t.whileOn(t.renew)))
	return mux
}

func refuse(w http.ResponseWriter, err error) { refuseWith(w, err, Refusal{}) }

func refuseWith(w http.ResponseWriter, err error, more Refusal) {
	for _, r := range refusals {
		if errors.Is(err, r.err) {
			more.Error, more.Code = r.err.Error(), r.code
			answer(w, r.status, more)
			return
		}
	}
	slog.Error("nodeterminals: a request failed")
	answer(w, http.StatusInternalServerError, Refusal{Error: "the computer could not do that", Code: "failed"})
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (t *Terminals) paired(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sent := r.Header.Values(IdentityHeader)
		if len(sent) != 1 || subtle.ConstantTimeCompare([]byte(sent[0]), []byte(t.cfg.Account.Identity)) != 1 {
			refuse(w, errInvalid)
			return
		}
		next(w, r)
	}
}

type onTerminal func(w http.ResponseWriter, r *http.Request, id string)

func (t *Terminals) whileOn(next onTerminal) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !t.on() {
			t.endAll(EndedOff)
			refuse(w, errOff)
			return
		}
		next(w, r, r.PathValue("id"))
	}
}

func (t *Terminals) query(r *http.Request, numbers ...string) (map[string]int64, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	names := append([]string{"user"}, numbers...)
	if err != nil || len(q) != len(names) {
		return nil, false
	}
	values := map[string]int64{}
	for name, given := range q {
		if !slices.Contains(names, name) || len(given) != 1 {
			return nil, false
		}
		n, err := strconv.ParseInt(given[0], 10, 64)
		if err != nil || n < 0 || strconv.FormatInt(n, 10) != given[0] {
			return nil, false
		}
		values[name] = n
	}
	return values, values["user"] == t.cfg.Account.User
}

func decode(r *http.Request, v any) bool {
	return r.URL.RawQuery == "" && cliworker.DecodeStrict(r.Body, bodyLimit, v) == nil
}

func (t *Terminals) list(w http.ResponseWriter, r *http.Request) {
	if _, ok := t.query(r); !ok {
		refuse(w, errInvalid)
		return
	}
	out := List{On: t.on(), Terminals: []Info{}}
	if !out.On {
		t.endAll(EndedOff)
		answer(w, http.StatusOK, out)
		return
	}
	now := t.cfg.Now()
	for _, s := range t.running() {
		age := now.Sub(s.terminal.Opened())
		out.Terminals = append(out.Terminals, Info{ID: s.terminal.ID(), Kind: s.kind, AgeSeconds: max(0, int64(age.Seconds()))})
	}
	slices.SortFunc(out.Terminals, func(a, b Info) int { return strings.Compare(a.ID, b.ID) })
	answer(w, http.StatusOK, out)
}

func (t *Terminals) open(w http.ResponseWriter, r *http.Request, _ string) {
	var req OpenRequest
	if !decode(r, &req) || req.User != t.cfg.Account.User || req.Folder != Home && !nodefolders.ValidID(req.Folder) {
		refuse(w, errInvalid)
		return
	}
	size := ptyio.Size{Cols: req.Cols, Rows: req.Rows}
	command, err := req.command()
	if err == nil && !size.Valid() {
		err = errInvalid
	}
	if err != nil {
		refuse(w, err)
		return
	}
	terminal, err := t.start(r.Context(), req, command, size)
	if err != nil {
		refuse(w, err)
		return
	}
	answer(w, http.StatusOK, OpenReply{ID: terminal.ID()})
}

func (req OpenRequest) command() (shellterm.Command, error) {
	switch {
	case req.Kind == KindShell && req.CLI == nil && req.Slot == nil:
		return shellterm.Command{}, nil
	case req.Kind == KindSignIn && req.Folder == Home && req.CLI != nil && req.Slot != nil:
		return shellterm.SignIn(*req.CLI, *req.Slot)
	}
	return shellterm.Command{}, errInvalid
}

func (t *Terminals) start(ctx context.Context, req OpenRequest, command shellterm.Command, size ptyio.Size) (*shellterm.Terminal, error) {
	switch t.cfg.Hold.Now() {
	case nodeactivity.Free:
	case nodeactivity.Paused:
		return nil, errPaused
	default:
		return nil, errUnsafe
	}
	round, err := t.begin()
	if err != nil {
		return nil, err
	}
	terminal, err := t.startIn(ctx, req.Folder, command, size)
	kept := t.opened(round, req.Kind, terminal)
	if err != nil {
		return nil, err
	}
	if !kept {
		terminal.End(shellterm.Closed)
		return nil, shellterm.ErrClosed
	}
	if !t.on() {
		t.endAll(EndedOff)
		return nil, errOff
	}
	return terminal, nil
}

func (t *Terminals) startIn(ctx context.Context, name string, command shellterm.Command, size ptyio.Size) (*shellterm.Terminal, error) {
	folder, err := t.cfg.Open(name)
	if err != nil {
		return nil, shellterm.ErrFolderGone
	}
	defer func() { _ = folder.Close() }()
	return t.cfg.Engine.Open(ctx, folder, command, size)
}

func refuseEnded(w http.ResponseWriter, s *session) {
	refuseWith(w, shellterm.ErrEnded, Refusal{Reason: s.terminal.Reason()})
}

func (t *Terminals) reach(w http.ResponseWriter, id string) (*session, bool) {
	s, err := t.asked(id)
	switch {
	case err == nil:
		return s, true
	case s != nil:
		refuseEnded(w, s)
	default:
		refuse(w, err)
	}
	return nil, false
}

func (t *Terminals) output(w http.ResponseWriter, r *http.Request, id string) {
	q, ok := t.query(r, "after")
	if !ok {
		refuse(w, errInvalid)
		return
	}
	s, ok := t.reach(w, id)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), t.cfg.Wait)
	defer cancel()
	start, data, err := s.terminal.Read(ctx, q["after"])
	switch {
	case err == nil:
	case r.Context().Err() != nil:
		return
	case errors.Is(err, context.DeadlineExceeded):
		start, data = q["after"], nil
	case errors.Is(err, io.EOF), errors.Is(err, shellterm.ErrEnded):
		refuseEnded(w, s)
		return
	default:
		refuse(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(StartHeader, strconv.FormatInt(start, 10))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

func (t *Terminals) input(w http.ResponseWriter, r *http.Request, id string) {
	q, ok := t.query(r, "seq")
	if !ok || q["seq"] < 1 {
		refuse(w, errInvalid)
		return
	}
	s, ok := t.reach(w, id)
	if !ok {
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, ptyio.Chunk+1))
	if err != nil || len(data) == 0 || len(data) > ptyio.Chunk {
		refuse(w, errInvalid)
		return
	}
	s.typing.Lock()
	defer s.typing.Unlock()
	if r.Context().Err() != nil {
		return
	}
	sum := sha256.Sum256(data)
	switch q["seq"] {
	case s.seq:
		if sum != s.sum {
			refuseWith(w, errSequence, Refusal{Seq: &s.seq})
			return
		}
		answer(w, http.StatusOK, InputReply{Seq: s.seq, Taken: s.taken})
		return
	case s.seq + 1:
	default:
		refuseWith(w, errSequence, Refusal{Seq: &s.seq})
		return
	}
	taken, err := s.terminal.Input(data)
	if errors.Is(err, shellterm.ErrEnded) {
		refuseEnded(w, s)
		return
	}
	s.seq, s.sum, s.taken = q["seq"], sum, taken
	answer(w, http.StatusOK, InputReply{Seq: s.seq, Taken: taken})
}

func (t *Terminals) resize(w http.ResponseWriter, r *http.Request, id string) {
	var req ResizeRequest
	if !decode(r, &req) || req.User != t.cfg.Account.User {
		refuse(w, errInvalid)
		return
	}
	s, ok := t.reach(w, id)
	if !ok {
		return
	}
	switch err := s.terminal.Resize(ptyio.Size{Cols: req.Cols, Rows: req.Rows}); {
	case errors.Is(err, shellterm.ErrEnded):
		refuseEnded(w, s)
	case err != nil:
		refuse(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (t *Terminals) renew(w http.ResponseWriter, r *http.Request, id string) {
	var req CloseRequest
	if !decode(r, &req) || req.User != t.cfg.Account.User {
		refuse(w, errInvalid)
		return
	}
	s, ok := t.reach(w, id)
	if !ok {
		return
	}
	select {
	case <-s.terminal.Done():
		refuseEnded(w, s)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (t *Terminals) end(w http.ResponseWriter, r *http.Request, id string) {
	var req CloseRequest
	if !decode(r, &req) || req.User != t.cfg.Account.User {
		refuse(w, errInvalid)
		return
	}
	s, ok := t.reach(w, id)
	if !ok {
		return
	}
	s.terminal.End(shellterm.Closed)
	answer(w, http.StatusOK, CloseReply{Reason: s.terminal.Reason()})
}
