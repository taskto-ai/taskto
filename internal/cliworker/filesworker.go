package cliworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const filesWaitDelay = 5 * time.Second

var filesStderr = regexp.MustCompile(`cli-helper: (files_[a-z]+): ([^\n]*)`)

func (w *Worker) runFiles(ctx context.Context, a cliowner.Account, conversation int64, op string, lim FileLimits, stdin io.Reader, stdout io.Writer, held *os.File) error {
	if conversation <= 0 {
		return badRequest{errors.New("invalid conversation")}
	}
	if err := lim.check(); err != nil {
		return badRequest{err}
	}
	if a.CopyIdle {
		if err := w.filesIdle(conversation); err != nil {
			return err
		}
	}
	acct, err := w.resolve(a, op != "filesremove")
	if err != nil {
		return err
	}
	ctx, release, err := w.admit(ctx, acct, "", "")
	if err != nil {
		return err
	}
	defer release()
	w.mu.Lock()
	if w.expiring == conversation {
		w.mu.Unlock()
		return ErrBusy
	}
	if w.copyOps == nil {
		w.copyOps = map[int64]int{}
	}
	w.copyOps[conversation]++
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.copyOps[conversation]--
		if w.copyOps[conversation] == 0 {
			delete(w.copyOps, conversation)
		}
		w.mu.Unlock()
	}()
	if stdin == nil {
		stdin = bytes.NewReader(nil)
	}
	var stderr bytes.Buffer
	var extra []*os.File
	if held != nil {
		extra = []*os.File{held}
	}
	err = w.runHelperStream(ctx, acct, helperRequest{Op: op, Expiry: Expiry{CopyKey: a.CopyKey, Adopt: a.CopyAdopt && a.CopyKey != ""}, Conversation: conversation, FileLimits: &lim, HeldDir: held != nil}, helperStreams{
		extra:     extra,
		stdin:     stdin,
		stdout:    stdout,
		stderr:    &limitedWriter{w: &stderr, n: 4 << 10},
		timeout:   lim.timeout(),
		waitDelay: filesWaitDelay,
	})
	return filesFailure(err, stderr.Bytes())
}

func filesFailure(err error, stderr []byte) error {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.DeadlineExceeded):
		return ErrFilesTimeout
	case errors.As(err, &exit):
		if m := filesStderr.FindSubmatch(stderr); m != nil {
			if sentinel, ok := filesCodes[string(m[1])]; ok {
				return fmt.Errorf("%w: %s", sentinel, m[2])
			}
		}
	}
	return err
}

func (w *Worker) FilesPut(ctx context.Context, a cliowner.Account, conversation int64, lim FileLimits, remove []string, tarStream io.Reader) (PutResult, error) {
	return w.putFiles(ctx, a, conversation, lim, remove, tarStream, nil)
}

func (w *Worker) putFiles(ctx context.Context, a cliowner.Account, conversation int64, lim FileLimits, remove []string, tarStream io.Reader, held *os.File) (PutResult, error) {
	line, err := json.Marshal(map[string][]string{"remove": remove})
	if err != nil {
		return PutResult{}, err
	}
	var out bytes.Buffer
	stdin := io.MultiReader(bytes.NewReader(append(line, '\n')), tarStream)
	if err := w.runFiles(ctx, a, conversation, "filesput", lim, stdin, &limitedWriter{w: &out, n: maxManifest}, held); err != nil {
		return PutResult{}, err
	}
	var res PutResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		return PutResult{}, errors.New("invalid working folder output")
	}
	return res, nil
}

func (w *Worker) FilesCollect(ctx context.Context, a cliowner.Account, conversation int64, lim FileLimits, manifest []FileState, out io.Writer) error {
	return w.collectFiles(ctx, a, conversation, lim, manifest, out, nil)
}

func (w *Worker) collectFiles(ctx context.Context, a cliowner.Account, conversation int64, lim FileLimits, manifest []FileState, out io.Writer, held *os.File) error {
	body, err := json.Marshal(map[string][]FileState{"files": manifest})
	if err != nil {
		return err
	}
	return w.runFiles(ctx, a, conversation, "filescollect", lim, bytes.NewReader(body), out, held)
}

func (w *Worker) FilesRemove(ctx context.Context, a cliowner.Account, conversation int64) (bool, error) {
	return w.removeFiles(ctx, a, conversation, nil)
}

func (w *Worker) removeFiles(ctx context.Context, a cliowner.Account, conversation int64, held *os.File) (bool, error) {
	err := w.runFiles(ctx, a, conversation, "filesremove", DefaultFileLimits(), nil, io.Discard, held)
	if errors.Is(err, ErrUnknownAccount) || errors.Is(err, ErrFilesMissing) {
		return false, nil
	}
	return err == nil, err
}
