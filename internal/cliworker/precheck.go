package cliworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	PrecheckMaxCommand = 1000
	PrecheckMaxOutput  = 8 << 10
	PrecheckTimeout    = 30 * time.Second

	precheckBackstop  = 10 * time.Second
	precheckWaitDelay = 2 * time.Second
	precheckReplyMax  = 64 << 10
	precheckBodyMax   = 8 << 10
)

var (
	ErrPrecheckUnsupported = errors.New("the pre-check can't run on this worker")
	errPrecheckCommand     = errors.New("the pre-check command is empty, too long or has control characters")
)

type PrecheckResult struct {
	Exit      int    `json:"exit"`
	Output    string `json:"output"`
	Truncated bool   `json:"truncated"`
	TimedOut  bool   `json:"timed_out"`
}

type precheckRequest struct {
	Command string `json:"command"`
}

func CheckPrecheckCommand(command string) error {
	if strings.TrimSpace(command) == "" || len(command) > PrecheckMaxCommand || !utf8.ValidString(command) {
		return errPrecheckCommand
	}
	for _, r := range command {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return errPrecheckCommand
		}
	}
	return nil
}

func (r PrecheckResult) bounded() PrecheckResult {
	if len(r.Output) > PrecheckMaxOutput {
		r.Output = strings.ToValidUTF8(r.Output[:PrecheckMaxOutput], "")
		r.Truncated = true
	}
	return r
}

func (w *Worker) Precheck(ctx context.Context, a cliowner.Account, command string) (PrecheckResult, error) {
	if err := CheckPrecheckCommand(command); err != nil {
		return PrecheckResult{}, badRequest{err}
	}
	if !w.isolated() {
		return PrecheckResult{}, ErrPrecheckUnsupported
	}
	acct, err := w.resolve(a, true)
	if err != nil {
		return PrecheckResult{}, err
	}
	runCtx, release, err := w.admit(ctx, acct, "", "")
	if err != nil {
		return PrecheckResult{}, err
	}
	defer release()
	var out, stderr bytes.Buffer
	err = w.runHelperStream(runCtx, acct, helperRequest{Op: "precheck", Command: command}, helperStreams{
		stdin:     bytes.NewReader(nil),
		stdout:    &limitedWriter{w: &out, n: precheckReplyMax},
		stderr:    &limitedWriter{w: &stderr, n: 4 << 10},
		timeout:   PrecheckTimeout + precheckBackstop,
		waitDelay: precheckWaitDelay,
	})
	if ctx.Err() != nil {
		return PrecheckResult{}, ctx.Err()
	}
	var res PrecheckResult
	if jsonErr := json.Unmarshal(out.Bytes(), &res); jsonErr != nil {
		if err != nil {
			return PrecheckResult{}, fmt.Errorf("the pre-check helper failed: %w", err)
		}
		return PrecheckResult{}, errors.New("the pre-check helper gave an invalid result")
	}
	if err != nil && !res.TimedOut {
		return PrecheckResult{}, fmt.Errorf("the pre-check helper failed: %w", err)
	}
	return res.bounded(), nil
}

func (w *Worker) isolated() bool {
	return w.cfg.Node == nil && (w.cfg.Isolation != nil || w.cfg.precheckLocal)
}

func (w *Worker) mountPrecheck(mux *http.ServeMux) {
	mux.HandleFunc("POST /precheck/{user}", func(rw http.ResponseWriter, r *http.Request) {
		user, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
		a := accountOf(r, user)
		if err != nil || !a.Valid() {
			refuse(rw, badRequest{errors.New("invalid account")})
			return
		}
		var req precheckRequest
		if !decodeBodyLimit(rw, r, &req, precheckBodyMax) {
			return
		}
		res, err := w.Precheck(r.Context(), a, req.Command)
		if err != nil {
			refuse(rw, err)
			return
		}
		reply(rw, res)
	})
}

func (c *Remote) Precheck(ctx context.Context, a cliowner.Account, command string) (PrecheckResult, error) {
	if c.strict {
		return PrecheckResult{}, ErrPrecheckUnsupported
	}
	body, err := json.Marshal(precheckRequest{Command: command})
	if err != nil {
		return PrecheckResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, PrecheckTimeout+precheckBackstop+NodeCallTimeout)
	defer cancel()
	res, err := c.filesRequest(ctx, a, http.MethodPost, "/precheck/"+strconv.FormatInt(a.User, 10), "application/json", bytes.NewReader(body))
	if err != nil {
		return PrecheckResult{}, err
	}
	defer res.Body.Close()
	var out PrecheckResult
	if err := json.NewDecoder(io.LimitReader(res.Body, precheckReplyMax)).Decode(&out); err != nil {
		return PrecheckResult{}, fmt.Errorf("%w: the pre-check's reply", ErrBadReply)
	}
	return out.bounded(), nil
}
