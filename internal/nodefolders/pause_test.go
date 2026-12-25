package nodefolders_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodefolders"
)

func TestAPausedComputerStartsNoFileWorkAndFinishesWhatBegan(t *testing.T) {
	var paused atomic.Bool
	r := newRig(t, nodefolders.WithHold(nodeactivity.Paused.While(paused.Load)))
	r.write(r.shared, "a.txt", "hello")
	ctx := context.Background()
	paused.Store(true)
	if _, err := r.client.List(ctx, readWriteID, ""); !errors.Is(err, nodefolders.ErrPaused) {
		t.Errorf("a list: %v", err)
	}
	if _, err := r.client.Read(ctx, readWriteID, "a.txt", 0, 3); !errors.Is(err, nodefolders.ErrPaused) {
		t.Errorf("a read: %v", err)
	}
	if _, err := upload(r, readWriteID, "b.txt", []byte("new"), false); !errors.Is(err, nodefolders.ErrPaused) {
		t.Errorf("an upload: %v", err)
	}
	if _, err := r.client.Read(ctx, readWriteID, "a.txt", 1, 3); !errors.Is(err, nodefolders.ErrPaused) {
		t.Errorf("a read that skips the first byte: %v", err)
	}
	paused.Store(false)
	if _, err := r.client.Read(ctx, readWriteID, "a.txt", 0, 3); err != nil {
		t.Fatal(err)
	}
	r.write(r.shared, "other.txt", "hello")
	paused.Store(true)
	if part, err := r.client.Read(ctx, readWriteID, "a.txt", 3, 2); err != nil || string(part.Data) != "lo" {
		t.Errorf("the rest of a read: %q %v", part.Data, err)
	}
	if _, err := r.client.Read(ctx, readWriteID, "a.txt", 0, 3); !errors.Is(err, nodefolders.ErrPaused) {
		t.Errorf("the same file from its start: %v", err)
	}
	if _, err := r.client.Read(ctx, readWriteID, "other.txt", 3, 2); !errors.Is(err, nodefolders.ErrPaused) {
		t.Errorf("another file: %v", err)
	}
	paused.Store(false)
	pausing := &pausingReader{data: bytes.NewReader([]byte("new")), pause: func() { paused.Store(true) }}
	if _, err := r.client.Upload(ctx, readWriteID, "b.txt", false, pausing, 3); err != nil || !paused.Load() {
		t.Errorf("an upload that began before the pause: %v (paused %v)", err, paused.Load())
	}
}

type pausingReader struct {
	data  *bytes.Reader
	pause func()
	begun int
}

func (p *pausingReader) Read(b []byte) (int, error) { return p.data.Read(b) }

func (p *pausingReader) ReadAt(b []byte, at int64) (int, error) {
	if at == 0 {
		p.begun++
	}
	if p.begun == 2 {
		p.pause()
	}
	return p.data.ReadAt(b, at)
}

type losing struct {
	direct
	step  string
	after bool
	lost  func()
	once  atomic.Bool
}

func (l *losing) RoundTrip(req *http.Request) (*http.Response, error) {
	drops := req.Method == http.MethodPut
	if l.step != "" {
		drops = strings.HasSuffix(req.URL.Path, l.step)
	}
	if !drops || !l.once.CompareAndSwap(false, true) {
		return l.direct.RoundTrip(req)
	}
	if l.after {
		if _, err := l.direct.RoundTrip(req); err != nil {
			return nil, err
		}
	}
	l.lost()
	return nil, errors.New("the link dropped")
}

func TestAnUploadThatBeganBeforeThePauseOutlivesALostLink(t *testing.T) {
	for name, tc := range map[string]struct {
		step  string
		after bool
	}{
		"a part that never arrived":       {},
		"a part whose answer was lost":    {after: true},
		"the last step, its answer lost":  {step: "/commit", after: true},
		"the last step, it never arrived": {step: "/commit"},
	} {
		t.Run(name, func(t *testing.T) {
			var paused atomic.Bool
			r := newRig(t, nodefolders.WithHold(nodeactivity.Paused.While(paused.Load)))
			link := &losing{direct: direct{h: r.h, identity: identity}, step: tc.step, after: tc.after, lost: func() { paused.Store(true) }}
			client := nodefolders.NewClient(&http.Client{Transport: link}, user)
			if _, err := client.Upload(context.Background(), readWriteID, "b.txt", false, bytes.NewReader([]byte("new")), 3); err != nil || !paused.Load() {
				t.Fatalf("paused %v: %v", paused.Load(), err)
			}
			if data, err := os.ReadFile(filepath.Join(r.shared, "b.txt")); err != nil || string(data) != "new" {
				t.Fatalf("%q %v", data, err)
			}
			if _, err := upload(r, readWriteID, "c.txt", []byte("more"), false); !errors.Is(err, nodefolders.ErrPaused) {
				t.Fatalf("another upload: %v", err)
			}
		})
	}
}

func TestAComputerWithAnUnsafeAccountStartsNoFileWork(t *testing.T) {
	r := newRig(t, nodefolders.WithHold(func() nodeactivity.Hold { return nodeactivity.UnsafeAccount }))
	r.write(r.shared, "a.txt", "hello")
	_, listed := r.client.List(context.Background(), readWriteID, "")
	_, read := r.client.Read(context.Background(), readWriteID, "a.txt", 0, 3)
	_, uploaded := upload(r, readWriteID, "b.txt", []byte("new"), false)
	for name, err := range map[string]error{"a list": listed, "a read": read, "an upload": uploaded} {
		if !errors.Is(err, nodefolders.ErrUnsafeAccount) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
