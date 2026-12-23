package cliworker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	nodeMaxLoginURL     = 2048
	nodeMaxLoginCode    = 256
	nodeMaxLoginMessage = 4096
	nodeMaxLoginMethod  = 64
)

type NodeLoginRequest struct {
	User int64 `json:"user"`
	CLI  CLI   `json:"cli"`
	Slot Slot  `json:"slot"`
}

type NodeLoginCode struct {
	Code string `json:"code"`
}

type NodeLoginReasonReply struct {
	Reason LoginReason `json:"reason"`
}

type NodeStatusReply struct {
	LoggedIn *bool  `json:"logged_in"`
	Method   string `json:"method,omitempty"`
}

func (s LoginState) valid() bool { return s.Final() || s == LoginStarting || s == LoginWaiting }

func (i LoginInfo) CheckNode(cli CLI, slot Slot) error {
	switch {
	case i.CLI != cli || i.Slot != slot:
		return errors.New("it describes another account")
	case !i.State.valid():
		return errors.New("an unknown sign-in state")
	case i.StartedAt.IsZero():
		return errors.New("no start time")
	case i.NeedsCode != (cli == Claude):
		return errors.New("a wrong need for a code")
	case i.State == LoginWaiting && (i.URL == "" || (cli != Claude && i.Code == "")):
		return errors.New("a waiting sign-in without its link or code")
	case i.Reason != "":
		return errors.New("a reason outside its own route")
	case len(i.URL) > nodeMaxLoginURL || len(i.Code) > nodeMaxLoginCode || len(i.Message) > nodeMaxLoginMessage:
		return errors.New("a sign-in field is too long")
	}
	if i.URL != "" {
		u, err := url.Parse(i.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || strings.ContainsAny(i.URL, " \t\r\n") {
			return errors.New("the sign-in link is not an https address")
		}
	}
	return nil
}

var recognizedMethods = []string{"claude.ai", "console", "oauth_token", "api_key", "chatgpt", "oauth", "bedrock", "vertex", "foundry"}

func recognizedMethod(method string) string {
	if slices.Contains(recognizedMethods, method) {
		return method
	}
	return ""
}

var ErrNotOnComputer = errors.New("the computer does not have this CLI")

func loginLimit(status int) replyLimit {
	return replyLimit{bytes: NodeMaxSmallReply, timeout: NodeCallTimeout, status: status}
}

func notOnComputer(err error) error {
	if errors.Is(err, ErrUnavailable) {
		return ErrNotOnComputer
	}
	return err
}

func (c *Remote) checkLoginTarget(cli CLI, slot Slot) error {
	if !c.strict {
		return ErrNotNodeStart
	}
	if !cli.OnComputer() || !slot.Valid() || slot.Shared() {
		return errors.New("invalid CLI or account")
	}
	return nil
}

func (c *Remote) nodeLogin(ctx context.Context, a cliowner.Account, cli CLI, slot Slot, method, path string, in any) (LoginInfo, error) {
	if err := c.checkLoginTarget(cli, slot); err != nil {
		return LoginInfo{}, err
	}
	var info LoginInfo
	if err := c.doLimit(ctx, a, method, path, in, &info, loginLimit(http.StatusOK), NodeMaxSmallBody); err != nil {
		return LoginInfo{}, notOnComputer(err)
	}
	if err := info.CheckNode(cli, slot); err != nil {
		return LoginInfo{}, fmt.Errorf("%w: %w", ErrBadReply, err)
	}
	info.URLTrusted = SignInURLTrusted(cli, info.URL)
	return info, nil
}

func (c *Remote) nodeAck(ctx context.Context, a cliowner.Account, cli CLI, slot Slot, method, path string, in any) error {
	if err := c.checkLoginTarget(cli, slot); err != nil {
		return err
	}
	return notOnComputer(c.doLimit(ctx, a, method, path, in, nil, loginLimit(http.StatusNoContent), NodeMaxSmallBody))
}

func (c *Remote) NodeStartLogin(ctx context.Context, a cliowner.Account, cli CLI, slot Slot) (LoginInfo, error) {
	return c.nodeLogin(ctx, a, cli, slot, http.MethodPost, "/logins", NodeLoginRequest{User: a.User, CLI: cli, Slot: slot})
}

func AttemptOf(started time.Time) int64 {
	if started.IsZero() {
		return 0
	}
	return started.UnixNano()
}

func loginPath(user int64, cli CLI, slot Slot, suffix string, attempt int64) string {
	p := accountPath("/logins/", user, cli, slot, suffix)
	if attempt == 0 {
		return p
	}
	sep := "?"
	if slot != "" {
		sep = "&"
	}
	return p + sep + "attempt=" + strconv.FormatInt(attempt, 10)
}

func (c *Remote) NodeLogin(ctx context.Context, a cliowner.Account, cli CLI, slot Slot, attempt int64) (LoginInfo, error) {
	info, err := c.nodeLogin(ctx, a, cli, slot, http.MethodGet, loginPath(a.User, cli, slot, "", attempt), nil)
	if err == nil && attempt != 0 && AttemptOf(info.StartedAt) != attempt {
		return LoginInfo{}, fmt.Errorf("%w: it describes another sign-in", ErrBadReply)
	}
	return info, err
}

func (c *Remote) NodeLoginReason(ctx context.Context, a cliowner.Account, cli CLI, slot Slot, attempt int64) (LoginReason, error) {
	if err := c.checkLoginTarget(cli, slot); err != nil {
		return "", err
	}
	if attempt <= 0 {
		return "", ErrNoLogin
	}
	var out NodeLoginReasonReply
	if err := c.doLimit(ctx, a, http.MethodGet, loginPath(a.User, cli, slot, "/reason", attempt), nil, &out, loginLimit(http.StatusOK), 0); err != nil {
		return "", err
	}
	if out.Reason != "" && !out.Reason.Valid() {
		return "", fmt.Errorf("%w: an unknown reason", ErrBadReply)
	}
	return out.Reason, nil
}

func (c *Remote) NodeSubmitLoginCode(ctx context.Context, a cliowner.Account, cli CLI, slot Slot, attempt int64, code string) error {
	code, valid := LoginCode(code)
	if !valid {
		return ErrBadCode
	}
	if attempt <= 0 {
		return ErrNoLogin
	}
	return c.nodeAck(ctx, a, cli, slot, http.MethodPost, loginPath(a.User, cli, slot, "/code", attempt), NodeLoginCode{Code: code})
}

func (c *Remote) NodeCancelLogin(ctx context.Context, a cliowner.Account, cli CLI, slot Slot, attempt int64) error {
	if attempt <= 0 {
		return ErrNoLogin
	}
	return c.nodeAck(ctx, a, cli, slot, http.MethodDelete, loginPath(a.User, cli, slot, "", attempt), nil)
}

func (c *Remote) NodeLogout(ctx context.Context, a cliowner.Account, cli CLI, slot Slot) error {
	return c.nodeAck(ctx, a, cli, slot, http.MethodPost, "/logout", NodeLoginRequest{User: a.User, CLI: cli, Slot: slot})
}

func (c *Remote) NodeStatus(ctx context.Context, a cliowner.Account, cli CLI, slot Slot) (AuthStatus, error) {
	if err := c.checkLoginTarget(cli, slot); err != nil {
		return AuthStatus{}, err
	}
	var st NodeStatusReply
	if err := c.doLimit(ctx, a, http.MethodGet, accountPath("/status/", a.User, cli, slot, ""), nil, &st, loginLimit(http.StatusOK), 0); err != nil {
		return AuthStatus{}, notOnComputer(err)
	}
	if st.LoggedIn == nil || len(st.Method) > nodeMaxLoginMethod {
		return AuthStatus{}, fmt.Errorf("%w: a status that is not one", ErrBadReply)
	}
	return AuthStatus{LoggedIn: *st.LoggedIn, Method: recognizedMethod(st.Method)}, nil
}
