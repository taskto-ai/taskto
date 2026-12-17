//go:build unix

package cliworker

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	partSuffix = ".part"
	metaSuffix = ".json"
)

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func (w *Worker) uploadsLive() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case w.closed:
		return ErrClosed
	case w.revoked:
		return ErrRevoked
	}
	return nil
}

func (w *Worker) convRoot(ctx context.Context, a cliowner.Account, conversation int64, bind bool) (*os.Root, error) {
	if err := w.uploadsLive(); err != nil {
		return nil, err
	}
	held, path, err := w.nodeHeldAt(ctx, a, conversation, bind)
	if err != nil {
		return nil, err
	}
	defer held.Close()
	return openHeldRoot(held, path)
}

func openHeldRoot(held *os.File, path string) (*os.Root, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, errNodeDir
	}
	want, err := held.Stat()
	got, gerr := root.Stat(".")
	if err != nil || gerr != nil || !os.SameFile(want, got) {
		_ = root.Close()
		return nil, ErrFilesMissing
	}
	return root, nil
}

func uploadNames(id string) (part, meta string) { return id + partSuffix, id + metaSuffix }

func newUploadID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func openRegular(parent *os.Root, name string, flag int) (*os.File, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || hardLinked(info) {
		return nil, errChanged
	}
	f, err := parent.OpenFile(name, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || hardLinked(opened) {
		_ = f.Close()
		return nil, errChanged
	}
	return f, nil
}

func removeUploadFiles(partial *os.Root, id string) {
	part, meta := uploadNames(id)
	for _, name := range []string{part, meta} {
		if err := partial.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("cliworker: removing an upload's file", "err", err)
		}
	}
}

func (ns *nodeState) partialOf(conversation int64) (*os.Root, func(), error) {
	if err := ns.mu.LockContext(context.Background()); err != nil {
		return nil, nil, err
	}
	held, path, err := ns.open(conversation, false)
	ns.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	defer held.Close()
	conv, err := openHeldRoot(held, path)
	if err != nil {
		return nil, nil, err
	}
	partial, err := descend(conv, partialDir, false, false)
	if err != nil {
		_ = conv.Close()
		return nil, nil, err
	}
	return partial, func() { _ = partial.Close(); _ = conv.Close() }, nil
}

func (ns *nodeState) discard(u *upload) {
	ns.uploads.drop(u.id)
	partial, closeAll, err := ns.partialOf(u.conversation)
	if err != nil {
		return
	}
	defer closeAll()
	removeUploadFiles(partial, u.id)
}

func (ns *nodeState) expireUploads() {
	now := ns.now()
	for _, u := range ns.uploads.take(func(u *upload) bool { return now.Sub(u.touched) > UploadLifetime }) {
		partial, closeAll, err := ns.partialOf(u.conversation)
		if err != nil {
			continue
		}
		removeUploadFiles(partial, u.id)
		closeAll()
	}
}

func (ns *nodeState) dropConversationUploads(conversation int64) {
	ns.uploads.take(func(u *upload) bool { return u.conversation == conversation })
	if err := ns.mu.LockContext(context.Background()); err != nil {
		return
	}
	held, path, err := ns.open(conversation, false)
	ns.mu.Unlock()
	if err != nil {
		return
	}
	defer held.Close()
	conv, err := openHeldRoot(held, path)
	if err != nil {
		return
	}
	defer conv.Close()
	if err := removeAll(conv, partialDir); err != nil {
		slog.Warn("cliworker: removing a conversation's partial uploads", "err", err)
	}
}

func readUploadMeta(partial *os.Root, id string) (UploadSpec, bool) {
	_, meta := uploadNames(id)
	f, err := openRegular(partial, meta, os.O_RDONLY)
	if err != nil {
		return UploadSpec{}, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, NodeMaxUploadBody+1))
	var spec UploadSpec
	if err != nil || len(raw) > NodeMaxUploadBody || decodeStrictBytes(raw, &spec) != nil {
		return UploadSpec{}, false
	}
	return spec, true
}

func (ns *nodeState) loadUploads() error {
	sub, err := ns.root.OpenRoot(ns.pairing)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer sub.Close()
	entries, err := readNames(sub, 1<<16)
	if err != nil {
		return err
	}
	for _, e := range entries {
		digits, ok := strings.CutPrefix(e.Name(), "c")
		conversation, perr := strconv.ParseInt(digits, 10, 64)
		if !ok || perr != nil || conversation <= 0 || strconv.FormatInt(conversation, 10) != digits || !e.IsDir() {
			continue
		}
		ns.loadConversation(sub, e.Name(), conversation)
	}
	return nil
}

func (ns *nodeState) loadConversation(sub *os.Root, name string, conversation int64) {
	conv, err := descend(sub, name, false, false)
	if err != nil {
		return
	}
	defer conv.Close()
	partial, err := descend(conv, partialDir, false, false)
	if err != nil {
		return
	}
	defer partial.Close()
	names, err := readNames(partial, 1<<12)
	if err != nil {
		_ = removeAll(conv, partialDir)
		return
	}
	ids := map[string]bool{}
	for _, e := range names {
		stem, isPart := strings.CutSuffix(e.Name(), partSuffix)
		if !isPart {
			stem, _ = strings.CutSuffix(e.Name(), metaSuffix)
		}
		if ValidUploadID(stem) && stem != e.Name() {
			ids[stem] = true
			continue
		}
		_ = partial.Remove(e.Name())
	}
	now := ns.now()
	for id := range ids {
		if !ns.adoptUpload(partial, conversation, id, now) {
			removeUploadFiles(partial, id)
		}
	}
}

func (ns *nodeState) adoptUpload(partial *os.Root, conversation int64, id string, now time.Time) bool {
	if !ValidUploadID(id) {
		return false
	}
	spec, ok := readUploadMeta(partial, id)
	if !ok || spec.check(ns.uploads.maxUpload) != nil {
		return false
	}
	part, _ := uploadNames(id)
	f, err := openRegular(partial, part, os.O_RDONLY)
	if err != nil {
		return false
	}
	info, err := f.Stat()
	_ = f.Close()
	if err != nil || info.Size() > spec.Size || now.Sub(info.ModTime()) > UploadLifetime {
		return false
	}
	return ns.uploads.adopt(id, conversation, spec, info.ModTime())
}

func (w *Worker) uploadGuard(conversation int64) (func(), error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.expiring == conversation {
		return nil, ErrBusy
	}
	if w.copyOps == nil {
		w.copyOps = map[int64]int{}
	}
	w.copyOps[conversation]++
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.copyOps[conversation]--
		if w.copyOps[conversation] == 0 {
			delete(w.copyOps, conversation)
		}
	}, nil
}

func (n nodeFiles) UploadStart(ctx context.Context, a cliowner.Account, conversation int64, spec UploadSpec) (UploadState, error) {
	ns := n.w.node
	if ns == nil {
		return UploadState{}, ErrNotNode
	}
	if err := spec.check(ns.uploads.maxUpload); err != nil {
		return UploadState{}, err
	}
	release, err := n.w.uploadGuard(conversation)
	if err != nil {
		return UploadState{}, err
	}
	defer release()
	conv, err := n.w.convRoot(ctx, a, conversation, true)
	if err != nil {
		return UploadState{}, err
	}
	defer conv.Close()
	ns.expireUploads()
	id, err := newUploadID()
	if err != nil {
		return UploadState{}, err
	}
	u, again, err := ns.uploads.begin(id, conversation, spec, ns.now())
	if err != nil {
		return UploadState{}, err
	}
	partial, err := descend(conv, partialDir, true, false)
	if err != nil {
		if !again {
			ns.uploads.drop(id)
		}
		return UploadState{}, err
	}
	defer partial.Close()
	if again {
		return resumeState(ns, partial, u)
	}
	if err := createUpload(partial, u); err != nil {
		removeUploadFiles(partial, u.id)
		ns.uploads.drop(u.id)
		return UploadState{}, err
	}
	ns.uploads.ready(u)
	return UploadState{ID: u.id}, nil
}

func resumeState(ns *nodeState, partial *os.Root, u *upload) (UploadState, error) {
	part, _ := uploadNames(u.id)
	f, err := openRegular(partial, part, os.O_RDONLY)
	if err != nil {
		ns.uploads.drop(u.id)
		removeUploadFiles(partial, u.id)
		return UploadState{}, ErrUploadMissing
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return UploadState{}, err
	}
	return UploadState{ID: u.id, Offset: info.Size()}, nil
}

func createUpload(partial *os.Root, u *upload) error {
	part, meta := uploadNames(u.id)
	f, err := partial.OpenFile(part, writeNewFlags, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	raw, err := json.Marshal(u.spec)
	if err != nil {
		return err
	}
	m, err := partial.OpenFile(meta, writeNewFlags, 0o600)
	if err != nil {
		return err
	}
	_, err = m.Write(raw)
	return errors.Join(err, m.Close())
}

func (n nodeFiles) UploadAppend(ctx context.Context, a cliowner.Account, conversation int64, id string, rng ContentRange, body io.Reader) (UploadProgress, error) {
	ns := n.w.node
	if ns == nil {
		return UploadProgress{}, ErrNotNode
	}
	if !ValidUploadID(id) {
		return UploadProgress{}, badRequest{errors.New("invalid upload")}
	}
	release, err := n.w.uploadGuard(conversation)
	if err != nil {
		return UploadProgress{}, err
	}
	defer release()
	conv, err := n.w.convRoot(ctx, a, conversation, false)
	if errors.Is(err, ErrFilesMissing) {
		return UploadProgress{}, ErrUploadMissing
	}
	if err != nil {
		return UploadProgress{}, err
	}
	defer conv.Close()
	u, err := ns.uploads.claim(conversation, id)
	if err != nil {
		return UploadProgress{}, err
	}
	var touched time.Time
	defer func() { ns.uploads.release(u, touched) }()
	if rng.Total != u.spec.Size {
		return UploadProgress{}, badRequest{errors.New("the total is not the upload's size")}
	}
	partial, err := descend(conv, partialDir, false, false)
	if err != nil {
		return UploadProgress{}, n.lost(u, err)
	}
	defer partial.Close()
	part, _ := uploadNames(id)
	f, err := openRegular(partial, part, os.O_WRONLY|os.O_APPEND)
	if err != nil {
		return UploadProgress{}, n.lost(u, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return UploadProgress{}, err
	}
	held := info.Size()
	if held > u.spec.Size {
		return UploadProgress{}, n.lost(u, errChanged)
	}
	if held != rng.Start {
		return UploadProgress{}, &UploadOffsetError{Held: held}
	}
	written, err := io.Copy(f, io.LimitReader(ctxReader{ctx, body}, rng.Length()))
	if written > 0 {
		touched = ns.now()
	}
	if err == nil && written != rng.Length() {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return UploadProgress{}, err
	}
	return UploadProgress{Offset: held + written}, nil
}

func (n nodeFiles) lost(u *upload, err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errChanged) || errors.Is(err, errNotDirectory) {
		n.w.node.discard(u)
		return ErrUploadMissing
	}
	return err
}

func (n nodeFiles) UploadFinish(ctx context.Context, a cliowner.Account, conversation int64, id string) (FileState, error) {
	ns := n.w.node
	if ns == nil {
		return FileState{}, ErrNotNode
	}
	if !ValidUploadID(id) {
		return FileState{}, badRequest{errors.New("invalid upload")}
	}
	release, err := n.w.uploadGuard(conversation)
	if err != nil {
		return FileState{}, err
	}
	defer release()
	conv, err := n.w.convRoot(ctx, a, conversation, false)
	if errors.Is(err, ErrFilesMissing) {
		return FileState{}, ErrUploadMissing
	}
	if err != nil {
		return FileState{}, err
	}
	defer conv.Close()
	u, err := ns.uploads.claim(conversation, id)
	if err != nil {
		return FileState{}, err
	}
	defer ns.uploads.release(u, time.Time{})
	partial, err := descend(conv, partialDir, false, false)
	if err != nil {
		return FileState{}, n.lost(u, err)
	}
	defer partial.Close()
	sum, size, err := hashPart(ctx, partial, id)
	if err != nil {
		return FileState{}, n.lost(u, err)
	}
	if size != u.spec.Size {
		return FileState{}, &UploadOffsetError{Held: size}
	}
	if sum != u.spec.SHA256 {
		ns.discard(u)
		return FileState{}, ErrUploadHash
	}
	state, err := placeUpload(conv, a, u)
	if err != nil {
		return FileState{}, err
	}
	ns.discard(u)
	return state, nil
}

func hashPart(ctx context.Context, partial *os.Root, id string) (string, int64, error) {
	part, _ := uploadNames(id)
	f, err := openRegular(partial, part, os.O_RDONLY)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, ctxReader{ctx, f})
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func placeUpload(conv *os.Root, a cliowner.Account, u *upload) (FileState, error) {
	files, closeFiles, err := openCopy(conv, a.CopyKey, a.CopyAdopt)
	if err != nil {
		return FileState{}, missing(err)
	}
	_, closeParent, err := descendAll(files, splitDir(u.spec.Path), true, false)
	closeFiles()
	if err != nil {
		if errors.Is(err, errNotDirectory) {
			return FileState{}, ErrFilesInvalid
		}
		return FileState{}, err
	}
	closeParent()
	part, _ := uploadNames(u.id)
	source, target := partialDir+"/"+part, "files/"+u.spec.Path
	if err := conv.Link(source, target); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return FileState{}, ErrUploadExists
		}
		return FileState{}, err
	}
	if err := conv.Remove(source); err != nil {
		_ = conv.Remove(target)
		return FileState{}, err
	}
	past := time.Now().Add(-racyMargin)
	if err := conv.Chtimes(target, past, past); err != nil {
		_ = conv.Remove(target)
		return FileState{}, err
	}
	info, err := conv.Lstat(target)
	if err != nil {
		_ = conv.Remove(target)
		return FileState{}, err
	}
	return FileState{Path: u.spec.Path, Size: u.spec.Size, SHA256: u.spec.SHA256, MTime: info.ModTime().UnixNano()}, nil
}
