package loadstats

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	Unmatched = "unmatched"
	CSRF      = "csrf"
	Account   = "account"
	Gateway   = "gateway"
)

var BucketBoundsMillis = [...]int64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000}

const classes = 5

type route struct {
	byClass [classes]atomic.Int64
	buckets [len(BucketBoundsMillis) + 1]atomic.Int64
	sumNs   atomic.Int64
}

type Stats struct {
	now      func() time.Time
	started  time.Time
	inFlight atomic.Int64
	busy     atomic.Int64
	mu       sync.RWMutex
	routes   map[string]*route
	sources  Sources
}

func New(now func() time.Time) *Stats {
	if now == nil {
		now = time.Now
	}
	return &Stats{now: now, started: now(), routes: map[string]*route{}}
}

func (s *Stats) Busy() { s.busy.Add(1) }

func (s *Stats) route(pattern string) *route {
	s.mu.RLock()
	r := s.routes[pattern]
	s.mu.RUnlock()
	if r != nil {
		return r
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r = s.routes[pattern]; r == nil {
		r = &route{}
		s.routes[pattern] = r
	}
	return r
}

type scopeKey struct{}

func (s *Stats) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.inFlight.Add(1)
		start := s.now()
		rec := &recorder{ResponseWriter: w, Context: r.Context()}
		inner := r.WithContext(rec)
		defer func() {
			failure := recover()
			s.inFlight.Add(-1)
			status := rec.code()
			if failure != nil {
				status = http.StatusInternalServerError
			}
			s.observe(rec.label(inner), status, s.now().Sub(start))
			if failure != nil {
				panic(failure)
			}
		}()
		next.ServeHTTP(rec, inner)
	})
}

func scope(r *http.Request) *recorder {
	rec, _ := r.Context().Value(scopeKey{}).(*recorder)
	return rec
}

func Router(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := scope(r)
		if rec == nil {
			next.ServeHTTP(w, r)
			return
		}
		defer func() { rec.pattern = r.Pattern }()
		next.ServeHTTP(w, r)
	})
}

func Layer(name string, wrap func(http.Handler) http.Handler, next http.Handler) http.Handler {
	inner := wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rec := scope(r); rec != nil {
			rec.layer = ""
		}
		next.ServeHTTP(w, r)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rec := scope(r); rec != nil {
			rec.layer = name
		}
		inner.ServeHTTP(w, r)
	})
}

func (s *Stats) observe(label string, status int, elapsed time.Duration) {
	rt := s.route(label)
	idx := status/100 - 1
	if idx < 0 || idx >= classes {
		idx = classes - 1
	}
	rt.byClass[idx].Add(1)
	b := len(BucketBoundsMillis)
	for i, bound := range BucketBoundsMillis {
		if elapsed <= time.Duration(bound)*time.Millisecond {
			b = i
			break
		}
	}
	rt.buckets[b].Add(1)
	rt.sumNs.Add(elapsed.Nanoseconds())
}

type recorder struct {
	http.ResponseWriter
	context.Context
	status  int
	pattern string
	layer   string
}

func (r *recorder) Value(key any) any {
	if key == (scopeKey{}) {
		return r
	}
	return r.Context.Value(key)
}

func (r *recorder) label(routed *http.Request) string {
	switch {
	case r.pattern != "":
		return r.pattern
	case routed.Pattern != "":
		return routed.Pattern
	case r.layer != "":
		return r.layer
	}
	return Unmatched
}

func (r *recorder) code() int {
	if r.status == 0 {
		return http.StatusOK
	}
	return r.status
}

func (r *recorder) WriteHeader(status int) {
	if r.status == 0 && (status >= 200 || status == http.StatusSwitchingProtocols) {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *recorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijacking is not supported")
	}
	if r.status == 0 {
		r.status = http.StatusSwitchingProtocols
	}
	return h.Hijack()
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

type Classes struct {
	Informational int64 `json:"informational"`
	Success       int64 `json:"success"`
	Redirect      int64 `json:"redirect"`
	ClientError   int64 `json:"client_error"`
	ServerError   int64 `json:"server_error"`
}

type Bucket struct {
	UpToMillis *int64 `json:"up_to_millis"`
	Count      int64  `json:"count"`
}

type Route struct {
	Route         string   `json:"route"`
	Requests      int64    `json:"requests"`
	Classes       Classes  `json:"classes"`
	TotalMillis   int64    `json:"total_millis"`
	LatencyMillis []Bucket `json:"latency_millis" apitypes:"nonnull"`
}

type SQLite struct {
	BusyReturns int64 `json:"busy_returns"`
}

type Report struct {
	Since    time.Time `json:"since"`
	Now      time.Time `json:"now"`
	InFlight int64     `json:"in_flight"`
	Requests int64     `json:"requests"`
	Classes  Classes   `json:"classes"`
	Routes   []Route   `json:"routes" apitypes:"nonnull"`
	SQLite   SQLite    `json:"sqlite"`
	Gauges   Gauges    `json:"gauges"`
}

func (s *Stats) Report() Report {
	s.mu.RLock()
	patterns := make([]string, 0, len(s.routes))
	for p := range s.routes {
		patterns = append(patterns, p)
	}
	s.mu.RUnlock()
	sort.Strings(patterns)
	out := Report{
		Since:    s.started.UTC(),
		Now:      s.now().UTC(),
		InFlight: s.inFlight.Load(),
		Routes:   make([]Route, 0, len(patterns)),
		SQLite:   SQLite{BusyReturns: s.busy.Load()},
	}
	for _, p := range patterns {
		rt := s.route(p)
		var c Classes
		c.Informational = rt.byClass[0].Load()
		c.Success = rt.byClass[1].Load()
		c.Redirect = rt.byClass[2].Load()
		c.ClientError = rt.byClass[3].Load()
		c.ServerError = rt.byClass[4].Load()
		item := Route{
			Route:         p,
			Classes:       c,
			Requests:      c.Informational + c.Success + c.Redirect + c.ClientError + c.ServerError,
			TotalMillis:   rt.sumNs.Load() / int64(time.Millisecond),
			LatencyMillis: make([]Bucket, 0, len(rt.buckets)),
		}
		for i := range rt.buckets {
			b := Bucket{Count: rt.buckets[i].Load()}
			if i < len(BucketBoundsMillis) {
				bound := BucketBoundsMillis[i]
				b.UpToMillis = &bound
			}
			item.LatencyMillis = append(item.LatencyMillis, b)
		}
		out.Routes = append(out.Routes, item)
		out.Requests += item.Requests
		out.Classes.Informational += c.Informational
		out.Classes.Success += c.Success
		out.Classes.Redirect += c.Redirect
		out.Classes.ClientError += c.ClientError
		out.Classes.ServerError += c.ServerError
	}
	return out
}
