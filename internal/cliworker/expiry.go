package cliworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

type Expiry struct {
	CopyKey string `json:"copy_key,omitempty"`
	Adopt   bool   `json:"adopt,omitempty"`
	CLI     CLI    `json:"cli,omitempty"`
	Slot    Slot   `json:"slot,omitempty"`
	Session string `json:"session,omitempty"`
}

var transcriptID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func (x Expiry) Valid() bool {
	if x.CopyKey != "" {
		return cliowner.IsIdentity(x.CopyKey) && x.CLI == "" && x.Slot == "" && x.Session == ""
	}
	return !x.Adopt && (x.CLI == Claude || x.CLI == Codex) && x.Slot.Valid() && transcriptID.MatchString(x.Session)
}

func (c *Remote) Expire(ctx context.Context, a cliowner.Account, conversation int64, x Expiry) error {
	data, err := json.Marshal(x)
	if err != nil {
		return err
	}
	res, err := c.filesRequest(ctx, a, http.MethodPost, filesPath(a, conversation, "/expire"), "application/json", bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var ack struct {
		Done bool `json:"done"`
	}
	if err := DecodeStrict(res.Body, NodeMaxSmallReply, &ack); err != nil || !ack.Done {
		return ErrBadReply
	}
	return nil
}

func (w *Worker) expireRequest(rw http.ResponseWriter, r *http.Request, a cliowner.Account, conversation int64) {
	var x Expiry
	if err := DecodeStrict(r.Body, 1024, &x); err != nil || !x.Valid() {
		writeNodeError(rw, http.StatusBadRequest, "invalid", "invalid cleanup")
		return
	}
	if err := w.Expire(r.Context(), a, conversation, x); err != nil {
		writeNodeError(rw, http.StatusConflict, "busy", "cleanup incomplete")
		return
	}
	reply(rw, map[string]bool{"done": true})
}

func (w *Worker) Expire(ctx context.Context, a cliowner.Account, conversation int64, x Expiry) error {
	if !a.Valid() || conversation <= 0 || !x.Valid() {
		return ErrFilesInvalid
	}
	if !w.censusMu.TryLock() {
		return ErrBusy
	}
	defer w.censusMu.Unlock()
	if w.node == nil {
		if err := w.deletionFence(a); err != nil {
			return err
		}
	} else {
		if x.Slot.Shared() {
			return ErrFilesInvalid
		}
		if err := w.nodeAccessContext(ctx, a); err != nil {
			return err
		}
	}
	record, ok, err := w.find(a.Identity)
	if err != nil || !ok {
		return err
	}
	if record.User != a.User || record.Adopting != 0 || record.Retired {
		return ErrUnknownAccount
	}
	acct, err := w.resolve(a, false)
	if err != nil {
		return err
	}
	ctx, release, err := w.admit(ctx, acct, x.CLI, x.Slot)
	if err != nil {
		return err
	}
	defer release()
	w.mu.Lock()
	if w.closed || w.revoked || w.copyOps[conversation] > 0 {
		w.mu.Unlock()
		return ErrBusy
	}
	w.expiring = conversation
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.expiring = 0
		w.mu.Unlock()
	}()
	if err := w.filesIdle(conversation); err != nil {
		return err
	}
	req := helperRequest{Op: "filesexpire", Conversation: conversation, Expiry: x}
	var out bytes.Buffer
	streams := helperStreams{stdin: bytes.NewReader(nil), stdout: &limitedWriter{w: &out, n: 256}, stderr: io.Discard, timeout: 20 * time.Second, waitDelay: filesWaitDelay}
	if ns := w.node; ns != nil {
		req.ExpiryDir = filepath.Join(ns.realWork, ns.pairing, "c"+strconv.FormatInt(conversation, 10))
		if x.CopyKey != "" {
			f, _, err := ns.open(conversation, false)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			defer f.Close()
			req.HeldDir = true
			streams.extra = []*os.File{f}
		}
	}
	if err := w.runHelperStream(ctx, acct, req, streams); err != nil {
		return err
	}
	if skipped, _ := strconv.Atoi(out.String()); x.CopyKey == "" && skipped > 0 {
		slog.Warn("cliworker: transcript cleanup left entries it could not prove were the conversation's", "skipped", skipped)
	}
	return nil
}
