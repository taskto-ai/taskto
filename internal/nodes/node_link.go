package nodes

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path"
	"runtime"
	"sync"
)

const (
	nodeMaxHeaderBytes = 8 << 10
	nodeMaxStreams     = 64
)

var (
	NodeVersion       = "unknown"
	errNodeLinkClosed = errors.New("the link to the gate closed")
)

type nodeHealth struct {
	Version  string `json:"version"`
	Protocol int    `json:"protocol"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
}

type nodeMount func(mux *http.ServeMux)

func nodeWorkerAPI(mounts ...nodeMount) http.Handler {
	mux := http.NewServeMux()
	for _, mount := range mounts {
		mount(mux)
	}
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(nodeHealth{Version: NodeVersion, Protocol: pairProtocol, OS: runtime.GOOS, Arch: runtime.GOARCH})
	})
	mux.HandleFunc("/", writeNodeNotFound)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !cleanNodePath(r.URL.Path) {
			writeNodeNotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func writeNodeNotFound(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "unknown route", "code": "not_found"})
}

func cleanNodePath(p string) bool {
	if p == "" || p[0] != '/' {
		return true
	}
	clean := path.Clean(p)
	if p[len(p)-1] == '/' && clean != "/" {
		clean += "/"
	}
	return clean == p
}

type singleConnListener struct {
	conn   net.Conn
	once   sync.Once
	closed chan struct{}
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	var conn net.Conn
	l.once.Do(func() { conn = l.conn })
	if conn != nil {
		return conn, nil
	}
	<-l.closed
	return nil, net.ErrClosed
}

func (l *singleConnListener) Close() error { return nil }

func (l *singleConnListener) Addr() net.Addr { return l.conn.LocalAddr() }

func newNodeLinkServer(handler http.Handler, onClosed func()) *http.Server {
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	return &http.Server{
		Protocols:                    protocols,
		Handler:                      handler,
		DisableGeneralOptionsHandler: true,
		MaxHeaderBytes:               nodeMaxHeaderBytes,
		HTTP2:                        &http.HTTP2Config{MaxConcurrentStreams: nodeMaxStreams},
		ConnState: func(_ net.Conn, state http.ConnState) {
			if state == http.StateClosed {
				onClosed()
			}
		},
	}
}

func serveNodeLink(conn net.Conn, handler http.Handler) error {
	listener := &singleConnListener{conn: conn, closed: make(chan struct{})}
	var closeOnce sync.Once
	server := newNodeLinkServer(handler, func() { closeOnce.Do(func() { close(listener.closed) }) })
	err := server.Serve(listener)
	_ = server.Close()
	_ = conn.Close()
	if errors.Is(err, net.ErrClosed) || errors.Is(err, http.ErrServerClosed) {
		return errNodeLinkClosed
	}
	return err
}
