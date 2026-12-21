package integrations

import (
	"context"
	"log/slog"
	"sync"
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

type fileUse struct {
	s               *Service
	ctx             context.Context
	workspace, user int64
	source, use     string
}

type DeferredFileCounts struct {
	mu   sync.Mutex
	uses []fileUse
}

type deferredFileCountsKey struct{}

func DeferFileCounts(ctx context.Context) (context.Context, *DeferredFileCounts) {
	d := &DeferredFileCounts{}
	return context.WithValue(ctx, deferredFileCountsKey{}, d), d
}

func (d *DeferredFileCounts) Commit() {
	d.mu.Lock()
	uses := d.uses
	d.uses = nil
	d.mu.Unlock()
	for _, u := range uses {
		u.s.countFileNow(u.ctx, u.workspace, u.user, u.source, u.use)
	}
}

func (s *Service) countFile(ctx context.Context, workspace, user int64, source, use string) {
	if d, ok := ctx.Value(deferredFileCountsKey{}).(*DeferredFileCounts); ok {
		d.mu.Lock()
		d.uses = append(d.uses, fileUse{s: s, ctx: context.WithoutCancel(ctx), workspace: workspace, user: user, source: source, use: use})
		d.mu.Unlock()
		return
	}
	s.countFileNow(ctx, workspace, user, source, use)
}

func (s *Service) countFileNow(ctx context.Context, workspace, user int64, source, use string) {
	held := s.fileCounter.Load()
	if held == nil || held.counter == nil {
		return
	}
	if err := held.counter.CloudFile(context.WithoutCancel(ctx), workspace, user, use, source); err != nil {
		slog.WarnContext(ctx, "integrations: counting a cloud file use failed", "use", use, "source", source, "err", err)
	}
}
