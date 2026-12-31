package browser

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodeactivity"
)

const nodeBodyLimit = 1 << 20

const acceptDetailHeader = "X-Taskto-Accept-Detail"

var nodeErrorOrder = []string{"closed", "unavailable", "busy", "not_running", "too_many_live", "no_tab", "stale_ref", "not_agent_tab", "own_server"}

type nodeOptions struct {
	detail func(context.Context, Kind) string
	hold   nodeactivity.Holding
	watch  func(open func() []Kind)
	filter FilterConfig
}

type NodeOption func(*nodeOptions)

func WithChromeDetail(detail func(context.Context, Kind) string) NodeOption {
	return func(o *nodeOptions) { o.detail = detail }
}

func WithHold(hold nodeactivity.Holding) NodeOption {
	return func(o *nodeOptions) { o.hold = hold }
}

func WithFilter(filter FilterConfig) NodeOption { return func(o *nodeOptions) { o.filter = filter } }

func WithActivity(watch func(open func() []Kind)) NodeOption {
	return func(o *nodeOptions) { o.watch = watch }
}

func NewNodeHandler(b Browsers, pin cliowner.Account, reason func(context.Context, Kind) string, opts ...NodeOption) (http.Handler, error) {
	var options nodeOptions
	for _, opt := range opts {
		opt(&options)
	}
	if b == nil || !pin.Valid() {
		return nil, errors.New("a node's browser needs a browser and the paired account")
	}
	pin = cliowner.Account{User: pin.User, Identity: pin.Identity}
	if m, ok := b.(*Manager); ok && options.watch != nil {
		options.watch(m.Open)
	}
	held := func(w http.ResponseWriter, r *http.Request, kind Kind) bool {
		hold := options.hold.Now()
		if hold == nodeactivity.Free {
			return false
		}
		if states, err := b.Status(r.Context(), pin); err == nil && states[kind].Running {
			return false
		}
		code, refusal := "unsafe_account", ErrNodeUnsafe
		if hold == nodeactivity.Paused {
			code, refusal = "paused", ErrNodePaused
		}
		nodeRefuse(w, http.StatusConflict, code, refusal.Error())
		return true
	}
	mux := http.NewServeMux()
	paired := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
			sent := r.Header.Values(identityHeader)
			if err != nil || id != pin.User || len(sent) != 1 || subtle.ConstantTimeCompare([]byte(sent[0]), []byte(pin.Identity)) != 1 {
				nodeRefuse(w, http.StatusNotFound, "invalid", "invalid account")
				return
			}
			if err := takeOwnHeader(r, b); err != nil {
				nodeFail(w, err)
				return
			}
			h(w, r)
		}
	}
	kindOf := func(w http.ResponseWriter, r *http.Request) (Kind, bool) {
		var req struct {
			Browser Kind `json:"browser"`
		}
		if !decodeNode(w, r, &req) {
			return "", false
		}
		if !req.Browser.Valid() {
			nodeRefuse(w, http.StatusBadRequest, "invalid", "invalid browser")
			return "", false
		}
		return req.Browser, true
	}
	mux.HandleFunc("GET /browser/users/{user}", paired(func(w http.ResponseWriter, r *http.Request) {
		states, err := b.Status(r.Context(), pin)
		if err != nil {
			nodeFail(w, err)
			return
		}
		out := map[Kind]State{}
		for kind, st := range states {
			st.Live, st.Reason, st.Detail, st.Tabs = false, "", "", capTabs(st.Tabs)
			if !st.Available && reason != nil {
				if why := reason(r.Context(), kind); why == "no_chrome" || why == "no_display" {
					st.Reason = why
					if why == "no_chrome" && options.detail != nil && r.Header.Get(acceptDetailHeader) == "1" {
						if detail := options.detail(r.Context(), kind); ValidChromeDetail(detail) {
							st.Detail = detail
						}
					}
				}
			}
			out[kind] = st
		}
		reply(w, out)
	}))
	mux.HandleFunc("POST /browser/users/{user}/start", paired(func(w http.ResponseWriter, r *http.Request) {
		if kind, ok := kindOf(w, r); ok {
			if held(w, r, kind) {
				return
			}
			if err := b.Start(r.Context(), pin, kind); err != nil {
				nodeFail(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	mux.HandleFunc("POST /browser/users/{user}/stop", paired(func(w http.ResponseWriter, r *http.Request) {
		if kind, ok := kindOf(w, r); ok {
			if err := b.Stop(r.Context(), pin, kind); err != nil {
				nodeFail(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	mux.HandleFunc("POST /browser/users/{user}/do", paired(func(w http.ResponseWriter, r *http.Request) {
		var a Action
		if !decodeNode(w, r, &a) {
			return
		}
		if err := a.Check(); err != nil {
			nodeFail(w, err)
			return
		}
		if a.Op != OpTabs && held(w, r, a.Browser) {
			return
		}
		res, err := b.Do(r.Context(), pin, a)
		if err != nil {
			nodeFail(w, err)
			return
		}
		res.Tabs = capTabs(res.Tabs)
		reply(w, res)
	}))
	return onlyGetAndPost(mux), nil
}

func capTabs(tabs []Tab) []Tab {
	if len(tabs) <= nodeMaxTabs {
		return tabs
	}
	ordered := slices.Clone(tabs)
	slices.SortStableFunc(ordered, func(a, b Tab) int {
		switch {
		case a.Agent && !b.Agent:
			return -1
		case b.Agent && !a.Agent:
			return 1
		}
		return 0
	})
	return ordered[:nodeMaxTabs]
}

func onlyGetAndPost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			w.Header().Set("Allow", "GET, POST")
			nodeRefuse(w, http.StatusMethodNotAllowed, "invalid", "invalid request")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func decodeNode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, nodeBodyLimit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		nodeRefuse(w, http.StatusBadRequest, "invalid", "invalid body")
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		nodeRefuse(w, http.StatusBadRequest, "invalid", "invalid body")
		return false
	}
	return true
}

func nodeFail(w http.ResponseWriter, err error) {
	var bad *BadAction
	if errors.As(err, &bad) {
		nodeRefuse(w, http.StatusBadRequest, "invalid", "invalid request")
		return
	}
	for _, name := range nodeErrorOrder {
		if errors.Is(err, remoteErrors[name]) {
			nodeRefuse(w, http.StatusConflict, name, remoteErrors[name].Error())
			return
		}
	}
	nodeRefuse(w, http.StatusInternalServerError, "failed", "the browser failed")
}

func nodeRefuse(w http.ResponseWriter, status int, code, text string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": text, "code": code})
}
