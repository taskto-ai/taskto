package cliworker

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/cliowner"
)

type nodeLoginBody struct {
	User *int64 `json:"user"`
	CLI  *CLI   `json:"cli"`
	Slot *Slot  `json:"slot"`
}

func linkShowable(raw string) bool {
	u, err := url.Parse(raw)
	return utf8.ValidString(raw) && len(raw) <= nodeMaxLoginURL && err == nil && u.Scheme == "https" && u.Host != "" && strings.IndexFunc(raw, unicode.IsSpace) < 0
}

func showableLogin(i LoginInfo) LoginInfo {
	i.Message = cut(strings.ToValidUTF8(i.Message, ""), nodeMaxLoginMessage)
	if i.URL != "" && !linkShowable(i.URL) {
		i.URL = ""
	}
	if !utf8.ValidString(i.Code) || len(i.Code) > nodeMaxLoginCode {
		i.Code = ""
	}
	if i.State == LoginWaiting && (i.URL == "" || (i.CLI != Claude && i.Code == "")) {
		i.State, i.URL, i.Code, i.Message = LoginFailed, "", "", ""
	}
	return i
}

func statusReply(st AuthStatus) NodeStatusReply {
	return NodeStatusReply{LoggedIn: &st.LoggedIn, Method: cut(strings.ToValidUTF8(st.Method, ""), nodeMaxLoginMethod)}
}

func (w *Worker) nodeLoginAccess(a cliowner.Account) error {
	if err := w.nodeAccess(a); err != nil && !errors.Is(err, errUnbound) {
		return err
	}
	return nil
}

func (w *Worker) nodeLoginOf(a cliowner.Account, cli CLI, slot Slot, attempt int64) (*Login, error) {
	if err := w.nodeLoginAccess(a); err != nil {
		return nil, err
	}
	l, ok := w.Login(a, cli, slot)
	if !ok || (attempt != 0 && l.attempt() != attempt) {
		return nil, ErrNoLogin
	}
	return l, nil
}

func (w *Worker) NodeStartLogin(ctx context.Context, a cliowner.Account, cli CLI, slot Slot) (LoginInfo, error) {
	if err := w.nodeLoginAccess(a); err != nil {
		return LoginInfo{}, err
	}
	l, err := w.startLogin(ctx, a, cli, slot)
	if err != nil {
		return LoginInfo{}, err
	}
	return shownLogin(l), nil
}

func shownLogin(l *Login) LoginInfo {
	info := l.Info()
	shown := showableLogin(info)
	if info.State == LoginWaiting && shown.State == LoginFailed {
		l.unshowable()
	}
	return shown
}

func (w *Worker) NodeLogin(a cliowner.Account, cli CLI, slot Slot, attempt int64) (LoginInfo, error) {
	l, err := w.nodeLoginOf(a, cli, slot, attempt)
	if err != nil {
		return LoginInfo{}, err
	}
	return shownLogin(l), nil
}

func (w *Worker) NodeSubmitLoginCode(a cliowner.Account, cli CLI, slot Slot, attempt int64, code string) error {
	l, err := w.nodeLoginOf(a, cli, slot, attempt)
	if err != nil {
		return err
	}
	return w.submitCode(l, code)
}

func (w *Worker) NodeCancelLogin(a cliowner.Account, cli CLI, slot Slot, attempt int64) error {
	l, err := w.nodeLoginOf(a, cli, slot, attempt)
	if err != nil {
		return err
	}
	l.stop()
	return nil
}

func (w *Worker) NodeStatus(ctx context.Context, a cliowner.Account, cli CLI, slot Slot) (AuthStatus, error) {
	if err := w.nodeLoginAccess(a); err != nil {
		return AuthStatus{}, err
	}
	if w.cfg.Bins[cli] == "" {
		return AuthStatus{}, ErrUnavailable
	}
	acct, err := w.resolve(a, false)
	if errors.Is(err, ErrUnknownAccount) {
		return AuthStatus{}, nil
	}
	if err != nil {
		return AuthStatus{}, err
	}
	if _, err := os.Lstat(w.cfg.Layout.Home(acct.home).ConfigOf(cli, slot)); errors.Is(err, fs.ErrNotExist) {
		return AuthStatus{}, nil
	}
	return w.Status(ctx, a, cli, slot)
}

func (w *Worker) NodeLogout(ctx context.Context, a cliowner.Account, cli CLI, slot Slot) error {
	if err := w.nodeLoginAccess(a); err != nil {
		return err
	}
	return w.Logout(ctx, a, cli, slot)
}

func (s *nodeServer) loginAccount(r *http.Request, user int64) (cliowner.Account, error) {
	identity, ok := headerIdentity(r)
	if !ok {
		return cliowner.Account{}, errInvalidAccount
	}
	a := cliowner.Account{User: user, Identity: identity}
	return a, s.pinned(a)
}

func (s *nodeServer) loginFromBody(r *http.Request) (cliowner.Account, CLI, Slot, error) {
	if r.URL.RawQuery != "" {
		return cliowner.Account{}, "", "", errInvalidAccount
	}
	var req nodeLoginBody
	if err := DecodeStrict(r.Body, NodeMaxSmallBody, &req); err != nil {
		return cliowner.Account{}, "", "", badRequest{err}
	}
	if req.User == nil || req.CLI == nil || req.Slot == nil || *req.User <= 0 {
		return cliowner.Account{}, "", "", badRequest{errors.New("invalid account")}
	}
	a, err := s.loginAccount(r, *req.User)
	if err != nil {
		return cliowner.Account{}, "", "", err
	}
	if !req.CLI.Valid() || !req.Slot.Valid() || req.Slot.Shared() {
		return cliowner.Account{}, "", "", badRequest{errors.New("invalid CLI or account")}
	}
	return a, *req.CLI, *req.Slot, nil
}

type loginTarget struct {
	a       cliowner.Account
	cli     CLI
	slot    Slot
	attempt int64
}

type attemptRule int

const (
	noAttempt attemptRule = iota
	optionalAttempt
	requiredAttempt
)

func (s *nodeServer) loginFromPath(r *http.Request, rule attemptRule) (loginTarget, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return loginTarget{}, errInvalidAccount
	}
	for k, v := range q {
		if (k != "slot" && (k != "attempt" || rule == noAttempt)) || len(v) != 1 {
			return loginTarget{}, errInvalidAccount
		}
	}
	user, _ := strconv.ParseInt(r.PathValue("user"), 10, 64)
	a, err := s.loginAccount(r, user)
	if err != nil {
		return loginTarget{}, err
	}
	t := loginTarget{a: a, cli: CLI(r.PathValue("cli")), slot: Slot(q.Get("slot"))}
	if !t.slot.Valid() || t.slot.Shared() {
		return loginTarget{}, errInvalidAccount
	}
	if _, present := q["attempt"]; present {
		n, ok := queryInt(q, "attempt")
		if !ok || n <= 0 {
			return loginTarget{}, errInvalidAccount
		}
		t.attempt = n
	} else if rule == requiredAttempt {
		return loginTarget{}, errInvalidAccount
	}
	return t, nil
}

func (s *nodeServer) startLogin(rw http.ResponseWriter, r *http.Request, _ string) {
	a, cli, slot, err := s.loginFromBody(r)
	if err == nil && r.Context().Err() != nil {
		return
	}
	var info LoginInfo
	if err == nil {
		info, err = s.w.NodeStartLogin(r.Context(), a, cli, slot)
	}
	if err != nil {
		if r.Context().Err() == nil {
			refuseNode(rw, err)
		}
		return
	}
	reply(rw, info)
}

func (s *nodeServer) pollLogin(rw http.ResponseWriter, r *http.Request, _ string) {
	t, err := s.loginFromPath(r, optionalAttempt)
	var info LoginInfo
	if err == nil {
		info, err = s.w.NodeLogin(t.a, t.cli, t.slot, t.attempt)
	}
	if err != nil {
		refuseNode(rw, err)
		return
	}
	reply(rw, info)
}

func (s *nodeServer) cancelLogin(rw http.ResponseWriter, r *http.Request, _ string) {
	t, err := s.loginFromPath(r, requiredAttempt)
	if err == nil {
		err = s.w.NodeCancelLogin(t.a, t.cli, t.slot, t.attempt)
	}
	if err != nil {
		refuseNode(rw, err)
		return
	}
	rw.WriteHeader(http.StatusNoContent)
}

func (s *nodeServer) loginCode(rw http.ResponseWriter, r *http.Request, _ string) {
	t, err := s.loginFromPath(r, requiredAttempt)
	if err == nil {
		var req NodeLoginCode
		if err = DecodeStrict(r.Body, NodeMaxSmallBody, &req); err != nil {
			err = badRequest{err}
		} else {
			err = s.w.NodeSubmitLoginCode(t.a, t.cli, t.slot, t.attempt, req.Code)
		}
	}
	if err != nil {
		refuseNode(rw, err)
		return
	}
	rw.WriteHeader(http.StatusNoContent)
}

func (s *nodeServer) status(rw http.ResponseWriter, r *http.Request, _ string) {
	t, err := s.loginFromPath(r, noAttempt)
	var st AuthStatus
	if err == nil {
		st, err = s.w.NodeStatus(r.Context(), t.a, t.cli, t.slot)
	}
	if err != nil {
		if r.Context().Err() == nil {
			refuseNode(rw, err)
		}
		return
	}
	reply(rw, statusReply(st))
}

func (s *nodeServer) logout(rw http.ResponseWriter, r *http.Request, _ string) {
	a, cli, slot, err := s.loginFromBody(r)
	if err == nil {
		err = s.w.NodeLogout(r.Context(), a, cli, slot)
	}
	if err != nil {
		if r.Context().Err() == nil {
			refuseNode(rw, err)
		}
		return
	}
	rw.WriteHeader(http.StatusNoContent)
}
