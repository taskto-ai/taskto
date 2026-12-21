package integrations

import (
	"context"
	"log/slog"
	"net/http"
)

const (
	FileUseList   = "list"
	FileUseSearch = "search"
	FileUseRead   = "read"
	FileUseSend   = "send"
)

type FileCounter interface {
	CloudFile(ctx context.Context, workspace, user int64, use, source string) error
}

type fileCounterHolder struct{ counter FileCounter }

func (s *Service) SetFileCounter(counter FileCounter) {
	s.fileCounter.Store(&fileCounterHolder{counter})
}

func (s *Service) countFile(ctx context.Context, workspace, user int64, source, use string) {
	held := s.fileCounter.Load()
	if held == nil || held.counter == nil {
		return
	}
	if err := held.counter.CloudFile(context.WithoutCancel(ctx), workspace, user, use, source); err != nil {
		slog.WarnContext(ctx, "integrations: counting a cloud file use failed", "use", use, "source", source, "err", err)
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) succeeded() bool { return w.status >= 200 && w.status < 300 }
