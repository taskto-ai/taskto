package server

import (
	"bufio"
	"net"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/db"
)

const busyRetrySeconds = "2"

func busyRetry(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, mark := db.WithBusyMark(r.Context())
		r = r.WithContext(ctx)
		next.ServeHTTP(&busyWriter{ResponseWriter: w, request: r, mark: mark}, r)
	})
}

type busyWriter struct {
	http.ResponseWriter
	request *http.Request
	mark    *db.BusyMark
}

func (b *busyWriter) WriteHeader(status int) {
	if status == http.StatusInternalServerError && b.mark.Hit() && b.request.Context().Err() == nil {
		b.Header().Del("Content-Length")
		b.Header().Set("Retry-After", busyRetrySeconds)
		apierr.Write(b.ResponseWriter, http.StatusServiceUnavailable, apierr.CodeBusyRetry, "the database is busy: try again in a moment")
		b.ResponseWriter = answered{b.ResponseWriter}
		return
	}
	b.ResponseWriter.WriteHeader(status)
}

type answered struct {
	http.ResponseWriter
}

func (answered) WriteHeader(int) {}

func (answered) Write(p []byte) (int, error) { return len(p), nil }

func (b *busyWriter) Flush() {
	if f, ok := b.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (b *busyWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := b.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	return h.Hijack()
}

func (b *busyWriter) Unwrap() http.ResponseWriter { return b.ResponseWriter }
