package browser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

type Browsers interface {
	Availability(ctx context.Context) map[Kind]bool
	Status(ctx context.Context, a cliowner.Account) (map[Kind]State, error)
	Start(ctx context.Context, a cliowner.Account, kind Kind, opts ...StartOption) error
	RouteUID(ctx context.Context, a cliowner.Account) (int, error)
	Stop(ctx context.Context, a cliowner.Account, kind Kind) error
	Do(ctx context.Context, a cliowner.Account, act Action, opts ...StartOption) (Result, error)
	OpenLive(ctx context.Context, a cliowner.Account, opts ...StartOption) (io.ReadWriteCloser, error)
	Forget(ctx context.Context, a cliowner.Account) error
}

var _ Browsers = (*Manager)(nil)
var _ Browsers = (*Remote)(nil)

var remoteErrorOrder = []string{"closed", "unavailable", "busy", "not_running", "too_many_live", "no_tab", "stale_ref", "not_agent_tab", "account_closing", "authority_lost", "other_installation", "census_needed", "route_unavailable", "route_changed", "own_server"}

var remoteErrors = map[string]error{
	"unavailable":        ErrUnavailable,
	"busy":               ErrBusy,
	"not_running":        ErrNotRunning,
	"no_tab":             ErrNoTab,
	"not_agent_tab":      ErrNotAgentTab,
	"stale_ref":          ErrStaleRef,
	"closed":             ErrClosed,
	"too_many_live":      ErrTooManyLive,
	"account_closing":    ErrAccountClosing,
	"authority_lost":     cliowner.ErrAuthorityLost,
	"other_installation": cliowner.ErrOtherInstallation,
	"census_needed":      cliowner.ErrCensusNeeded,
	"route_unavailable":  ErrRouteUnavailable,
	"route_changed":      ErrRouteChanged,
	"own_server":         ErrOwnServer,
}

const upgradeProtocol = "taskto-rfb"

func NewHandler(m *Manager) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /browser/available", func(w http.ResponseWriter, r *http.Request) {
		reply(w, m.Availability(r.Context()))
	})
	user := func(h func(w http.ResponseWriter, r *http.Request, a cliowner.Account)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
			a := cliowner.Account{User: id, Identity: r.Header.Get(identityHeader), Boot: r.Header.Get(bootHeader), Installation: r.Header.Get(installationHeader)}
			if err != nil || id <= 0 || (a.Identity != "" && !a.Valid()) || (a.Identity == "" && !strings.HasSuffix(r.URL.Path, "/forget")) {
				refuse(w, badf("invalid account"))
				return
			}
			if err := takeOwnHeader(r, m); err != nil {
				refuse(w, err)
				return
			}
			h(w, r, a)
		}
	}
	mux.HandleFunc("GET /browser/users/{user}", user(func(w http.ResponseWriter, r *http.Request, id cliowner.Account) {
		st, err := m.Status(r.Context(), id)
		if err != nil {
			refuse(w, err)
			return
		}
		reply(w, st)
	}))
	kindOf := func(w http.ResponseWriter, r *http.Request) (Kind, bool) {
		var req struct {
			Browser Kind `json:"browser"`
		}
		if !decode(w, r, &req) {
			return "", false
		}
		return req.Browser, true
	}
	both := func(method, rest string, h func(w http.ResponseWriter, r *http.Request, a cliowner.Account, routed bool)) {
		mux.HandleFunc(method+" /browser/users/{user}"+rest, user(func(w http.ResponseWriter, r *http.Request, a cliowner.Account) {
			h(w, r, a, false)
		}))
		mux.HandleFunc(method+" /browser/users/{user}"+routedSegment+rest, user(func(w http.ResponseWriter, r *http.Request, a cliowner.Account) {
			h(w, r, a, true)
		}))
	}
	both("POST", "/start", func(w http.ResponseWriter, r *http.Request, id cliowner.Account, routed bool) {
		kind, ok := kindOf(w, r)
		opts, optsOK := routeOptions(w, r, routed)
		if !ok || !optsOK {
			return
		}
		if err := m.Start(r.Context(), id, kind, opts...); err != nil {
			refuse(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /browser/occupancy", func(w http.ResponseWriter, _ *http.Request) {
		running, limit := m.Occupancy()
		reply(w, Occupancy{Running: running, Max: limit})
	})
	mux.HandleFunc("GET /browser/route", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"route": m.RouteAvailable()})
	})
	mux.HandleFunc("GET /browser/users/{user}/route", user(func(w http.ResponseWriter, r *http.Request, id cliowner.Account) {
		uid, err := m.RouteUID(r.Context(), id)
		if err != nil {
			refuse(w, err)
			return
		}
		reply(w, map[string]int{"uid": uid})
	}))
	mux.HandleFunc("POST /browser/users/{user}/stop", user(func(w http.ResponseWriter, r *http.Request, id cliowner.Account) {
		if kind, ok := kindOf(w, r); ok {
			if err := m.Stop(r.Context(), id, kind); err != nil {
				refuse(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	mux.HandleFunc("POST /browser/users/{user}/forget", user(func(w http.ResponseWriter, r *http.Request, id cliowner.Account) {
		if err := m.Forget(r.Context(), id); err != nil {
			refuse(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	both("POST", "/do", func(w http.ResponseWriter, r *http.Request, id cliowner.Account, routed bool) {
		var a Action
		if !decode(w, r, &a) {
			return
		}
		opts, ok := routeOptions(w, r, routed)
		if !ok {
			return
		}
		res, err := m.Do(r.Context(), id, a, opts...)
		if err != nil {
			refuse(w, err)
			return
		}
		reply(w, res)
	})
	both("GET", "/live", func(w http.ResponseWriter, r *http.Request, id cliowner.Account, routed bool) {
		if !strings.EqualFold(r.Header.Get("Upgrade"), upgradeProtocol) || !headerHasToken(r.Header, "Connection", "upgrade") {
			refuse(w, badf("the live view needs Connection: Upgrade and Upgrade: %s", upgradeProtocol))
			return
		}
		opts, ok := routeOptions(w, r, routed)
		if !ok {
			return
		}
		live, err := m.OpenLive(r.Context(), id, opts...)
		if err != nil {
			refuse(w, err)
			return
		}
		defer live.Close()
		conn, buf, err := http.NewResponseController(w).Hijack()
		if err != nil {
			slog.Error("browser: hijacking the live view's connection", "err", err)
			if errors.Is(err, http.ErrNotSupported) {
				refuse(w, fmt.Errorf("the live view: %w", err))
			}
			return
		}
		defer conn.Close()
		bridged := make(chan struct{})
		defer close(bridged)
		if ended, ok := live.(interface{ Done() <-chan struct{} }); ok {
			go func() {
				select {
				case <-ended.Done():
					_ = conn.Close()
				case <-bridged:
				}
			}()
		}
		_ = conn.SetDeadline(time.Time{})
		if _, err := io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+upgradeProtocol+"\r\n\r\n"); err != nil {
			return
		}
		Bridge(live, struct {
			io.Reader
			io.Writer
		}{buf.Reader, conn})
	})
	return mux
}

func headerHasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

func Bridge(a io.ReadWriteCloser, b io.ReadWriter) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(a, b)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(b, a)
		done <- struct{}{}
	}()
	<-done
	_ = a.Close()
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func refuse(w http.ResponseWriter, err error) {
	status, code := http.StatusInternalServerError, "failed"
	var bad *BadAction
	switch {
	case errors.As(err, &bad):
		status, code = http.StatusBadRequest, "invalid"
	default:
		for _, name := range remoteErrorOrder {
			if errors.Is(err, remoteErrors[name]) {
				status, code = http.StatusConflict, name
				break
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error(), "code": code})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		refuse(w, badf("invalid body: %v", err))
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		refuse(w, badf("invalid body: more than one value"))
		return false
	}
	return true
}

func routeOptions(w http.ResponseWriter, r *http.Request, routed bool) ([]StartOption, bool) {
	values := r.Header.Values(routeHeader)
	if !routed {
		if len(values) != 0 {
			refuse(w, badf("invalid route"))
			return nil, false
		}
		return nil, true
	}
	if len(values) == 0 {
		refuse(w, badf("invalid route"))
		return nil, false
	}
	secret, err := base64.StdEncoding.Strict().DecodeString(values[0])
	if len(values) != 1 || err != nil {
		refuse(w, badf("invalid route"))
		return nil, false
	}
	return []StartOption{WithRoute(secret)}, true
}

const maxReply = 8 << 20

type Remote struct {
	socket string
	http   *http.Client
	own    Own
}

func (c *Remote) SetOwn(own Own) { c.own = own }

func NewRemote(socket string) *Remote {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
		MaxIdleConnsPerHost: 8,
	}
	return &Remote{socket: socket, http: &http.Client{Transport: tr}}
}

const (
	identityHeader     = "X-Taskto-Identity"
	bootHeader         = "X-Taskto-Boot"
	installationHeader = "X-Taskto-Installation"
	routeHeader        = "X-Taskto-Route"
	routedSegment      = "/routed"
)

func (c *Remote) do(ctx context.Context, a cliowner.Account, method, path string, in, out any) error {
	return c.doWith(ctx, a, method, path, in, out, nil)
}

func (c *Remote) doWith(ctx context.Context, a cliowner.Account, method, path string, in, out any, opts []StartOption) error {
	want, err := routeOf(opts)
	if err != nil {
		return err
	}
	if want != nil {
		if err := c.requireRoute(ctx); err != nil {
			return err
		}
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	if want != nil {
		path = routedPath(path)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://cli-worker"+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	setAccount(req, a)
	setRoute(req, want)
	setOwnHeader(req, c.own)
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer res.Body.Close()
	if want != nil && res.StatusCode == http.StatusNotFound {
		return ErrRouteUnavailable
	}
	if res.StatusCode >= 300 {
		return remoteError(res)
	}
	drain := func() { _, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxReply)) }
	if out == nil {
		drain()
		return nil
	}
	reply := &io.LimitedReader{R: res.Body, N: maxReply}
	err = json.NewDecoder(reply).Decode(out)
	if err != nil && reply.N <= 0 {
		err = fmt.Errorf("the CLI worker's reply is over %d MiB", maxReply>>20)
	}
	drain()
	return err
}

func remoteError(res *http.Response) error {
	var e struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&e)
	if sentinel, ok := remoteErrors[e.Code]; ok {
		if e.Error != "" && e.Error != sentinel.Error() {
			return fmt.Errorf("%w: %s", sentinel, e.Error)
		}
		return sentinel
	}
	if e.Code == "invalid" {
		return &BadAction{e.Error}
	}
	if e.Error == "" {
		e.Error = res.Status
	}
	return errors.New(e.Error)
}

func userPath(user int64, rest string) string {
	return "/browser/users/" + strconv.FormatInt(user, 10) + rest
}

func routedPath(path string) string {
	i := strings.LastIndex(path, "/")
	return path[:i] + routedSegment + path[i:]
}

func setAccount(req *http.Request, a cliowner.Account) {
	if a.Identity != "" {
		req.Header.Set(identityHeader, a.Identity)
	}
	if a.Boot != "" {
		req.Header.Set(bootHeader, a.Boot)
	}
	if a.Installation != "" {
		req.Header.Set(installationHeader, a.Installation)
	}
}

func setRoute(req *http.Request, want *routeWant) {
	if want != nil {
		req.Header.Set(routeHeader, base64.StdEncoding.EncodeToString(want.secret))
	}
}

func (c *Remote) Availability(ctx context.Context) map[Kind]bool {
	out := map[Kind]bool{}
	if err := c.do(ctx, cliowner.Account{}, http.MethodGet, "/browser/available", nil, &out); err != nil {
		slog.Warn("browser: the CLI worker didn't say which browsers it has", "err", err)
		return map[Kind]bool{Personal: false, Testing: false}
	}
	return out
}

func (c *Remote) Status(ctx context.Context, a cliowner.Account) (map[Kind]State, error) {
	var out map[Kind]State
	err := c.do(ctx, a, http.MethodGet, userPath(a.User, ""), nil, &out)
	return out, err
}

func (c *Remote) Start(ctx context.Context, a cliowner.Account, kind Kind, opts ...StartOption) error {
	return c.doWith(ctx, a, http.MethodPost, userPath(a.User, "/start"), map[string]Kind{"browser": kind}, nil, opts)
}

func (c *Remote) requireRoute(ctx context.Context) error {
	var out struct {
		Route bool `json:"route"`
	}
	err := c.do(ctx, cliowner.Account{}, http.MethodGet, "/browser/route", nil, &out)
	if errors.Is(err, ErrUnreachable) {
		return err
	}
	if err != nil || !out.Route {
		return ErrRouteUnavailable
	}
	return nil
}

func (c *Remote) RouteUID(ctx context.Context, a cliowner.Account) (int, error) {
	if err := c.requireRoute(ctx); err != nil {
		return 0, err
	}
	var out struct {
		UID int `json:"uid"`
	}
	err := c.do(ctx, a, http.MethodGet, userPath(a.User, "/route"), nil, &out)
	return out.UID, err
}

func (c *Remote) Stop(ctx context.Context, a cliowner.Account, kind Kind) error {
	return c.do(ctx, a, http.MethodPost, userPath(a.User, "/stop"), map[string]Kind{"browser": kind}, nil)
}

var ErrUnreachable = errors.New("the CLI worker is unreachable")

func (c *Remote) Forget(ctx context.Context, a cliowner.Account) error {
	return c.do(ctx, a, http.MethodPost, userPath(a.User, "/forget"), struct{}{}, nil)
}

func (c *Remote) Do(ctx context.Context, a cliowner.Account, act Action, opts ...StartOption) (Result, error) {
	var res Result
	err := c.doWith(ctx, a, http.MethodPost, userPath(a.User, "/do"), act, &res, opts)
	return res, err
}

func (c *Remote) OpenLive(ctx context.Context, a cliowner.Account, opts ...StartOption) (io.ReadWriteCloser, error) {
	want, err := routeOf(opts)
	if err != nil {
		return nil, err
	}
	if want != nil {
		if err := c.requireRoute(ctx); err != nil {
			return nil, err
		}
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.socket)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	livePath := userPath(a.User, "/live")
	if want != nil {
		livePath = routedPath(livePath)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://cli-worker"+livePath, nil)
	if err != nil {
		conn.Close()
		return nil, err
	}
	setAccount(req, a)
	setRoute(req, want)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", upgradeProtocol)
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	br := bufio.NewReader(conn)
	res, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		defer res.Body.Close()
		conn.Close()
		if want != nil && res.StatusCode == http.StatusNotFound {
			return nil, ErrRouteUnavailable
		}
		return nil, remoteError(res)
	}
	if !stop() {
		conn.Close()
		return nil, ctx.Err()
	}
	return &upgraded{Reader: br, Conn: conn}, nil
}

type upgraded struct {
	io.Reader
	net.Conn
}

func (u *upgraded) Read(p []byte) (int, error) { return u.Reader.Read(p) }
