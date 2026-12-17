package nodejobs

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type output struct {
	mu        sync.Mutex
	path      string
	f         *os.File
	size      int64
	cap       int64
	truncated bool
}

func openOutput(dir string, limit int64) (*output, error) {
	path := filepath.Join(dir, outName)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &output{path: path, f: f, cap: limit}, nil
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	written := len(p)
	if o.f == nil {
		return written, nil
	}
	if int64(len(p)) > o.cap/2 {
		p = p[int64(len(p))-o.cap/2:]
		o.truncated = true
	}
	if o.size+int64(len(p)) > o.cap && o.compact() != nil {
		return written, nil
	}
	n, err := o.f.Write(p)
	o.size += int64(n)
	if err != nil {
		_ = o.f.Close()
		o.f = nil
	}
	return written, nil
}

func (o *output) compact() error {
	keep := o.cap / 2
	raw := make([]byte, keep)
	n, err := o.f.ReadAt(raw, o.size-keep)
	if err != nil && !errors.Is(err, io.EOF) {
		return o.drop(err)
	}
	if err := o.f.Close(); err != nil {
		o.f = nil
		return err
	}
	o.f = nil
	for range 10 {
		if err = writeFile(o.path, raw[:n]); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	f, err := os.OpenFile(o.path, os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	o.f, o.size, o.truncated = f, int64(n), true
	return nil
}

func (o *output) drop(err error) error {
	_ = o.f.Close()
	o.f = nil
	return err
}

func (o *output) Truncated() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.truncated
}

func (o *output) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.f == nil {
		return nil
	}
	err := o.f.Close()
	o.f = nil
	return err
}
