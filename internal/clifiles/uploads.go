package clifiles

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

const (
	UploadThreshold    = 32 << 20
	MaxUploadTotal     = 8 << 30
	uploadAttempts     = 6
	defaultUploadPause = time.Second
)

var (
	ErrUploadSource       = errors.New("a file changed while it was sent")
	errUploadsUnsupported = errors.New("the computer has no resumable uploads")
)

type Uploader interface {
	UploadStart(ctx context.Context, a cliowner.Account, conversation int64, spec cliworker.UploadSpec) (cliworker.UploadState, error)
	UploadAppend(ctx context.Context, a cliowner.Account, conversation int64, id string, offset, total int64, chunk []byte) (int64, error)
	UploadFinish(ctx context.Context, a cliowner.Account, conversation int64, id string) (cliworker.FileState, error)
}

const unsupportedFor = 10 * time.Minute

func (s *Service) uploaderOf(worker Worker, t Turn) Uploader {
	if t.Node == 0 {
		return nil
	}
	s.mu.Lock()
	until, no := s.noUploads[t.Node]
	s.mu.Unlock()
	if no && s.o.Now().Before(until) {
		return nil
	}
	up, _ := worker.(Uploader)
	return up
}

func (s *Service) markNoUploads(node int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.noUploads == nil {
		s.noUploads = map[int64]time.Time{}
	}
	s.noUploads[node] = s.o.Now().Add(unsupportedFor)
}

func (s *Service) uploadAbove() int64 {
	if s.o.UploadAbove > 0 {
		return s.o.UploadAbove
	}
	return UploadThreshold
}

func (s *Service) uploadMax() int64 {
	max := int64(cliworker.DefaultMaxUpload)
	if m := s.o.Knowledge.MaxFileSize(); m > 0 && m < max {
		return m
	}
	return max
}

func (s *Service) uploadPause() time.Duration {
	switch {
	case s.o.UploadPause < 0:
		return 0
	case s.o.UploadPause == 0:
		return defaultUploadPause
	}
	return s.o.UploadPause
}

type uploadSource struct {
	open func() (io.ReadCloser, error)
	rc   io.ReadCloser
	h    hash.Hash
	pos  int64
}

func (u *uploadSource) close() {
	if u.rc != nil {
		_ = u.rc.Close()
		u.rc = nil
	}
}

func (u *uploadSource) seek(to int64) error {
	if u.rc != nil && to < u.pos {
		u.close()
	}
	if u.rc == nil {
		rc, err := u.open()
		if err != nil {
			return err
		}
		u.rc, u.h, u.pos = rc, sha256.New(), 0
	}
	if to > u.pos {
		n, err := io.CopyN(u.h, u.rc, to-u.pos)
		u.pos += n
		if err != nil {
			return fmt.Errorf("%w: %w", ErrUploadSource, err)
		}
	}
	return nil
}

func (u *uploadSource) read(buf []byte) error {
	n, err := io.ReadFull(io.TeeReader(u.rc, u.h), buf)
	u.pos += int64(n)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUploadSource, err)
	}
	return nil
}

func (u *uploadSource) sum() string { return hex.EncodeToString(u.h.Sum(nil)) }

type fileSender struct {
	s        *Service
	worker   Worker
	up       Uploader
	acct     cliowner.Account
	conv     int64
	spec     cliworker.UploadSpec
	src      *uploadSource
	buf      []byte
	bufStart int64
	id       string
	offset   int64
	failures int
	verified bool
}

func (s *Service) uploadFile(ctx context.Context, worker Worker, up Uploader, acct cliowner.Account, conversation int64, p *spacePlan, rel string) (cliworker.FileState, error) {
	entry := p.want[rel]
	src := &uploadSource{open: func() (io.ReadCloser, error) {
		got, rc, err := s.o.Knowledge.Stream(ctx, p.sp, rel, p.head)
		if err != nil {
			return nil, err
		}
		if got.Size != entry.Size {
			_ = rc.Close()
			return nil, fmt.Errorf("%w: its size", ErrUploadSource)
		}
		return rc, nil
	}}
	defer src.close()
	if err := src.seek(entry.Size); err != nil {
		return cliworker.FileState{}, err
	}
	spec := cliworker.UploadSpec{Path: joinPath(p.row.folder, rel), Size: entry.Size, SHA256: src.sum()}
	src.close()
	f := &fileSender{s: s, worker: worker, up: up, acct: acct, conv: conversation, spec: spec, src: src}
	return f.run(ctx)
}

func (f *fileSender) run(ctx context.Context) (cliworker.FileState, error) {
	for {
		if err := ctx.Err(); err != nil {
			return cliworker.FileState{}, err
		}
		var err error
		switch {
		case f.id == "":
			err = f.start(ctx)
		case f.offset < f.spec.Size:
			err = f.chunk(ctx)
		default:
			var done cliworker.FileState
			if done, err = f.finish(ctx); err == nil {
				return done, nil
			}
		}
		if err == nil {
			continue
		}
		if !f.recover(ctx, err) {
			return cliworker.FileState{}, err
		}
	}
}

func (f *fileSender) start(ctx context.Context) error {
	st, err := f.up.UploadStart(ctx, f.acct, f.conv, f.spec)
	if errors.Is(err, cliworker.ErrUnavailable) || errors.Is(err, cliworker.ErrNotFound) {
		return fmt.Errorf("%w: %w", errUploadsUnsupported, err)
	}
	if err != nil {
		return err
	}
	f.id, f.offset = st.ID, st.Offset
	return nil
}

func (f *fileSender) chunk(ctx context.Context) error {
	end := min(f.offset+cliworker.UploadChunk, f.spec.Size)
	var data []byte
	if have := f.bufStart + int64(len(f.buf)); len(f.buf) > 0 && f.offset >= f.bufStart && f.offset < have {
		data = f.buf[f.offset-f.bufStart:]
	} else {
		if err := f.src.seek(f.offset); err != nil {
			return err
		}
		if f.buf == nil {
			f.buf = make([]byte, 0, cliworker.UploadChunk)
		}
		f.buf = f.buf[:end-f.offset]
		f.bufStart = f.offset
		if err := f.src.read(f.buf); err != nil {
			f.buf = f.buf[:0]
			return err
		}
		data = f.buf
	}
	next, err := f.up.UploadAppend(ctx, f.acct, f.conv, f.id, f.offset, f.spec.Size, data)
	if err != nil {
		return err
	}
	if next > f.offset {
		f.failures = 0
	}
	f.offset = next
	return nil
}

func (f *fileSender) verify() error {
	if f.verified {
		return nil
	}
	if err := f.src.seek(f.spec.Size); err != nil {
		return err
	}
	if f.src.sum() != f.spec.SHA256 {
		return fmt.Errorf("%w: its bytes", ErrUploadSource)
	}
	f.verified = true
	return nil
}

func (f *fileSender) finish(ctx context.Context) (cliworker.FileState, error) {
	if err := f.verify(); err != nil {
		return cliworker.FileState{}, err
	}
	done, err := f.up.UploadFinish(ctx, f.acct, f.conv, f.id)
	if err != nil {
		return cliworker.FileState{}, err
	}
	if done.Path != f.spec.Path || done.Size != f.spec.Size || done.SHA256 != f.spec.SHA256 {
		return cliworker.FileState{}, fmt.Errorf("%w: a finished upload", cliworker.ErrBadReply)
	}
	return done, nil
}

func (f *fileSender) recover(ctx context.Context, err error) bool {
	var held *cliworker.UploadOffsetError
	progressed := false
	switch {
	case ctx.Err() != nil:
		return false
	case errors.As(err, &held):
		progressed = held.Held > f.offset
		if held.Held > f.spec.Size {
			f.id, f.offset = "", 0
		} else {
			f.offset = held.Held
		}
	case errors.Is(err, cliworker.ErrUploadMissing):
		f.id, f.offset = "", 0
	case errors.Is(err, cliworker.ErrUploadFull), errors.Is(err, cliworker.ErrBusy), errors.Is(err, cliworker.ErrUnreachable):
		if f.offset < f.spec.Size {
			f.id = ""
		}
	default:
		return false
	}
	if progressed {
		f.failures = 0
	}
	if f.failures++; f.failures > uploadAttempts {
		return false
	}
	if pause := f.s.uploadPause(); pause > 0 {
		t := time.NewTimer(pause)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
			return false
		}
	}
	return true
}
