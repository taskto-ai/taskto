package nodes

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/nodeactivity"
)

const (
	homeIdentityHeader  = "X-Taskto-Identity"
	homeMaxStreams      = 32
	homeDialTimeout     = 15 * time.Second
	homeIdleTimeout     = 5 * time.Minute
	homeRatePerSecond   = 20
	homeRateBurst       = 40
	homeMaxHostLength   = 253
	homeMaxLabelLength  = 63
	homeMaxAllowedPorts = 16
	homeCopyBuffer      = 32 << 10
)

var homeDefaultPorts = []int{80, 443}

type homeTimer interface {
	Reset(time.Duration) bool
	Stop() bool
}

type homeClock struct {
	now       func() time.Time
	afterFunc func(time.Duration, func()) homeTimer
}

func realHomeClock() homeClock {
	return homeClock{
		now:       time.Now,
		afterFunc: func(d time.Duration, f func()) homeTimer { return time.AfterFunc(d, f) },
	}
}

type homeCounterSnapshot struct {
	Open          uint64
	Streams       uint64
	BytesToSite   uint64
	BytesFromSite uint64
	RefusedPolicy uint64
	RefusedPort   uint64
	RefusedLimit  uint64
	Failed        uint64
	Ports         []int
	PortStreams   []uint64
	PortBytesOut  []uint64
	PortBytesIn   []uint64
}

type homeCounters struct {
	open                                     atomic.Int64
	streams, toSite, fromSite                atomic.Uint64
	refusedPolicy, refusedPort, refusedLimit atomic.Uint64
	failed                                   atomic.Uint64
	ports                                    []int
	portStreams, portOut, portIn             []atomic.Uint64
}

type homeBucket struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
}

func (b *homeBucket) take(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.last.IsZero() {
		b.tokens = homeRateBurst
	} else if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens = min(homeRateBurst, b.tokens+elapsed*homeRatePerSecond)
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

type homeConnection struct {
	identity    string
	dialer      *egress.Dialer
	clock       homeClock
	idle        time.Duration
	dialTimeout time.Duration
	bucket      homeBucket
	counters    homeCounters
	portIndex   map[int]int
	sites       map[string]bool
	hold        nodeactivity.Holding
}

func homeConnectionPolicy(allowLAN bool) egress.Policy {
	text := "public"
	if allowLAN {
		text += ",10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7"
	}
	return egress.MustParse(text).WithExclusions(egress.HardExclusions())
}

func newHomeConnection(identity string, settings homeConnectionSettings) (*homeConnection, error) {
	if identity == "" {
		return nil, errors.New("a home connection needs the identity it was paired with")
	}
	ports, err := settings.portSet()
	if err != nil {
		return nil, err
	}
	h := &homeConnection{
		identity:    identity,
		dialer:      &egress.Dialer{Policy: homeConnectionPolicy(settings.AllowLAN), Timeout: homeDialTimeout},
		clock:       realHomeClock(),
		idle:        homeIdleTimeout,
		dialTimeout: homeDialTimeout,
		portIndex:   make(map[int]int, len(ports)),
	}
	h.counters.portStreams = make([]atomic.Uint64, len(ports))
	h.counters.portOut = make([]atomic.Uint64, len(ports))
	h.counters.portIn = make([]atomic.Uint64, len(ports))
	for i, port := range ports {
		h.portIndex[port] = i
		h.counters.ports = append(h.counters.ports, port)
	}
	return h, nil
}

func (h *homeConnection) counterSnapshot() homeCounterSnapshot {
	c := &h.counters
	out := homeCounterSnapshot{
		Open:          uint64(max(c.open.Load(), 0)),
		Streams:       c.streams.Load(),
		BytesToSite:   c.toSite.Load(),
		BytesFromSite: c.fromSite.Load(),
		RefusedPolicy: c.refusedPolicy.Load(),
		RefusedPort:   c.refusedPort.Load(),
		RefusedLimit:  c.refusedLimit.Load(),
		Failed:        c.failed.Load(),
		Ports:         append([]int(nil), c.ports...),
	}
	for i := range c.ports {
		out.PortStreams = append(out.PortStreams, c.portStreams[i].Load())
		out.PortBytesOut = append(out.PortBytesOut, c.portOut[i].Load())
		out.PortBytesIn = append(out.PortBytesIn, c.portIn[i].Load())
	}
	return out
}

func (h *homeConnection) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		w.Header().Set("Allow", http.MethodConnect)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(homeIdentityHeader)), []byte(h.identity)) != 1 {
		h.counters.refusedPolicy.Add(1)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if h.hold.Now() != nodeactivity.Free {
		h.counters.refusedPolicy.Add(1)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	host, port, ok := parseHomeTarget(r.Host)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if h.sites != nil {
		host = strings.TrimSuffix(strings.ToLower(host), ".")
		if !h.sites[host] {
			h.counters.refusedPolicy.Add(1)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		host += "."
	}
	index, allowed := h.portIndex[port]
	if !allowed {
		h.counters.refusedPort.Add(1)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if !h.admit() {
		h.counters.refusedLimit.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	defer h.counters.open.Add(-1)
	ctx, cancel := context.WithTimeout(r.Context(), h.dialTimeout)
	conn, err := h.dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	cancel()
	if err != nil {
		if egress.Refusal(err) != nil {
			h.counters.refusedPolicy.Add(1)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		h.counters.failed.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	h.counters.streams.Add(1)
	h.counters.portStreams[index].Add(1)
	h.relay(w, r, conn, index)
}

func (h *homeConnection) admit() bool {
	if !h.bucket.take(h.clock.now()) {
		return false
	}
	if h.counters.open.Add(1) > homeMaxStreams {
		h.counters.open.Add(-1)
		return false
	}
	return true
}

func (h *homeConnection) relay(w http.ResponseWriter, r *http.Request, conn net.Conn, index int) {
	rc := http.NewResponseController(w)
	w.WriteHeader(http.StatusOK)
	if rc.Flush() != nil {
		_ = conn.Close()
		return
	}
	var once sync.Once
	closeBoth := func() {
		once.Do(func() {
			_ = conn.Close()
			_ = r.Body.Close()
		})
	}
	timer := h.clock.afterFunc(h.idle, closeBoth)
	defer timer.Stop()
	defer context.AfterFunc(r.Context(), closeBoth)()
	touch := func() { timer.Reset(h.idle) }
	upDone := make(chan struct{})
	go func() {
		defer close(upDone)
		buf := make([]byte, homeCopyBuffer)
		for {
			n, err := r.Body.Read(buf)
			if n > 0 {
				if _, werr := conn.Write(buf[:n]); werr != nil {
					closeBoth()
					return
				}
				h.counters.toSite.Add(uint64(n))
				h.counters.portOut[index].Add(uint64(n))
				touch()
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					if half, ok := conn.(interface{ CloseWrite() error }); ok {
						_ = half.CloseWrite()
					}
				} else {
					closeBoth()
				}
				return
			}
		}
	}()
	buf := make([]byte, homeCopyBuffer)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(h.idle))
			_, werr := w.Write(buf[:n])
			if werr == nil {
				werr = rc.Flush()
			}
			_ = rc.SetWriteDeadline(time.Time{})
			if werr != nil {
				break
			}
			h.counters.fromSite.Add(uint64(n))
			h.counters.portIn[index].Add(uint64(n))
			touch()
		}
		if err != nil {
			break
		}
	}
	closeBoth()
	<-upDone
}

func parseHomeTarget(authority string) (string, int, bool) {
	host, portText, err := net.SplitHostPort(authority)
	if err != nil || host == "" || len(host) > homeMaxHostLength {
		return "", 0, false
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 || strconv.FormatUint(port, 10) != portText {
		return "", 0, false
	}
	bracketed := strings.HasPrefix(authority, "[")
	if bracketed != strings.Contains(host, ":") {
		return "", 0, false
	}
	if bracketed {
		addr, err := netip.ParseAddr(host)
		if err != nil || addr.Zone() != "" {
			return "", 0, false
		}
		return host, int(port), true
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return host, int(port), true
	}
	if !homeDNSName(host) {
		return "", 0, false
	}
	return host, int(port), true
}

func homeDNSName(host string) bool {
	host = strings.TrimSuffix(host, ".")
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if label == "" || len(label) > homeMaxLabelLength {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' {
				return false
			}
		}
	}
	last := labels[len(labels)-1]
	return !strings.HasPrefix(strings.ToLower(last), "0x") && strings.Trim(last, "0123456789") != ""
}

func (h *homeConnection) wrap(next http.Handler) http.Handler {
	if h == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodConnect:
			h.ServeHTTP(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/health":
			w.Header().Set(HomeConnectionHeader, "1")
			next.ServeHTTP(w, r)
		default:
			next.ServeHTTP(w, r)
		}
	})
}
