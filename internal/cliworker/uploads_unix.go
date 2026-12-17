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

func convName(conversation int64) string { return "c" + strconv.FormatInt(conversation, 10) }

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

func (ns *nodeState) openPairing() (*os.Root, error) {
	info, err := ns.root.Lstat(ns.pairing)
	if err != nil {
		return nil, err
	}
	sub, err := ns.root.OpenRoot(ns.pairing)
	if err != nil {
		return nil, err
	}
	self, err := sub.Stat(".")
	if err != nil || !info.IsDir() || !os.SameFile(info, self) {
		_ = sub.Close()
		return nil, errChanged
	}
	return sub, nil
}

func (w *Worker) pairingRoot(ctx context.Context, a cliowner.Account, conversation int64, bind bool) (*os.Root, error) {
	if err := w.uploadsLive(); err != nil {
		return nil, err
	}
	held, _, err := w.nodeHeldAt(ctx, a, conversation, bind)
	if err != nil {
		return nil, err
	}
	defer held.Close()
	pair, err := w.node.openPairing()
	if err != nil {
		return nil, errNodeDir
	}
	want, err := held.Stat()
	got, gerr := pair.Lstat(convName(conversation))
	if err != nil || gerr != nil || !os.SameFile(want, got) {
		_ = pair.Close()
		return nil, ErrFilesMissing
	}
	return pair, nil
}

func stageDir(pair *os.Root, conversation int64, create bool) (*os.Root, func(), error) {
	return descendAll(pair, []string{partialDir, convName(conversation)}, create, false)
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

func removeIfThere(parent *os.Root, name string) error {
	if err := parent.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (ns *nodeState) removeStaged(u *upload) error {
	pair, err := ns.openPairing()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer pair.Close()
	stage, closeStage, err := stageDir(pair, u.conversation, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closeStage()
	part, meta := uploadNames(u.id)
	return errors.Join(removeIfThere(stage, part), removeIfThere(stage, meta))
}

func (ns *nodeState) reap() {
	for _, u := range ns.uploads.doomedList() {
		if err := ns.removeStaged(u); err != nil {
			slog.Warn("cliworker: removing a staged upload, tried again later", "err", err)
			continue
		}
		ns.uploads.drop(u.id)
	}
}

func (ns *nodeState) discard(u *upload) {
	ns.uploads.condemn(u)
	ns.reap()
}

func (ns *nodeState) expireUploads() {
	now := ns.now()
	ns.uploads.doom(func(u *upload) bool { return now.Sub(u.touched) > UploadLifetime })
	ns.reap()
}

func (ns *nodeState) dropConversationUploads(conversation int64) {
	ns.uploads.doom(func(u *upload) bool { return u.conversation == conversation })
	pair, err := ns.openPairing()
	if err == nil {
		defer pair.Close()
		var parent *os.Root
		if parent, err = descend(pair, partialDir, false, false); err == nil {
			err = removeAll(parent, convName(conversation))
			_ = parent.Close()
		}
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("cliworker: removing a conversation's partial uploads", "err", err)
		return
	}
	ns.reap()
}

func readUploadMeta(stage *os.Root, id string) (UploadSpec, bool) {
	_, meta := uploadNames(id)
	f, err := openRegular(stage, meta, os.O_RDONLY)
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
	pair, err := ns.openPairing()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer pair.Close()
	parent, err := descend(pair, partialDir, false, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer parent.Close()
	entries, err := readNames(parent, 1<<16)
	if err != nil {
		return err
	}
	for _, e := range entries {
		digits, ok := strings.CutPrefix(e.Name(), "c")
		conversation, perr := strconv.ParseInt(digits, 10, 64)
		if !ok || perr != nil || conversation <= 0 || strconv.FormatInt(conversation, 10) != digits {
			_ = removeAll(parent, e.Name())
			continue
		}
		ns.loadConversation(parent, e.Name(), conversation)
	}
	return nil
}

func (ns *nodeState) loadConversation(parent *os.Root, name string, conversation int64) {
	stage, err := descend(parent, name, false, false)
	if err != nil {
		_ = removeAll(parent, name)
		return
	}
	defer stage.Close()
	names, err := readNames(stage, 1<<12)
	if err != nil {
		_ = removeAll(parent, name)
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
		_ = removeAll(stage, e.Name())
	}
	now := ns.now()
	for id := range ids {
		if !ns.adoptUpload(stage, conversation, id, now) {
			part, meta := uploadNames(id)
			_ = removeIfThere(stage, part)
			_ = removeIfThere(stage, meta)
		}
	}
}

func (ns *nodeState) adoptUpload(stage *os.Root, conversation int64, id string, now time.Time) bool {
	spec, ok := readUploadMeta(stage, id)
	if !ok || spec.check(ns.uploads.maxUpload) != nil {
		return false
	}
	part, _ := uploadNames(id)
	f, err := openRegular(stage, part, os.O_RDONLY)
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

func (ns *nodeState) startUploadSweeper(every time.Duration) {
	if every <= 0 {
		every = time.Minute
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	ns.stopUploads = func() {
		cancel()
		<-done
	}
	go func() {
		defer close(done)
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				ns.expireUploads()
			}
		}
	}()
}

func (w *Worker) uploadGuard(conversation int64) (func(), error) {
	fence := w.node.uploads.fence(conversation)
	fence.RLock()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.expiring == conversation {
		fence.RUnlock()
		return nil, ErrBusy
	}
	if w.copyOps == nil {
		w.copyOps = map[int64]int{}
	}
	w.copyOps[conversation]++
	return func() {
		w.mu.Lock()
		w.copyOps[conversation]--
		if w.copyOps[conversation] == 0 {
			delete(w.copyOps, conversation)
		}
		w.mu.Unlock()
		fence.RUnlock()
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
	pair, err := n.w.pairingRoot(ctx, a, conversation, true)
	if err != nil {
		return UploadState{}, err
	}
	defer pair.Close()
	ns.expireUploads()
	id, err := newUploadID()
	if err != nil {
		return UploadState{}, err
	}
	u, again, err := ns.uploads.begin(id, conversation, spec, ns.now())
	if err != nil {
		return UploadState{}, err
	}
	ns.uploads.stageMu.Lock()
	stage, closeStage, err := stageDir(pair, conversation, true)
	ns.uploads.stageMu.Unlock()
	if err != nil {
		if !again {
			ns.uploads.drop(id)
		}
		return UploadState{}, err
	}
	defer closeStage()
	if again {
		return n.resumeState(stage, u)
	}
	if err := createUpload(stage, u); err != nil {
		part, meta := uploadNames(u.id)
		_ = removeIfThere(stage, part)
		_ = removeIfThere(stage, meta)
		ns.uploads.drop(u.id)
		return UploadState{}, err
	}
	ns.uploads.ready(u)
	return UploadState{ID: u.id}, nil
}

func (n nodeFiles) resumeState(stage *os.Root, u *upload) (UploadState, error) {
	part, _ := uploadNames(u.id)
	f, err := openRegular(stage, part, os.O_RDONLY)
	if err != nil {
		n.w.node.discard(u)
		return UploadState{}, ErrUploadMissing
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return UploadState{}, err
	}
	return UploadState{ID: u.id, Offset: info.Size()}, nil
}

func createUpload(stage *os.Root, u *upload) error {
	part, meta := uploadNames(u.id)
	f, err := stage.OpenFile(part, writeNewFlags, 0o600)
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
	m, err := stage.OpenFile(meta, writeNewFlags, 0o600)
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
	pair, err := n.w.pairingRoot(ctx, a, conversation, false)
	if errors.Is(err, ErrFilesMissing) {
		return UploadProgress{}, ErrUploadMissing
	}
	if err != nil {
		return UploadProgress{}, err
	}
	defer pair.Close()
	u, err := ns.uploads.claim(conversation, id, ns.now())
	if err != nil {
		return UploadProgress{}, err
	}
	var touched time.Time
	defer func() { ns.uploads.release(u, touched) }()
	if rng.Total != u.spec.Size {
		return UploadProgress{}, badRequest{errors.New("the total is not the upload's size")}
	}
	stage, closeStage, err := stageDir(pair, conversation, false)
	if err != nil {
		return UploadProgress{}, n.lost(u, err)
	}
	defer closeStage()
	part, _ := uploadNames(id)
	f, err := openRegular(stage, part, os.O_WRONLY|os.O_APPEND)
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
	pair, err := n.w.pairingRoot(ctx, a, conversation, false)
	if errors.Is(err, ErrFilesMissing) {
		return FileState{}, ErrUploadMissing
	}
	if err != nil {
		return FileState{}, err
	}
	defer pair.Close()
	if done, ok := ns.uploads.finishedOf(conversation, id); ok {
		return n.repeatFinish(pair, id, done)
	}
	u, err := ns.uploads.claim(conversation, id, ns.now())
	if err != nil {
		return FileState{}, err
	}
	defer ns.uploads.release(u, time.Time{})
	stage, closeStage, err := stageDir(pair, conversation, false)
	if err != nil {
		return FileState{}, n.lost(u, err)
	}
	defer closeStage()
	part, _ := uploadNames(id)
	f, err := openRegular(stage, part, os.O_RDONLY)
	if err != nil {
		return FileState{}, n.lost(u, err)
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return FileState{}, err
	}
	if before.Size() != u.spec.Size {
		return FileState{}, &UploadOffsetError{Held: before.Size()}
	}
	h := sha256.New()
	if _, err := io.Copy(h, ctxReader{ctx, f}); err != nil {
		return FileState{}, err
	}
	if hex.EncodeToString(h.Sum(nil)) != u.spec.SHA256 {
		ns.discard(u)
		return FileState{}, ErrUploadHash
	}
	raceForTest("upload-hashed")
	state, info, err := publishUpload(pair, stage, f, before, a, u)
	if errors.Is(err, ErrUploadHash) {
		ns.discard(u)
	}
	if err != nil {
		return FileState{}, err
	}
	ns.uploads.remember(id, finishedUpload{conversation: conversation, state: state, info: info})
	ns.discard(u)
	return state, nil
}

func (n nodeFiles) repeatFinish(pair *os.Root, id string, done finishedUpload) (FileState, error) {
	current, err := pair.Lstat(convName(done.conversation) + "/files/" + done.state.Path)
	if err != nil || !os.SameFile(current, done.info) {
		n.w.node.uploads.forget(id)
		return FileState{}, ErrUploadMissing
	}
	return done.state, nil
}

func publishUpload(pair, stage *os.Root, f *os.File, before os.FileInfo, a cliowner.Account, u *upload) (FileState, os.FileInfo, error) {
	conv, err := descend(pair, convName(u.conversation), false, false)
	if err != nil {
		return FileState{}, nil, missing(err)
	}
	defer conv.Close()
	files, closeFiles, err := openCopy(conv, a.CopyKey, a.CopyAdopt)
	if err != nil {
		return FileState{}, nil, missing(err)
	}
	defer closeFiles()
	parent, closeParent, err := descendAll(files, splitDir(u.spec.Path), true, false)
	if err != nil {
		if errors.Is(err, errNotDirectory) {
			return FileState{}, nil, ErrFilesInvalid
		}
		return FileState{}, nil, err
	}
	defer closeParent()
	part, _ := uploadNames(u.id)
	name := convName(u.conversation)
	source := partialDir + "/" + name + "/" + part
	target := name + "/files/" + u.spec.Path
	if err := pair.Link(source, target); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return FileState{}, nil, ErrUploadExists
		}
		return FileState{}, nil, err
	}
	undo := func(cause error) (FileState, os.FileInfo, error) {
		_ = pair.Remove(target)
		return FileState{}, nil, cause
	}
	landed, err := parent.Lstat(pathBase(u.spec.Path))
	after, aerr := f.Stat()
	if err != nil || aerr != nil || !os.SameFile(landed, before) || !os.SameFile(after, before) {
		return undo(ErrUploadHash)
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return undo(ErrUploadHash)
	}
	if err := stage.Remove(part); err != nil {
		return undo(err)
	}
	past := time.Now().Add(-racyMargin)
	if err := pair.Chtimes(target, past, past); err != nil {
		return undo(err)
	}
	info, err := parent.Lstat(pathBase(u.spec.Path))
	if err != nil {
		return undo(err)
	}
	return FileState{Path: u.spec.Path, Size: u.spec.Size, SHA256: u.spec.SHA256, MTime: info.ModTime().UnixNano()}, info, nil
}

func pathBase(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}
