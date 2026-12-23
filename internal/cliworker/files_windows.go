package cliworker

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"taskto.ai/taskto/internal/winsec"
)

type windowsFolder struct {
	ctx    context.Context
	policy winsec.Private
	root   string
}

func (f windowsFolder) open(name string, dir bool) (*os.File, error) {
	return f.policy.OpenWork(filepath.Join(f.root, filepath.FromSlash(name)), dir)
}

func (f windowsFolder) remove(name string, dir bool) error {
	return f.policy.RemoveWork(filepath.Join(f.root, filepath.FromSlash(name)), dir)
}

func (f windowsFolder) write(name string, source io.Reader) error {
	parts := strings.Split(name, "/")
	parent := f.root
	for _, part := range parts[:len(parts)-1] {
		parent = filepath.Join(parent, part)
		if err := f.policy.EnsureDir(parent); err != nil {
			return err
		}
	}
	return f.policy.WriteStream(f.ctx, parent, parts[len(parts)-1], source)
}

func (w *Worker) reserveFiles(ctx context.Context, id int64) (func(), error) {
	ns := w.node
	if err := ns.mu.LockContext(ctx); err != nil {
		return nil, ErrFilesTimeout
	}
	defer ns.mu.Unlock()
	if ns.busy[id] || len(ns.busy) >= nodeMaxTurns || w.filesIdle(id) != nil {
		return nil, ErrBusy
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.revoked {
		return nil, ErrRevoked
	}
	ns.busy[id] = true
	w.wg.Add(1)
	return func() {
		ns.mu.Lock()
		delete(ns.busy, id)
		ns.mu.Unlock()
		w.wg.Done()
	}, nil
}

func (d *windowsWork) mountFiles(w *Worker) {
	life, stop := context.WithCancel(context.Background())
	w.node.stopFiles = stop
	w.node.busy = map[int64]bool{}
	w.node.transfer = func(rw http.ResponseWriter, r *http.Request, id int64, op string) {
		ctx, cancel := context.WithTimeout(r.Context(), NodeCallTimeout)
		defer cancel()
		unlink := context.AfterFunc(life, cancel)
		defer unlink()
		closeBody := context.AfterFunc(ctx, func() { _ = r.Body.Close() })
		defer closeBody()
		release, err := w.reserveFiles(ctx, id)
		if err != nil {
			refuseNode(rw, err)
			return
		}
		defer release()
		var stream *streamWriter
		var result any
		var put putEnvelope
		var collect collectRequest
		var input io.Reader
		lim := DefaultFileLimits()
		switch op {
		case "files-put":
			br := bufio.NewReaderSize(r.Body, maxRemovalLine)
			line, err := br.ReadSlice('\n')
			if err != nil || decodeStrictBytes(line, &put) != nil {
				refuseNode(rw, ErrFilesInvalid)
				return
			}
			lim = put.Limits
			input = br
		case "files-collect":
			if DecodeStrict(r.Body, maxManifest, &collect) != nil {
				refuseNode(rw, ErrFilesInvalid)
				return
			}
			lim = collect.Limits
		case "files-remove":
		default:
			refuseNode(rw, ErrFilesInvalid)
			return
		}
		if lim.check() != nil || ctx.Err() != nil || life.Err() != nil || !closeBody() {
			refuseNode(rw, ErrFilesInvalid)
			return
		}
		run, end := context.WithTimeout(r.Context(), lim.timeout())
		defer end()
		stopRun := context.AfterFunc(life, end)
		defer stopRun()
		interrupt := context.AfterFunc(run, func() { _ = r.Body.Close() })
		defer interrupt()
		if deadline, ok := run.Deadline(); ok {
			_ = http.NewResponseController(rw).SetWriteDeadline(deadline)
		}
		if d.Record(op) != nil {
			refuseNode(rw, ErrNodeState)
			return
		}
		err = d.withFiles(run, id, op == "files-put" && r.Header.Get(copyAdoptHeader) != "1", lim, func(x *workExchange) error {
			var err error
			switch op {
			case "files-put":
				result, err = x.put(put.Remove, io.LimitReader(input, lim.Bytes+int64(lim.Files+1)*tarEntryFraming+(1<<20)))
			case "files-collect":
				stream = &streamWriter{rw: rw}
				err = x.collect(collect.Files, stream)
			case "files-remove":
				err = x.erase("")
				result = map[string]bool{"removed": err == nil}
			}
			return err
		})
		if errors.Is(err, ErrFilesMissing) && op == "files-remove" {
			result = map[string]bool{"removed": false}
			err = nil
		}
		if err != nil || run.Err() != nil {
			_ = d.Record("files-failed")
			if stream != nil && stream.started {
				return
			}
			switch {
			case run.Err() != nil:
				err = ErrFilesTimeout
			case errors.Is(err, ErrFilesLimit), errors.Is(err, ErrFilesMissing):
			default:
				err = ErrFilesInvalid
			}
			refuseNode(rw, err)
			return
		}
		if stream == nil {
			reply(rw, result)
		}
	}
}

func (d *windowsWork) withFiles(ctx context.Context, id int64, create bool, lim FileLimits, fn func(*workExchange) error) error {
	if ctx.Err() != nil {
		return ErrFilesTimeout
	}
	held, dir, err := d.conversation(id)
	if err != nil {
		return err
	}
	defer held.Close()
	root := filepath.Join(dir, "files")
	check := d.policy.CheckDir
	if create {
		check = d.policy.EnsureDir
	}
	if err := check(root); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrFilesMissing
		}
		return err
	}
	return fn(&workExchange{ctx: ctx, folder: windowsFolder{ctx, d.policy, root}, lim: lim})
}
