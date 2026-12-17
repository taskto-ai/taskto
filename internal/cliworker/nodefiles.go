package cliworker

import (
	"context"
	"errors"
	"io"
	"os"

	"taskto.ai/taskto/internal/cliowner"
)

func (w *Worker) filesIdle(conversation int64) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, t := range w.turns {
		if t.spec.Conversation == conversation && (!t.Over() || w.groupHeld(t)) {
			return ErrBusy
		}
	}
	return nil
}

func (w *Worker) nodeHeld(ctx context.Context, a cliowner.Account, conversation int64, bind bool) (*os.File, error) {
	f, _, err := w.nodeHeldAt(ctx, a, conversation, bind)
	return f, err
}

func (w *Worker) nodeHeldAt(ctx context.Context, a cliowner.Account, conversation int64, bind bool) (*os.File, string, error) {
	ns := w.node
	if ns == nil {
		return nil, "", ErrNotNode
	}
	if conversation <= 0 || !a.Valid() {
		return nil, "", badRequest{errors.New("invalid account or conversation")}
	}
	if err := ns.mu.LockContext(ctx); err != nil {
		return nil, "", err
	}
	defer ns.mu.Unlock()
	err := ns.access(a)
	if errors.Is(err, errUnbound) {
		if !bind {
			return nil, "", ErrFilesMissing
		}
		err = ns.bind(a)
	}
	if err != nil {
		return nil, "", err
	}
	if err := w.filesIdle(conversation); err != nil {
		return nil, "", err
	}
	return ns.openConversation(conversation)
}

type nodeFiles struct{ w *Worker }

func (n nodeFiles) FilesPut(ctx context.Context, a cliowner.Account, conversation int64, lim FileLimits, remove []string, tarStream io.Reader) (PutResult, error) {
	held, err := n.w.nodeHeld(ctx, a, conversation, true)
	if err != nil {
		return PutResult{}, err
	}
	defer held.Close()
	return n.w.putFiles(ctx, a, conversation, lim, remove, tarStream, held)
}

func (n nodeFiles) FilesCollect(ctx context.Context, a cliowner.Account, conversation int64, lim FileLimits, manifest []FileState, out io.Writer) error {
	held, err := n.w.nodeHeld(ctx, a, conversation, false)
	if err != nil {
		return err
	}
	defer held.Close()
	return n.w.collectFiles(ctx, a, conversation, lim, manifest, out, held)
}

func (n nodeFiles) FilesRemove(ctx context.Context, a cliowner.Account, conversation int64) (bool, error) {
	fence := n.w.node.uploads.fence(conversation)
	fence.Lock()
	defer fence.Unlock()
	held, err := n.w.nodeHeld(ctx, a, conversation, false)
	if errors.Is(err, ErrFilesMissing) {
		n.w.node.dropConversationUploads(conversation)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer held.Close()
	removed, err := n.w.removeFiles(ctx, a, conversation, held)
	if err == nil {
		n.w.node.dropConversationUploads(conversation)
	}
	return removed, err
}
