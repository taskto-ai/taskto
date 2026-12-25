package nodefolders_test

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/nodefolders"
)

func TestAPausedComputerStartsNoFileWorkAndFinishesWhatBegan(t *testing.T) {
	var paused atomic.Bool
	r := newRig(t, nodefolders.WithPause(paused.Load))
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
	if part, err := r.client.Read(ctx, readWriteID, "a.txt", 3, 2); err != nil || string(part.Data) != "lo" {
		t.Errorf("the rest of a read: %q %v", part.Data, err)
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
