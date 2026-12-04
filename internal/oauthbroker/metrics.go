package oauthbroker

import (
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
)

type route int

const (
	routeStart route = iota
	routeCallback
	routeResult
	routeRefresh
	routeCount
)

var routeNames = [routeCount]string{"start", "callback", "result", "refresh"}

type reason int

const (
	limitedAddress reason = iota
	limitedTotal
	upstreamBusy
	storeFull
	unavailable
	providerUnreachable
	unauthorized
	reasonCount
)

var reasonNames = [reasonCount]string{"limited_address", "limited_total", "upstream_busy", "store_full", "unavailable", "provider_unreachable", "unauthorized"}

var reasonStatus = [reasonCount]int{
	limitedAddress:      http.StatusTooManyRequests,
	limitedTotal:        http.StatusTooManyRequests,
	upstreamBusy:        http.StatusServiceUnavailable,
	storeFull:           http.StatusServiceUnavailable,
	unavailable:         http.StatusServiceUnavailable,
	providerUnreachable: http.StatusBadGateway,
	unauthorized:        http.StatusUnauthorized,
}

type series struct {
	route  route
	reason reason
}

var refusalSeries = []series{
	{routeStart, unauthorized}, {routeStart, limitedAddress}, {routeStart, limitedTotal}, {routeStart, storeFull}, {routeStart, unavailable},
	{routeCallback, limitedAddress}, {routeCallback, limitedTotal}, {routeCallback, upstreamBusy}, {routeCallback, unavailable},
	{routeResult, unauthorized}, {routeResult, limitedAddress}, {routeResult, limitedTotal},
	{routeRefresh, unauthorized}, {routeRefresh, limitedAddress}, {routeRefresh, limitedTotal}, {routeRefresh, upstreamBusy}, {routeRefresh, providerUnreachable},
}

type Metrics struct {
	refusals [routeCount][reasonCount]atomic.Uint64
}

func (m *Metrics) count(rt route, why reason) {
	m.refusals[rt][why].Add(1)
}

func (m *Metrics) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	b.WriteString("# HELP taskto_oauth_broker_refusals_total Requests the broker refused with 401, 429, 502 or 503, by route and reason, since it started.\n")
	b.WriteString("# TYPE taskto_oauth_broker_refusals_total counter\n")
	for _, s := range refusalSeries {
		b.WriteString("taskto_oauth_broker_refusals_total{route=\"" + routeNames[s.route] + "\",reason=\"" + reasonNames[s.reason] + "\",status=\"" + strconv.Itoa(reasonStatus[s.reason]) + "\"} ")
		b.WriteString(strconv.FormatUint(m.refusals[s.route][s.reason].Load(), 10))
		b.WriteByte('\n')
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(b.String()))
}
