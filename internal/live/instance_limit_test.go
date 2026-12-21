package live

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/instancelimits"
)

func TestTheInstanceLimitCountsEveryUserAndHoldsUnderParallelSubscribes(t *testing.T) {
	h := New(Config{})
	limit := instancelimits.NewCounter(instancelimits.Streams)
	limit.SetLimit(6)
	h.UseInstanceLimit(limit)
	var opened, refused atomic.Int64
	var stops sync.Map
	var wg sync.WaitGroup
	for user := range 60 {
		wg.Go(func() {
			_, _, stop, err := h.Subscribe(context.Background(), room, int64(user+1))
			if err != nil {
				if _, ok := instancelimits.AsFull(err); !ok {
					t.Errorf("user %d: %v", user, err)
				}
				refused.Add(1)
				return
			}
			opened.Add(1)
			stops.Store(user, stop)
		})
	}
	wg.Wait()
	if opened.Load() != 6 || refused.Load() != 54 {
		t.Fatalf("opened %d and refused %d, want 6 and 54", opened.Load(), refused.Load())
	}
	limit.SetLimit(2)
	if n := h.openStreams(); n != 6 {
		t.Fatalf("lowering the limit cut %d of 6 open streams", 6-n)
	}
	if _, _, _, err := h.Subscribe(context.Background(), room, 1000); err == nil {
		t.Fatal("a stream opened over the lowered limit")
	}
	stops.Range(func(_, v any) bool {
		v.(func())()
		return true
	})
	if limit.Held() != 0 {
		t.Fatalf("held = %d after every stop", limit.Held())
	}
	if _, _, _, err := h.Subscribe(context.Background(), room, 1000); err != nil {
		t.Fatalf("refused with none open: %v", err)
	}
}

func TestTheInstanceLimitRefusalIsCodedAndKeepsThePerUserCap(t *testing.T) {
	g := newRig(t, Config{MaxStreams: 2})
	limit := instancelimits.NewCounter(instancelimits.Streams)
	limit.SetLimit(3)
	g.hub.UseInstanceLimit(limit)
	g.connect("a")
	g.connect("b")
	status, code, _ := g.refused("c", "")
	if status != http.StatusTooManyRequests || code != apierr.CodeTooManyStreams {
		t.Fatalf("a third stream of one user = %d %q, the per-user cap must answer", status, code)
	}
	other := g.open("c", "user=2")
	g.t.Cleanup(func() { _ = other.Body.Close() })
	if other.StatusCode != http.StatusOK {
		t.Fatalf("a second user = %d", other.StatusCode)
	}
	status, code, params := g.refused("d", "user=3")
	if status != http.StatusTooManyRequests || code != apierr.CodeInstanceStreamsFull || params["max"] != float64(3) {
		t.Fatalf("a stream over the instance limit = %d %q %v", status, code, params)
	}
}
