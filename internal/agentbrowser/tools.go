package agentbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliworker"
)

type toolArgs struct {
	Browser browser.Kind `json:"browser"`
	Tab     string       `json:"tab"`
	URL     string       `json:"url"`
	Ref     string       `json:"ref"`
	Text    *string      `json:"text"`
	Submit  bool         `json:"submit"`
	Key     string       `json:"key"`
	Reason  string       `json:"reason"`
	Message string       `json:"message"`
}

var allowed = map[string][]string{
	"browser_tabs":     {},
	"browser_open":     {"url"},
	"browser_navigate": {"tab", "url"},
	"browser_snapshot": {"tab"},
	"browser_click":    {"tab", "ref"},
	"browser_type":     {"tab", "ref", "text", "submit"},
	"browser_press":    {"tab", "key"},
	"browser_close":    {"tab"},
	"browser_help":     {"tab", "reason", "message"},
}

var ops = map[string]browser.Op{
	"browser_tabs":     browser.OpTabs,
	"browser_open":     browser.OpOpen,
	"browser_navigate": browser.OpNavigate,
	"browser_snapshot": browser.OpSnapshot,
	"browser_click":    browser.OpClick,
	"browser_type":     browser.OpType,
	"browser_press":    browser.OpPress,
	"browser_close":    browser.OpClose,
	"browser_help":     browser.OpFront,
}

var helpReasons = map[string]bool{"login": true, "captcha": true, "two_factor": true, "other": true}

func refuse(status int, format string, args ...any) error {
	return &agenttools.Refusal{Status: status, Message: fmt.Sprintf(format, args...)}
}

const signInNote = "This page asks for a password. Don't ask the user for it in the chat, and don't " +
	"submit the form: if you need to be signed in, call browser_help (reason login) so they sign in " +
	"themselves in the browser."

const computerSignInNote = "This page asks for a password. Don't ask the user for it in the chat, and don't " +
	"submit the form: if you need to be signed in, call browser_help (reason login) so they sign in " +
	"themselves in the browser window on their own computer."

const helpEnd = "End your turn now, saying in one short sentence what they need to do. They will reply " +
	"when they are done, or that they won't do it now; then take a new snapshot before you go on."

const serverHelpNote = "The user now sees your message and is asked to take over the browser. " + helpEnd

const computerHelpNote = "The user now sees your message, and the page was raised in the browser window on their " +
	"own computer: there is no live view, so they are asked to look at that window. " + helpEnd

const unconfirmed = " The last action may or may not have happened: take a new browser_tabs or browser_snapshot before repeating it."

func decodeArgs(name string, raw json.RawMessage) (toolArgs, error) {
	var fields map[string]json.RawMessage
	if len(strings.TrimSpace(string(raw))) == 0 {
		raw = json.RawMessage("{}")
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return toolArgs{}, refuse(http.StatusBadRequest, "invalid arguments: one JSON object expected")
	}
	ok := map[string]bool{"browser": name != "browser_help"}
	for _, f := range allowed[name] {
		ok[f] = true
	}
	for f := range fields {
		if !ok[f] {
			return toolArgs{}, refuse(http.StatusBadRequest, "invalid arguments: %s doesn't take %q", name, f)
		}
	}
	var a toolArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return toolArgs{}, refuse(http.StatusBadRequest, "invalid arguments: %v", err)
	}
	if a.Browser == "" {
		a.Browser = browser.Personal
	}
	return a, nil
}

func (s *Service) Call(ctx context.Context, workspace, user, conversation int64, name string, raw json.RawMessage) (any, error) {
	op, known := ops[name]
	if !known {
		return nil, refuse(http.StatusNotFound, "unknown tool")
	}
	rt, err := s.target(ctx, user, workspace)
	if err != nil {
		return nil, toolError(ctx, name, err, false)
	}
	a, err := decodeArgs(name, raw)
	if err != nil {
		return nil, err
	}
	action := browser.Action{Op: op, Browser: a.Browser, Tab: a.Tab, URL: a.URL, Ref: a.Ref, Submit: a.Submit, Key: a.Key}
	if a.Text != nil {
		action.Text = *a.Text
	} else if name == "browser_type" {
		return nil, refuse(http.StatusBadRequest, "text is needed")
	}
	if name == "browser_help" {
		if !helpReasons[a.Reason] {
			return nil, refuse(http.StatusBadRequest, "reason must be login, captcha, two_factor or other")
		}
		if a.Message = strings.TrimSpace(a.Message); a.Message == "" || utf8.RuneCountInString(a.Message) > 500 {
			return nil, refuse(http.StatusBadRequest, "message must say in up to 500 characters what the user should do")
		}
	}
	if err := action.Check(); err != nil {
		return nil, toolError(ctx, name, err, false)
	}
	res, err := s.act(ctx, user, rt, name, action)
	if err != nil {
		return nil, err
	}
	slog.DebugContext(ctx, "browser tool", "tool", name, "user", user, "conversation", conversation)
	switch name {
	case "browser_tabs":
		return map[string]any{"browser": a.Browser, "tabs": res.Tabs}, nil
	case "browser_snapshot":
		out := map[string]any{"tab": a.Tab, "snapshot": res.Snapshot}
		if a.Browser == browser.Personal && browser.HasPasswordField(res.Snapshot) {
			out["note"] = signInNote
			if rt.computer {
				out["note"] = computerSignInNote
			}
		}
		return out, nil
	case "browser_close":
		return map[string]any{"closed": a.Tab}, nil
	case "browser_help":
		slog.InfoContext(ctx, "the agent asked the user to take over the browser", "user", user, "conversation", conversation, "reason", a.Reason)
		note := serverHelpNote
		if rt.computer {
			note = computerHelpNote
		}
		return map[string]any{"status": "waiting_for_user", "tab": res.Tab, "note": note}, nil
	}
	return map[string]any{"tab": res.Tab}, nil
}

func (s *Service) act(ctx context.Context, user int64, rt route, name string, action browser.Action) (browser.Result, error) {
	guarded := action.Op != browser.OpTabs
	if guarded {
		release, err := s.turn(ctx, user, rt, action)
		if errors.Is(err, errUserInControl) {
			return browser.Result{}, toolError(ctx, name, err, false)
		}
		if err != nil {
			return browser.Result{}, err
		}
		defer release()
	}
	rt, err := s.bound(ctx, user, rt)
	if err == nil && guarded {
		err = s.endLoginsBefore(ctx, user, rt, action)
	}
	if err != nil {
		return browser.Result{}, toolError(ctx, name, err, false)
	}
	res, err := rt.b.Do(ctx, rt.acct, action)
	if guarded {
		late := s.endLoginsAfter(ctx, user, rt, action.Browser)
		if errors.Is(late, errOwnLoginAfter) || (err == nil && late != nil) {
			return browser.Result{}, actedError(toolError(ctx, name, late, rt.computer))
		}
	}
	if err = s.released(ctx, user, rt, err); err != nil {
		return browser.Result{}, toolError(ctx, name, err, rt.computer)
	}
	return res, nil
}

func (s *Service) turn(ctx context.Context, user int64, rt route, action browser.Action) (release func(), err error) {
	if rt.computer || action.Op == browser.OpSnapshot {
		return s.turns.take(ctx, user, action.Browser)
	}
	var linger time.Duration
	if mayOpenWindows[action.Op] {
		linger = s.times.popup
	}
	return s.turns.takeToAct(ctx, user, action.Browser, s.times, linger)
}

var mayOpenWindows = map[browser.Op]bool{browser.OpClick: true, browser.OpType: true, browser.OpPress: true}

func actedError(err error) error {
	var r *agenttools.Refusal
	if !errors.As(err, &r) || strings.HasSuffix(r.Message, unconfirmed) {
		return err
	}
	told := *r
	told.Message = strings.TrimSuffix(told.Message, ".") + "." + unconfirmed
	return &told
}

func toolError(ctx context.Context, name string, err error, computer bool) error {
	var bad *browser.BadAction
	if f, ok := routeFailure(err); ok {
		return &agenttools.Refusal{Status: f.status, Message: f.message, Code: f.code}
	}
	var coded *apierr.Error
	var nu notUsable
	var moved *browser.Withdrawn
	maybe := ""
	if computer && name != "browser_tabs" && name != "browser_snapshot" && (!errors.As(err, &moved) || moved.Sent) {
		maybe = unconfirmed
	}
	switch {
	case errors.As(err, &bad):
		return refuse(http.StatusBadRequest, "%s", err.Error())
	case errors.As(err, &coded):
		if !errors.As(err, &moved) {
			maybe = ""
		}
		return &agenttools.Refusal{Status: coded.Status, Message: coded.Msg + maybe, Code: coded.Code}
	case errors.As(err, &nu):
		return &agenttools.Refusal{Status: http.StatusConflict, Message: err.Error(), Code: unusable(err)}
	case errors.Is(err, browser.ErrOwnServer):
		return &agenttools.Refusal{Status: http.StatusConflict, Code: apierr.CodeBrowserOwnServer, Message: ownServerNote}
	case errors.Is(err, browser.ErrNodeOffline):
		return &agenttools.Refusal{Status: http.StatusServiceUnavailable, Code: apierr.CodeBrowserNodeOffline,
			Message: "The user's computer isn't answering. Don't retry in a loop: ask the user to check that it is on and online." + maybe}
	case errors.Is(err, browser.ErrNodePaused):
		return &agenttools.Refusal{Status: http.StatusConflict, Code: apierr.CodeNodePaused,
			Message: "The user paused their computer, so no browser starts there. Don't retry: ask them to resume it."}
	case errors.Is(err, browser.ErrNodeUnsafe):
		return &agenttools.Refusal{Status: http.StatusConflict, Code: apierr.CodeNodeAccountUnsafe,
			Message: "The account on the user's computer can act as an administrator, or that could not be checked, so no browser starts there. Don't retry: ask them to look at the taskto app there, or to run taskto node doctor."}
	case errors.Is(err, browser.ErrNoDisplay):
		return &agenttools.Refusal{Status: http.StatusConflict, Code: apierr.CodeBrowserNoDisplay,
			Message: "Nobody is signed in to the desktop on the user's computer, so the personal browser has no screen. Ask them to sign in there, or use the testing browser."}
	case errors.Is(err, browser.ErrNodeUnavailable):
		return refuse(http.StatusServiceUnavailable, "%s", err.Error())
	case errors.Is(err, browser.ErrNodeFailed):
		return &agenttools.Refusal{Status: http.StatusBadGateway, Code: apierr.CodeBrowserUnusable,
			Message: "The browser on the user's computer failed: ask the user to look at it." + maybe}
	case errors.Is(err, browser.ErrNoTab):
		return refuse(http.StatusNotFound, "%s%s", err.Error(), maybe)
	case errors.Is(err, browser.ErrStaleRef), errors.Is(err, browser.ErrNotAgentTab):
		return refuse(http.StatusConflict, "%s", err.Error())
	case errors.Is(err, browser.ErrUnavailable), errors.Is(err, browser.ErrBusy), errors.Is(err, browser.ErrClosed), errors.Is(err, browser.ErrNotRunning), errors.Is(err, browser.ErrAccountClosing), errors.Is(err, cliworker.ErrForgotten):
		return refuse(http.StatusServiceUnavailable, "%s", err.Error())
	case errors.Is(err, browser.ErrUnreachable):
		return &agenttools.Refusal{Status: http.StatusServiceUnavailable, Message: cliaccounts.ErrNotReady.Error(), Code: apierr.CodeCLIWorkerNotReady}
	case ctx.Err() != nil:
		return ctx.Err()
	}
	slog.WarnContext(ctx, "browser tool failed", "tool", name, "err", err)
	msg := firstLine(err.Error())
	for _, prefix := range pageErrors {
		if strings.HasPrefix(msg, prefix) {
			return refuse(http.StatusBadGateway, "%s", msg)
		}
	}
	return refuse(http.StatusBadGateway, "the browser failed: try again, or ask the user to look at it")
}

var pageErrors = []string{"the page didn't load: ", "in the page: ", "the page stopped answering", "the browser stopped"}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 500 {
		s = s[:500]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}
