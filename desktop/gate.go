package main

import (
	"net/http"
	"strconv"
	"sync/atomic"
)

const windowIDHeader = "X-Wails-Window-Id"

type panelGate struct {
	panel   atomic.Uint64
	refused atomic.Uint64
}

func (g *panelGate) allow(window uint) { g.panel.Store(uint64(window)) }

func (g *panelGate) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panel := g.panel.Load()
		given := r.Header.Values(windowIDHeader)
		if panel == 0 || len(given) != 1 || given[0] != strconv.FormatUint(panel, 10) {
			g.refused.Add(1)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
