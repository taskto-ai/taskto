package cliworker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodejobs"
)

const replyOverhead = 32

var nodePollWait = remoteWait

type nodeFunc func(rw http.ResponseWriter, r *http.Request, id string)

type nodeRoute struct {
	segments []string
	methods  map[string]nodeFunc
	allow    string
}

type nodeServer struct {
	w      *Worker
	paired cliowner.Account
	routes []nodeRoute
}

func newRoute(path string, methods map[string]nodeFunc) nodeRoute {
	names := make([]string, 0, len(methods))
	for m := range methods {
		names = append(names, m)
	}
	sort.Strings(names)
	return nodeRoute{segments: strings.Split(path, "/"), methods: methods, allow: strings.Join(names, ", ")}
}

func NewNodeHandler(w *Worker, paired cliowner.Account) (http.Handler, error) {
	if w == nil || w.node == nil {
		return nil, ErrNotNode
	}
	if !paired.Valid() {
		return nil, ErrUnknownAccount
	}
	s := &nodeServer{w: w, paired: cliowner.Account{User: paired.User, Identity: paired.Identity}}
	s.routes = []nodeRoute{
		newRoute("turns", map[string]nodeFunc{http.MethodPost: s.start, http.MethodGet: s.list}),
		newRoute("turns/{id}", map[string]nodeFunc{http.MethodGet: s.info}),
		newRoute("turns/{id}/events", map[string]nodeFunc{http.MethodGet: s.events}),
		newRoute("turns/{id}/stop", map[string]nodeFunc{http.MethodPost: s.stop}),
		newRoute("permissions", map[string]nodeFunc{http.MethodGet: s.questions}),
		newRoute("permissions/answer", map[string]nodeFunc{http.MethodPost: s.answer}),
		newRoute("jobs", map[string]nodeFunc{http.MethodPost: s.jobStart, http.MethodGet: s.jobList}),
		newRoute("jobs/{job}", map[string]nodeFunc{http.MethodGet: s.jobInfo}),
		newRoute("jobs/{job}/stop", map[string]nodeFunc{http.MethodPost: s.jobStop}),
		newRoute("logins", map[string]nodeFunc{http.MethodPost: s.startLogin}),
		newRoute("logins/{user}/{cli}", map[string]nodeFunc{http.MethodGet: s.pollLogin, http.MethodDelete: s.cancelLogin}),
		newRoute("logins/{user}/{cli}/reason", map[string]nodeFunc{http.MethodGet: s.loginReason}),
		newRoute("logins/{user}/{cli}/code", map[string]nodeFunc{http.MethodPost: s.loginCode}),
		newRoute("status/{user}/{cli}", map[string]nodeFunc{http.MethodGet: s.status}),
		newRoute("logout", map[string]nodeFunc{http.MethodPost: s.logout}),
		newRoute("files/{user}/{conversation}/expire", map[string]nodeFunc{http.MethodPost: func(rw http.ResponseWriter, r *http.Request, _ string) {
			if a, c, ok := s.filesAccount(rw, r); ok {
				s.w.expireRequest(rw, r, a, c)
			}
		}}),
		newRoute("files/{user}/{conversation}/put", map[string]nodeFunc{http.MethodPost: s.filesPut}),
		newRoute("files/{user}/{conversation}/collect", map[string]nodeFunc{http.MethodPost: s.filesCollect}),
		newRoute("files/{user}/{conversation}", map[string]nodeFunc{http.MethodDelete: s.filesRemove}),
		newRoute("files/{user}/{conversation}/uploads", map[string]nodeFunc{http.MethodPost: s.uploadStart}),
		newRoute("files/{user}/{conversation}/uploads/{upload}", map[string]nodeFunc{http.MethodPut: s.uploadAppend}),
		newRoute("files/{user}/{conversation}/uploads/{upload}/finish", map[string]nodeFunc{http.MethodPost: s.uploadFinish}),
	}
	return s, nil
}

func placeholderFits(kind, value string) bool {
	switch kind {
	case "{id}":
		return turnIDPattern.MatchString(value)
	case "{upload}":
		return ValidUploadID(value)
	case "{job}":
		return nodejobs.ValidID(value)
	case "{user}", "{conversation}":
		n, err := strconv.ParseInt(value, 10, 64)
		return err == nil && n > 0 && strconv.FormatInt(n, 10) == value
	}
	return CLI(value).OnComputer()
}

func (s *nodeServer) match(r *http.Request) (*nodeRoute, string) {
	rest, ok := strings.CutPrefix(r.URL.EscapedPath(), "/")
	if !ok {
		return nil, ""
	}
	parts := strings.Split(rest, "/")
	for i := range s.routes {
		rt := &s.routes[i]
		if len(rt.segments) != len(parts) {
			continue
		}
		values, fits := map[string]string{}, true
		for j, want := range rt.segments {
			if !strings.HasPrefix(want, "{") {
				fits = fits && want == parts[j]
				continue
			}
			name, err := url.PathUnescape(parts[j])
			fits = fits && err == nil && placeholderFits(want, name)
			values[strings.Trim(want, "{}")] = name
		}
		if fits {
			for k, v := range values {
				r.SetPathValue(k, v)
			}
			return rt, values["id"]
		}
	}
	return nil, ""
}

func (s *nodeServer) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	rt, id := s.match(r)
	if rt == nil {
		writeNodeError(rw, http.StatusNotFound, "not_found", "unknown route")
		return
	}
	h, ok := rt.methods[r.Method]
	if !ok {
		rw.Header().Set("Allow", rt.allow)
		writeNodeError(rw, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	h(rw, r, id)
}

func writeNodeError(rw http.ResponseWriter, status int, code, text string) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(NodeErrorReply{Error: text, Code: code})
}

func refuseNode(rw http.ResponseWriter, err error) {
	status, code := refusalOf(err)
	var bad badRequest
	switch {
	case code != "invalid":
		writeNodeError(rw, status, code, remoteErrors[code].Error())
	case errors.As(err, &bad):
		writeNodeError(rw, status, code, "invalid request")
	default:
		slog.Error("cliworker: a paired computer's request failed", "err", err)
		writeNodeError(rw, http.StatusInternalServerError, "failed", "the computer could not do that")
	}
}

func queryInt(q url.Values, key string) (int64, bool) {
	v := q[key]
	if len(v) != 1 {
		return 0, false
	}
	n, err := strconv.ParseInt(v[0], 10, 64)
	return n, err == nil && strconv.FormatInt(n, 10) == v[0]
}

func headerIdentity(r *http.Request) (string, bool) {
	ids := r.Header.Values(identityHeader)
	if len(ids) != 1 {
		return "", false
	}
	return ids[0], true
}

var errInvalidAccount = badRequest{errors.New("invalid account")}

func (s *nodeServer) pinned(a cliowner.Account) error {
	if a.User != s.paired.User || a.Identity != s.paired.Identity {
		return ErrUnknownAccount
	}
	return nil
}

func (s *nodeServer) queryAccount(r *http.Request, extra ...string) (cliowner.Account, url.Values, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return cliowner.Account{}, nil, errInvalidAccount
	}
	allowed := map[string]bool{"user": true}
	for _, k := range extra {
		allowed[k] = true
	}
	for k, v := range q {
		if !allowed[k] || len(v) != 1 {
			return cliowner.Account{}, nil, errInvalidAccount
		}
	}
	identity, ok := headerIdentity(r)
	user, good := queryInt(q, "user")
	a := cliowner.Account{User: user, Identity: identity}
	if !ok || !good {
		return cliowner.Account{}, nil, errInvalidAccount
	}
	return a, q, s.pinned(a)
}

func (s *nodeServer) start(rw http.ResponseWriter, r *http.Request, _ string) {
	arrived := time.Now()
	if r.URL.RawQuery != "" {
		refuseNode(rw, errInvalidAccount)
		return
	}
	var spec NodeTurnSpec
	if err := DecodeStrict(r.Body, NodeMaxStartBody, &spec); err != nil {
		refuseNode(rw, badRequest{err})
		return
	}
	identity, ok := headerIdentity(r)
	switch {
	case !ok:
		refuseNode(rw, errInvalidAccount)
		return
	case identity != spec.Identity:
		refuseNode(rw, ErrUnknownAccount)
		return
	case s.pinned(cliowner.Account{User: spec.User, Identity: identity}) != nil:
		refuseNode(rw, ErrUnknownAccount)
		return
	case r.Context().Err() != nil:
		return
	}
	attached, err := s.w.startNodeAt(r.Context(), arrived, spec)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		refuseNode(rw, err)
		return
	}
	reply(rw, NodeStartReply{Attached: &attached})
}

func (s *nodeServer) list(rw http.ResponseWriter, r *http.Request, _ string) {
	a, _, err := s.queryAccount(r)
	if err != nil {
		refuseNode(rw, err)
		return
	}
	turns, err := s.w.NodeTurnList(a)
	if err != nil {
		refuseNode(rw, err)
		return
	}
	reply(rw, NodeTurnList{Turns: turns})
}

func refuseTurn(rw http.ResponseWriter, err error) {
	if errors.Is(err, errNoTurn) {
		writeNodeError(rw, http.StatusNotFound, "not_found", "unknown turn")
		return
	}
	refuseNode(rw, err)
}

func (s *nodeServer) info(rw http.ResponseWriter, r *http.Request, id string) {
	a, _, err := s.queryAccount(r)
	if err != nil {
		refuseNode(rw, err)
		return
	}
	t, err := s.w.NodeTurnOf(a, id)
	if err != nil {
		refuseTurn(rw, err)
		return
	}
	spec := t.Spec()
	reply(rw, NodeTurnInfo{ID: spec.ID, User: spec.User, Conversation: spec.Conversation, CLI: spec.CLI, Over: t.Over()})
}

func (s *nodeServer) events(rw http.ResponseWriter, r *http.Request, id string) {
	deadline := time.Now().Add(nodePollWait)
	a, q, err := s.queryAccount(r, "after")
	if err != nil {
		refuseNode(rw, err)
		return
	}
	after, ok := queryInt(q, "after")
	if !ok || after < 0 || after > NodeMaxTurnEvents {
		refuseNode(rw, badRequest{errors.New("invalid cursor")})
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), deadline)
	defer cancel()
	t, err := s.w.NodeTurnOfContext(ctx, a, id)
	if err != nil {
		switch {
		case r.Context().Err() != nil:
		case ctx.Err() != nil:
			reply(rw, eventsPage(nil, false))
		case errors.Is(err, errEndedByPerson):
			reply(rw, endedPage(int(after)))
		default:
			refuseTurn(rw, err)
		}
		return
	}
	events, done, _ := t.Wait(ctx, int(after))
	if r.Context().Err() != nil {
		return
	}
	page := eventsPage(events, done)
	reply(rw, page)
	if page.Done {
		t.tell()
	}
}

func showable(e Event) Event {
	if b, err := json.Marshal(e); err != nil || len(b)+replyOverhead >= NodePageBytes {
		return Event{Seq: e.Seq, Type: EventNotice, Text: "an event of the CLI could not be shown"}
	}
	return e
}

func eventsPage(events []Event, done bool) NodeEventsPage {
	size, n := replyOverhead, 0
	page := make([]Event, 0, min(len(events), NodePageEvents))
	for n < len(events) && n < NodePageEvents {
		e := showable(events[n])
		b, _ := json.Marshal(e)
		if size+len(b)+1 > NodePageBytes {
			break
		}
		size += len(b) + 1
		page = append(page, e)
		n++
	}
	return NodeEventsPage{Events: page, Done: done && n > 0 && n == len(events)}
}

func (s *nodeServer) stop(rw http.ResponseWriter, r *http.Request, id string) {
	a, _, err := s.queryAccount(r)
	if err != nil {
		refuseNode(rw, err)
		return
	}
	over, err := s.w.StopNode(a, id)
	if err != nil {
		refuseNode(rw, err)
		return
	}
	reply(rw, NodeStopReply{Over: &over})
}

func (s *nodeServer) questions(rw http.ResponseWriter, r *http.Request, _ string) {
	a, q, err := s.queryAccount(r, "conversation")
	if err != nil {
		refuseNode(rw, err)
		return
	}
	conversation, ok := queryInt(q, "conversation")
	if !ok || conversation <= 0 {
		refuseNode(rw, badRequest{errors.New("invalid conversation")})
		return
	}
	asked, err := s.w.NodeQuestions(a, conversation)
	if err != nil {
		refuseNode(rw, err)
		return
	}
	reply(rw, NodePermissionList{Requests: fitQuestions(asked)})
}

func fitQuestions(asked []PermissionRequest) []PermissionRequest {
	size, n := replyOverhead, 0
	for n < len(asked) && n < NodeMaxListed {
		b, err := json.Marshal(asked[n])
		if err != nil || size+len(b)+1 > NodePermissionBytes {
			break
		}
		size += len(b) + 1
		n++
	}
	return append([]PermissionRequest{}, asked[:n]...)
}

func (s *nodeServer) answer(rw http.ResponseWriter, r *http.Request, _ string) {
	if r.URL.RawQuery != "" {
		refuseNode(rw, errInvalidAccount)
		return
	}
	var req NodeAnswer
	if err := DecodeStrict(r.Body, NodeMaxSmallBody, &req); err != nil {
		refuseNode(rw, badRequest{err})
		return
	}
	identity, ok := headerIdentity(r)
	a := cliowner.Account{User: req.User, Identity: identity}
	if !ok || req.Conversation <= 0 || req.ID == "" || req.Allow == nil {
		refuseNode(rw, badRequest{errors.New("invalid answer")})
		return
	}
	if err := s.pinned(a); err != nil {
		refuseNode(rw, err)
		return
	}
	if err := s.w.NodeAnswerQuestion(a, req.Conversation, req.ID, *req.Allow); err != nil {
		refuseNode(rw, err)
		return
	}
	rw.WriteHeader(http.StatusNoContent)
}

func (s *nodeServer) filesAccount(rw http.ResponseWriter, r *http.Request) (cliowner.Account, int64, bool) {
	user, _ := strconv.ParseInt(r.PathValue("user"), 10, 64)
	conversation, _ := strconv.ParseInt(r.PathValue("conversation"), 10, 64)
	identity, ok := headerIdentity(r)
	if !ok || r.URL.RawQuery != "" {
		refuseNode(rw, errInvalidAccount)
		return cliowner.Account{}, 0, false
	}
	a := cliowner.Account{User: user, Identity: identity}
	if err := s.pinned(a); err != nil {
		refuseNode(rw, err)
		return cliowner.Account{}, 0, false
	}
	return a, conversation, true
}

func (s *nodeServer) filesPut(rw http.ResponseWriter, r *http.Request, _ string) {
	a, conversation, ok := s.filesAccount(rw, r)
	if !ok {
		return
	}
	if transfer := s.w.node.transfer; transfer != nil {
		transfer(rw, r, conversation, "files-put")
		return
	}
	env, tarStream, err := readPutBody(r)
	if err != nil {
		refuseNode(rw, err)
		return
	}
	a.CopyKey, a.CopyAdopt = r.Header.Get(copyKeyHeader), r.Header.Get(copyAdoptHeader) == "1"
	res, err := nodeFiles{s.w}.FilesPut(r.Context(), a, conversation, env.Limits, env.Remove, tarStream)
	if err != nil {
		refuseNode(rw, err)
		return
	}
	reply(rw, res)
}

func (s *nodeServer) filesCollect(rw http.ResponseWriter, r *http.Request, _ string) {
	a, conversation, ok := s.filesAccount(rw, r)
	if !ok {
		return
	}
	if transfer := s.w.node.transfer; transfer != nil {
		transfer(rw, r, conversation, "files-collect")
		return
	}
	var req collectRequest
	if !decodeBodyLimit(rw, r, &req, maxManifest) {
		return
	}
	out := &streamWriter{rw: rw}
	if err := (nodeFiles{s.w}).FilesCollect(r.Context(), a, conversation, req.Limits, req.Files, out); err != nil && !out.started {
		refuseNode(rw, err)
	}
}

func (s *nodeServer) filesRemove(rw http.ResponseWriter, r *http.Request, _ string) {
	a, conversation, ok := s.filesAccount(rw, r)
	if !ok {
		return
	}
	if transfer := s.w.node.transfer; transfer != nil {
		transfer(rw, r, conversation, "files-remove")
		return
	}
	removed, err := nodeFiles{s.w}.FilesRemove(r.Context(), a, conversation)
	if err != nil {
		refuseNode(rw, err)
		return
	}
	reply(rw, map[string]bool{"removed": removed})
}
