package cliworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

type LoginState string

const (
	LoginStarting  LoginState = "starting"
	LoginWaiting   LoginState = "waiting"
	LoginConnected LoginState = "connected"
	LoginFailed    LoginState = "failed"
	LoginExpired   LoginState = "expired"
	LoginCancelled LoginState = "cancelled"
)

func (s LoginState) Final() bool {
	return s == LoginConnected || s == LoginFailed || s == LoginExpired || s == LoginCancelled
}

type LoginInfo struct {
	CLI        CLI         `json:"cli"`
	Slot       Slot        `json:"slot,omitempty"`
	State      LoginState  `json:"state"`
	URL        string      `json:"url,omitempty"`
	URLTrusted bool        `json:"url_trusted"`
	Code       string      `json:"code,omitempty"`
	NeedsCode  bool        `json:"needs_code"`
	Message    string      `json:"message,omitempty"`
	StartedAt  time.Time   `json:"started_at"`
	Reason     LoginReason `json:"reason,omitempty"`
}

type AuthStatus struct {
	LoggedIn bool   `json:"logged_in"`
	Method   string `json:"method,omitempty"`
}

var signInHosts = map[CLI][]string{
	Claude: {"claude.ai", "claude.com", "anthropic.com"},
	Codex:  {"auth.openai.com", "chatgpt.com", "openai.com"},
	Grok:   {"x.ai", "grok.com"},

	Antigravity: {"accounts.google.com", "antigravity.google"},
}

func loginCommand(cli CLI) []string {
	switch cli {
	case Claude:
		return []string{"auth", "login", "--claudeai"}
	case Codex:
		return []string{"login", "--device-auth"}
	case Antigravity:
		return []string{"acp", "--login"}
	default:
		return []string{"login", "--device-auth"}
	}
}

func logoutCommand(cli CLI) []string {
	if cli == Claude {
		return []string{"auth", "logout"}
	}
	return []string{"logout"}
}

type Login struct {
	acct account
	cli  CLI
	slot Slot

	mu     sync.Mutex
	wmu    sync.Mutex
	info   LoginInfo
	out    []byte
	stdin  io.WriteCloser
	cancel context.CancelFunc
	done   chan struct{}
	ready  chan struct{}
	unlock func()

	private bool
}

func (l *Login) attempt() int64 { return l.Info().StartedAt.UnixNano() }

func (l *Login) ended() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

func (l *Login) Info() LoginInfo {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.info
}

func (l *Login) Done() <-chan struct{} { return l.done }

var (
	ErrNoLogin      = errors.New("no sign-in is in progress")
	ErrNoCodeNeeded = errors.New("this sign-in doesn't take a code")
	ErrBadCode      = errors.New("the code must be 1 to 512 printable characters")
)

var loginTimeout = 15 * time.Minute

var loginClock = time.Now

var errAttemptOutOfRange = errors.New("the computer's clock is out of range")

type loginKey struct {
	id   string
	cli  CLI
	slot Slot
}

func (w *Worker) StartLogin(a cliowner.Account, cli CLI, slot Slot) (*Login, error) {
	return w.startLogin(context.Background(), a, cli, slot)
}

func (w *Worker) startLogin(request context.Context, a cliowner.Account, cli CLI, slot Slot) (*Login, error) {
	if !cli.Valid() || !slot.Valid() || slot.Shared() {
		return nil, fmt.Errorf("invalid CLI or account")
	}
	bin := w.bin(cli)
	if bin == "" {
		return nil, ErrUnavailable
	}
	acct, err := w.resolve(a, true)
	if err != nil {
		return nil, err
	}
	w.awaitFinishedLogin(request, loginKey{acct.id, cli, slot})
	held := w.held()
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil, ErrClosed
	}
	if w.revoked {
		w.mu.Unlock()
		return nil, ErrRevoked
	}
	if err := w.admissible(acct, cli, slot); err != nil {
		w.mu.Unlock()
		return nil, err
	}
	key := loginKey{acct.id, cli, slot}
	if old := w.logins[key]; old != nil && (!old.Info().State.Final() || (w.node != nil && !old.ended())) {
		w.mu.Unlock()
		return old, nil
	}
	if err := request.Err(); err != nil {
		w.mu.Unlock()
		return nil, err
	}
	if held != nil {
		w.mu.Unlock()
		return nil, held
	}
	if w.paused {
		w.mu.Unlock()
		return nil, ErrPaused
	}
	started := loginClock().UTC()
	floor := w.lastLogin
	if floor.Before(time.Unix(0, 0)) {
		floor = time.Unix(0, 0)
	}
	if !started.After(floor) {
		started = floor.Add(time.Nanosecond)
	}
	if w.node != nil && started.After(time.Unix(0, math.MaxInt64)) {
		w.mu.Unlock()
		return nil, errAttemptOutOfRange
	}
	unlock, err := w.lockLogin(cli, slot)
	if err != nil {
		w.mu.Unlock()
		return nil, err
	}
	w.lastLogin = started
	ctx, cancel := context.WithTimeout(context.Background(), loginTimeout)
	l := &Login{
		acct: acct, cli: cli, slot: slot, cancel: cancel, done: make(chan struct{}), ready: make(chan struct{}), unlock: unlock, private: w.node != nil,
		info: LoginInfo{CLI: cli, Slot: slot, State: LoginStarting, StartedAt: started, NeedsCode: cli.takesLoginCode()},
	}
	w.logins[key] = l
	w.loginRuns[l] = struct{}{}
	w.wg.Add(1)
	w.mu.Unlock()

	go func() {
		defer w.wg.Done()
		defer func() {
			w.mu.Lock()
			delete(w.loginRuns, l)
			w.mu.Unlock()
		}()
		if w.node != nil && w.node.login != nil {
			w.node.login(ctx, l, bin)
			return
		}
		w.runLogin(ctx, l, bin)
	}()
	select {
	case <-l.ready:
	case <-time.After(15 * time.Second):
	}
	return l, nil
}

func (w *Worker) Login(a cliowner.Account, cli CLI, slot Slot) (*Login, bool) {
	if w.retired(a.Identity) {
		return nil, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	l := w.logins[loginKey{a.Identity, cli, slot}]
	if l == nil || l.acct.user != a.User {
		return nil, false
	}
	return l, true
}

func (w *Worker) SubmitLoginCode(a cliowner.Account, cli CLI, slot Slot, code string) error {
	l, ok := w.Login(a, cli, slot)
	if !ok {
		return ErrNoLogin
	}
	return w.submitCode(l, code)
}

func (w *Worker) submitCode(l *Login, code string) error {
	if l.Info().State.Final() {
		return ErrNoLogin
	}
	if !l.Info().NeedsCode {
		return ErrNoCodeNeeded
	}
	code, valid := LoginCode(code)
	if !valid {
		return ErrBadCode
	}
	if l.cli == Antigravity {
		input, err := AntigravityLoginInput(code)
		if err != nil {
			return err
		}
		code = strings.TrimSuffix(string(input), "\n")
	}
	l.wmu.Lock()
	defer l.wmu.Unlock()
	l.mu.Lock()
	stdin, final := l.stdin, l.info.State.Final()
	l.mu.Unlock()
	if stdin == nil || final {
		return ErrNoLogin
	}
	if _, err := io.WriteString(stdin, code+"\n"); err != nil {
		if w.node != nil {
			return ErrNoLogin
		}
		return err
	}
	if l.cli == Antigravity {
		go w.confirmAfterCode(l)
	}
	return nil
}

func (w *Worker) confirmAfterCode(l *Login) {
	deadline := time.After(agyConfirmWindow)
	for {
		select {
		case <-deadline:
			return
		case <-l.done:
			return
		case <-time.After(agyConfirmEvery):
		}
		ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), holdsRecord{}, true), 20*time.Second)
		st, err := w.status(ctx, l.acct, l.cli, l.slot)
		cancel()
		if err == nil && st.LoggedIn {
			l.finish(LoginConnected, "")
			l.cancel()
			return
		}
	}
}

func LoginCode(code string) (string, bool) {
	code = strings.TrimSpace(code)
	valid := code != "" && len(code) <= 512 && strings.IndexFunc(code, func(r rune) bool { return r < 0x21 || r > 0x7e }) < 0
	return code, valid
}

func (w *Worker) CancelLogin(a cliowner.Account, cli CLI, slot Slot) {
	if l, ok := w.Login(a, cli, slot); ok {
		l.stop()
	}
}

func (l *Login) stop() {
	l.mu.Lock()
	if !l.info.State.Final() {
		l.info.State = LoginCancelled
	}
	l.mu.Unlock()
	l.cancel()
}

var (
	ansiEscape  = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)`)
	urlPattern  = regexp.MustCompile(`https://[^\s"'<>]+`)
	codePattern = regexp.MustCompile(`\b[A-Z0-9]{4,5}-[A-Z0-9]{4,6}\b`)
)

func (w *Worker) runLogin(ctx context.Context, l *Login, bin string) {
	defer l.close()
	defer l.cancel()
	defer func() {
		select {
		case <-l.ready:
		default:
			close(l.ready)
		}
	}()
	record := w.loginRecord("login", l.cli, l.slot)
	cmd, header, err := w.helperCommand(l.acct, helperRequest{Op: "exec", CLI: l.cli, Slot: l.slot, Bin: bin, Args: loginCommand(l.cli), Record: record, KeepTools: true})
	if err != nil {
		l.fail(LoginNotStarted, "the worker could not start the sign-in")
		slog.Error("cliworker: login", "cli", l.cli, "err", err)
		return
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		l.fail(LoginNotStarted, w.loginFailure("the CLI could not start", err))
		return
	}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := w.launch(cmd); err != nil {
		if errors.Is(err, ErrRevoked) {
			l.finish(LoginCancelled, "")
			return
		}
		l.fail(LoginNotStarted, w.loginFailure("the CLI could not start", err))
		return
	}
	defer w.trackGroup(cmd.Process.Pid, l.acct.id, l.cli, l.slot)()
	defer w.holdUntilRecordGone(record, cmd.Process.Pid)
	if _, err := stdin.Write(header); err != nil {
		l.fail(LoginNotStarted, w.loginFailure("the CLI could not start", err))
		_ = signalGroup(cmd.Process.Pid, sigKill)
		_ = cmd.Wait()
		return
	}
	l.mu.Lock()
	l.stdin = stdin
	l.mu.Unlock()
	pgid := cmd.Process.Pid
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = signalGroup(pgid, sigTerm)
			select {
			case <-stopped:
			case <-time.After(w.cfg.StopGrace):
				_ = signalGroup(pgid, sigKill)
			}
		case <-stopped:
		}
	}()

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 4096)
		for {
			n, err := pr.Read(buf)
			if n > 0 {
				l.output(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	unreaped := waitLeader(pgid)
	if unreaped {
		close(stopped)
		_ = signalGroup(pgid, sigKill)
	}
	waitErr := cmd.Wait()
	_ = pw.Close()
	<-readDone
	if !unreaped {
		close(stopped)
		_ = signalGroup(pgid, sigKill)
	}

	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		l.expire()
		return
	case ctx.Err() != nil:
		l.finish(LoginCancelled, "")
		return
	case waitErr != nil:
		l.fail(LoginCLIRefused, l.lastWords(w.node != nil))
		return
	}
	w.confirmLogin(ctx, l)
}

func (w *Worker) confirmLogin(ctx context.Context, l *Login) {
	base := context.Background()
	if w.node != nil {
		base = ctx
	}
	statusCtx, cancel := context.WithTimeout(base, 30*time.Second)
	defer cancel()
	st, err := w.status(context.WithValue(statusCtx, holdsRecord{}, true), l.acct, l.cli, l.slot)
	switch {
	case err != nil:
		l.fail(LoginStatusUnreadable, w.loginFailure("the CLI finished, but its status could not be read", err))
	case !st.LoggedIn:
		l.fail(LoginNotSignedIn, "the CLI finished, but it isn't signed in")
	default:
		l.finish(LoginConnected, "")
	}
}

func exitCodeOf(err error) (int, bool) {
	var exited interface{ ExitCode() int }
	if errors.As(err, &exited) {
		return exited.ExitCode(), true
	}
	return 0, false
}

func (l *Login) output(b []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.private && l.info.State.Final() {
		return
	}
	if len(l.out) < 16<<10 {
		l.out = append(l.out, b...)
	}
	text := settledText(ansiEscape.ReplaceAllString(string(l.out), ""))
	if l.info.URL == "" || !l.info.URLTrusted {
		if u, trusted := signInURL(l.cli, text); u != "" && (l.info.URL == "" || trusted) {
			l.info.URL, l.info.URLTrusted = u, trusted
		}
	}
	if !l.cli.takesLoginCode() && l.info.Code == "" {
		l.info.Code = oneTimeCode(text)
	}
	complete := l.info.URL != "" && (l.cli.takesLoginCode() || l.info.Code != "")
	active := l.info.State == LoginStarting || l.info.State == LoginWaiting
	if l.private && complete && active && !challengeShowable(l.info) {
		l.info.State, l.info.Reason = LoginFailed, LoginLinkNotRecognised
		l.info.URL, l.info.Code, l.info.Message = "", "", ""
		l.cancel()
		select {
		case <-l.ready:
		default:
			close(l.ready)
		}
		return
	}
	if complete && l.info.State == LoginStarting {
		l.info.State = LoginWaiting
		close(l.ready)
	}
}

func settledText(text string) string {
	return text[:strings.LastIndexAny(text, " \t\r\n")+1]
}

func oneTimeCode(text string) string {
	lines := strings.Split(text, "\n")
	mention := -10
	for i, line := range lines {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "code") && !strings.Contains(lower, "https://") {
			mention = i
		}
		if i-mention > 3 || strings.Contains(line, "https://") {
			continue
		}
		if m := codePattern.FindString(line); m != "" {
			return m
		}
	}
	return ""
}

func signInURL(cli CLI, text string) (string, bool) {
	first := ""
	for _, raw := range urlPattern.FindAllString(text, -1) {
		raw = strings.TrimRight(raw, ".,;:)")
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			continue
		}
		if first == "" {
			first = raw
		}
		if signInHostTrusted(cli, strings.ToLower(u.Hostname())) {
			return raw, true
		}
	}
	return first, false
}

func signInHostTrusted(cli CLI, host string) bool {
	for _, h := range signInHosts[cli] {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	return false
}

func SignInURLTrusted(cli CLI, raw string) bool {
	found, trusted := signInURL(cli, raw)
	return trusted && found == raw
}

func (w *Worker) loginRecord(kind string, cli CLI, slot Slot) string {
	name := string(slot)
	if name == "" {
		name = "0"
	}
	return w.nodeRecord(kind, string(cli)+"-"+name)
}

func (w *Worker) loginFailure(text string, err error) string {
	if w.node != nil || err == nil {
		return text
	}
	return text + ": " + err.Error()
}

func (l *Login) lastWords(private bool) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if private {
		return "the CLI's sign-in failed"
	}
	text := strings.TrimSpace(ansiEscape.ReplaceAllString(string(l.out), ""))
	lines := strings.Split(text, "\n")
	if len(lines) > 3 {
		lines = lines[len(lines)-3:]
	}
	msg := strings.TrimSpace(strings.Join(lines, " "))
	if msg == "" {
		return "the CLI's sign-in failed"
	}
	return cut(msg, 512)
}

func (w *Worker) Status(ctx context.Context, a cliowner.Account, cli CLI, slot Slot) (AuthStatus, error) {
	acct, err := w.resolve(a, true)
	if err != nil {
		return AuthStatus{}, err
	}
	return w.status(ctx, acct, cli, slot)
}

func (w *Worker) status(ctx context.Context, acct account, cli CLI, slot Slot) (AuthStatus, error) {
	return w.statusWith(ctx, acct, cli, slot, false)
}

var errStatusOutput = errors.New("unexpected status output")

func statusCommand(cli CLI) []string {
	if cli == Claude {
		return []string{"auth", "status", "--json"}
	}
	return []string{"login", "status"}
}

func readStatus(cli CLI, out, errOut []byte, err error) (AuthStatus, error) {
	code, exited := exitCodeOf(err)
	if err != nil && !exited {
		return AuthStatus{}, err
	}
	if cli == Codex {
		switch {
		case err != nil && code == 1:
			return AuthStatus{}, nil
		case err != nil:
			return AuthStatus{}, err
		case strings.Contains(strings.ToLower(string(out)+" "+string(errOut)), "api key"):
			return AuthStatus{LoggedIn: true, Method: "api_key"}, nil
		}
		return AuthStatus{LoggedIn: true, Method: "chatgpt"}, nil
	}
	var st struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if i, j := bytes.IndexByte(out, '{'), bytes.LastIndexByte(out, '}'); i >= 0 && j > i {
		out = out[i : j+1]
	}
	if json.Unmarshal(out, &st) != nil {
		return AuthStatus{}, fmt.Errorf("%w from %s", errStatusOutput, cli.Name())
	}
	return AuthStatus{LoggedIn: st.LoggedIn, Method: st.AuthMethod}, nil
}

func (w *Worker) statusWith(ctx context.Context, acct account, cli CLI, slot Slot, probe bool) (AuthStatus, error) {
	bin := w.bin(cli)
	if bin == "" {
		return AuthStatus{}, ErrUnavailable
	}
	if !slot.Valid() || slot.Shared() {
		return AuthStatus{}, errors.New("invalid account")
	}
	switch cli {
	case Claude, Codex:
		out, errOut, err := w.runQuick(ctx, acct, helperRequest{Op: "exec", CLI: cli, Slot: slot, Bin: bin, Args: statusCommand(cli), Record: w.loginRecord("login", cli, slot), Probe: probe, KeepTools: true})
		st, err := readStatus(cli, out, errOut, err)
		if errors.Is(err, errStatusOutput) {
			slog.Warn("cliworker: unexpected status output", "cli", cli, "stderr", cut(strings.TrimSpace(string(errOut)), 512))
		}
		return st, err
	case Antigravity:
		_, _, err := w.runQuick(ctx, acct, helperRequest{Op: "exec", CLI: cli, Slot: slot, Bin: bin, Args: []string{"login", "--status"}, Record: w.loginRecord("login", cli, slot), Probe: probe, KeepTools: true})
		code, exited := exitCodeOf(err)
		if err == nil {
			code, exited = 0, true
		}
		if !exited {
			return AuthStatus{}, err
		}
		st, serr := AntigravityLoginStatus(code)
		if serr != nil {
			slog.Warn("cliworker: unexpected status exit", "cli", cli, "code", agyCodeStatusExit)
			return AuthStatus{}, serr
		}
		if st.LoggedIn {
			st.Method = "google"
		}
		return st, nil
	default:
		out, _, err := w.runQuick(ctx, acct, helperRequest{Op: "authfile", CLI: cli, Slot: slot})
		if err != nil {
			return AuthStatus{}, err
		}
		var st struct {
			Exists bool `json:"exists"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(out), &st); err != nil {
			return AuthStatus{}, fmt.Errorf("unexpected answer from the helper")
		}
		if !st.Exists {
			return AuthStatus{}, nil
		}
		return AuthStatus{LoggedIn: true, Method: "oauth"}, nil
	}
}

func (w *Worker) OpenCodeStatus(ctx context.Context, a cliowner.Account, slot Slot) (AuthStatus, error) {
	if !slot.Valid() || slot.Shared() {
		return AuthStatus{}, badRequest{errors.New("invalid account")}
	}
	bin := w.bin(openCode)
	if bin == "" {
		return AuthStatus{}, ErrUnavailable
	}
	acct, err := w.resolve(a, false)
	if errors.Is(err, ErrUnknownAccount) {
		return AuthStatus{}, nil
	}
	if err != nil {
		return AuthStatus{}, err
	}
	out, _, err := w.runQuick(ctx, acct, helperRequest{Op: "exec", CLI: openCode, Slot: slot, Bin: bin, Args: []string{"auth", "list", "--standalone", "--format", "json"}})
	if err != nil {
		return AuthStatus{}, errors.New("OpenCode status probe failed")
	}
	var integrations []struct {
		ID          string `json:"id"`
		Connections []struct {
			Type   string `json:"type"`
			ID     string `json:"id"`
			Method string `json:"method"`
		} `json:"connections"`
	}
	if len(out) >= 64<<10 {
		return AuthStatus{}, errors.New("invalid OpenCode status output")
	}
	if err := json.Unmarshal(out, &integrations); err != nil || integrations == nil {
		return AuthStatus{}, errors.New("invalid OpenCode status output")
	}
	connected := false
	for _, integration := range integrations {
		if integration.ID == "" || integration.Connections == nil {
			return AuthStatus{}, errors.New("invalid OpenCode status output")
		}
		for _, connection := range integration.Connections {
			if connection.Type == "" || connection.ID == "" || connection.Method == "" {
				return AuthStatus{}, errors.New("invalid OpenCode status output")
			}
			if connection.Type == "credential" {
				connected = true
			}
		}
	}
	return AuthStatus{LoggedIn: connected}, nil
}

var ErrOpenCodeImportUnconfirmed = errors.New("OpenCode import outcome could not be confirmed")

func (w *Worker) ImportOpenCodeKey(ctx context.Context, a cliowner.Account, slot Slot, key string) error {
	if !slot.Valid() || slot.Shared() || len(key) == 0 || len(key) > 4096 {
		return badRequest{errors.New("invalid OpenCode import")}
	}
	bin := w.bin(openCode)
	if bin == "" {
		return ErrUnavailable
	}
	payload, err := json.Marshal([]any{map[string]any{
		"id": "taskto-openai", "integrationID": "openai", "label": "TaskTo",
		"active": true, "value": map[string]string{"type": "key", "key": key},
	}})
	if err != nil {
		return badRequest{errors.New("invalid OpenCode import")}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := w.resolve(a, true)
	if err != nil {
		return err
	}
	ctx, release, err := w.admit(ctx, acct, openCode, slot)
	if err != nil {
		return err
	}
	defer release()
	_, _, err = w.runHelperInput(ctx, acct, helperRequest{Op: "exec", CLI: openCode, Slot: slot, Bin: bin, Args: []string{"auth", "import", "--standalone"}}, payload, true)
	if err != nil {
		return ErrOpenCodeImportUnconfirmed
	}
	return nil
}

func (w *Worker) Logout(ctx context.Context, a cliowner.Account, cli CLI, slot Slot) error {
	if !slot.Valid() {
		return errors.New("invalid account")
	}
	_, err := w.removeSlot(ctx, a, cli, slot, true)
	return err
}

func (w *Worker) OpenCodeInstalled() (bool, error) { return w.bin(openCode) != "", nil }

func (w *Worker) RemoveOpenCodeSlot(ctx context.Context, a cliowner.Account, slot Slot) (bool, error) {
	if !slot.Valid() || slot.Shared() {
		return false, badRequest{errors.New("invalid account")}
	}
	return w.removeSlot(ctx, a, openCode, slot, false)
}

func (w *Worker) removeSlot(ctx context.Context, a cliowner.Account, cli CLI, slot Slot, signOut bool) (bool, error) {
	acct, err := w.resolve(a, false)
	if errors.Is(err, ErrUnknownAccount) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	sc := scope{id: acct.id, cli: cli, slot: slot}
	end, err := w.beginGate(ctx, sc)
	if err != nil {
		return false, err
	}
	defer end()
	if w.retired(acct.id) {
		return false, ErrForgotten
	}
	if err := w.quiesce(ctx, sc); err != nil {
		return false, err
	}
	if bin := w.bin(cli); signOut && bin != "" && !slot.Shared() {
		if _, _, err := w.runHelper(ctx, acct, helperRequest{Op: "exec", CLI: cli, Slot: slot, Bin: bin, Args: logoutCommand(cli), Record: w.loginRecord("login", cli, slot)}); err != nil {
			if _, exited := exitCodeOf(err); !exited {
				slog.Warn("cliworker: logout", "cli", cli, "err", err)
			}
		}
	}
	if err := w.waitGroups(ctx, sc); err != nil {
		return false, err
	}
	out, _, err := w.runHelper(ctx, acct, helperRequest{Op: "reset", CLI: cli, Slot: slot})
	if err != nil {
		return false, err
	}
	var done struct {
		Removed bool `json:"removed"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &done); err != nil {
		return false, errors.New("invalid removal output")
	}
	if w.node != nil && signOut {
		w.forgetLogin(loginKey{acct.id, cli, slot})
	}
	return done.Removed, nil
}

func (w *Worker) rolloutSize(ctx context.Context, acct account, slot Slot, thread string) int64 {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, _, err := w.runQuick(ctx, acct, helperRequest{Op: "rollout-size", CLI: Codex, Slot: slot, Thread: thread})
	var size int64
	if err != nil || json.Unmarshal(out, &size) != nil {
		return -1
	}
	return size
}

func (w *Worker) codexLimits(acct account, slot Slot, thread string, after int64) []Limit {
	if thread == "" || after < 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, _, err := w.runQuick(ctx, acct, helperRequest{Op: "limits", CLI: Codex, Slot: slot, Thread: thread, After: after})
	if err != nil {
		slog.Warn("cliworker: reading Codex's usage limits", "err", err)
		return nil
	}
	var limits []Limit
	if err := json.Unmarshal(bytes.TrimSpace(out), &limits); err != nil {
		return nil
	}
	return limits
}

func (w *Worker) codexLastCall(acct account, slot Slot, thread string) *Tokens {
	if thread == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, _, err := w.runQuick(ctx, acct, helperRequest{Op: "lastcall", CLI: Codex, Slot: slot, Thread: thread})
	if err != nil {
		slog.Warn("cliworker: reading Codex's last call", "err", err)
		return nil
	}
	var last *Tokens
	if err := json.Unmarshal(bytes.TrimSpace(out), &last); err != nil {
		return nil
	}
	return last
}

func (w *Worker) runQuick(ctx context.Context, acct account, req helperRequest) (stdoutBytes, stderrBytes []byte, err error) {
	ctx, release, err := w.admit(ctx, acct, req.CLI, req.Slot)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	return w.runHelper(ctx, acct, req)
}

func (w *Worker) runHelper(ctx context.Context, acct account, req helperRequest) (stdoutBytes, stderrBytes []byte, err error) {
	return w.runHelperInput(ctx, acct, req, nil, false)
}

func (w *Worker) runHelperInput(ctx context.Context, acct account, req helperRequest, input []byte, discardOutput bool) (stdoutBytes, stderrBytes []byte, err error) {
	var stdout, stderr bytes.Buffer
	streams := helperStreams{stdin: bytes.NewReader(input), timeout: 30 * time.Second}
	if discardOutput {
		streams.stdout, streams.stderr = io.Discard, io.Discard
	} else {
		streams.stdout, streams.stderr = &limitedWriter{w: &stdout, n: 64 << 10}, &limitedWriter{w: &stderr, n: 4 << 10}
	}
	err = w.runHelperStream(ctx, acct, req, streams)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return nil, nil, err
	}
	return stdout.Bytes(), stderr.Bytes(), err
}

type helperStreams struct {
	extra          []*os.File
	stdin          io.Reader
	stdout, stderr io.Writer
	timeout        time.Duration
	waitDelay      time.Duration
}

func (w *Worker) runHelperStream(ctx context.Context, acct account, req helperRequest, streams helperStreams) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w.node != nil && w.node.helper != nil {
		return w.node.helper(ctx, req, streams)
	}
	cmd, header, err := w.helperCommand(acct, req)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, streams.timeout)
	defer cancel()
	cmd.Stdin = io.MultiReader(bytes.NewReader(header), streams.stdin)
	cmd.Stdout, cmd.Stderr = streams.stdout, streams.stderr
	cmd.ExtraFiles = streams.extra
	cmd.WaitDelay = streams.waitDelay
	if err := cmd.Start(); err != nil {
		return err
	}
	defer w.trackGroup(cmd.Process.Pid, acct.id, req.CLI, req.Slot)()
	defer w.holdRecord(ctx, req.Record, cmd.Process.Pid)
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = signalGroup(cmd.Process.Pid, sigKill)
		case <-done:
		}
	}()
	unreaped := waitLeader(cmd.Process.Pid)
	if unreaped {
		close(done)
		_ = signalGroup(cmd.Process.Pid, sigKill)
	}
	err = cmd.Wait()
	if !unreaped {
		close(done)
		_ = signalGroup(cmd.Process.Pid, sigKill)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n <= 0 {
		return len(p), nil
	}
	q := p
	if len(q) > l.n {
		q = q[:l.n]
	}
	l.n -= len(q)
	if _, err := l.w.Write(q); err != nil {
		return 0, err
	}
	return len(p), nil
}
