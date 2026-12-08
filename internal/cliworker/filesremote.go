package cliworker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/cliowner"
)

type putEnvelope struct {
	Limits FileLimits `json:"limits"`
	Remove []string   `json:"remove"`
}

type collectRequest struct {
	Limits FileLimits  `json:"limits"`
	Files  []FileState `json:"files"`
}

type streamWriter struct {
	rw      http.ResponseWriter
	started bool
}

func (s *streamWriter) Write(p []byte) (int, error) {
	if !s.started {
		s.started = true
		s.rw.Header().Set("Content-Type", "application/x-tar")
	}
	return s.rw.Write(p)
}

type filesBackend interface {
	FilesPut(ctx context.Context, a cliowner.Account, conversation int64, lim FileLimits, remove []string, tarStream io.Reader) (PutResult, error)
	FilesCollect(ctx context.Context, a cliowner.Account, conversation int64, lim FileLimits, manifest []FileState, out io.Writer) error
	FilesRemove(ctx context.Context, a cliowner.Account, conversation int64) (bool, error)
}

type refusal func(rw http.ResponseWriter, err error)

func servePut(rw http.ResponseWriter, r *http.Request, b filesBackend, a cliowner.Account, conversation int64, fail refusal) {
	br := bufio.NewReaderSize(r.Body, maxRemovalLine)
	line, err := br.ReadSlice('\n')
	var env putEnvelope
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err != nil || dec.Decode(&env) != nil {
		fail(rw, badRequest{errors.New("invalid body")})
		return
	}
	tarStream := io.LimitReader(br, env.Limits.Bytes+int64(env.Limits.Files+1)*2048+(1<<20))
	res, err := b.FilesPut(r.Context(), a, conversation, env.Limits, env.Remove, tarStream)
	if err != nil {
		fail(rw, err)
		return
	}
	reply(rw, res)
}

func serveCollect(rw http.ResponseWriter, r *http.Request, b filesBackend, a cliowner.Account, conversation int64, fail refusal) {
	var req collectRequest
	if !decodeBodyLimit(rw, r, &req, maxManifest) {
		return
	}
	out := &streamWriter{rw: rw}
	if err := b.FilesCollect(r.Context(), a, conversation, req.Limits, req.Files, out); err != nil && !out.started {
		fail(rw, err)
	}
}

func serveRemove(rw http.ResponseWriter, r *http.Request, b filesBackend, a cliowner.Account, conversation int64, fail refusal) {
	removed, err := b.FilesRemove(r.Context(), a, conversation)
	if err != nil {
		fail(rw, err)
		return
	}
	reply(rw, map[string]bool{"removed": removed})
}

func (w *Worker) mountFiles(mux *http.ServeMux) {
	withFiles := func(h func(rw http.ResponseWriter, r *http.Request, a cliowner.Account, conversation int64)) http.HandlerFunc {
		return func(rw http.ResponseWriter, r *http.Request) {
			user, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
			conversation, cerr := strconv.ParseInt(r.PathValue("conversation"), 10, 64)
			a := accountOf(r, user)
			if err != nil || cerr != nil || conversation <= 0 || !a.Valid() {
				refuse(rw, badRequest{errors.New("invalid account or conversation")})
				return
			}
			h(rw, r, a, conversation)
		}
	}
	mux.HandleFunc("POST /files/{user}/{conversation}/put", withFiles(func(rw http.ResponseWriter, r *http.Request, a cliowner.Account, conversation int64) {
		servePut(rw, r, w, a, conversation, refuse)
	}))
	mux.HandleFunc("POST /files/{user}/{conversation}/collect", withFiles(func(rw http.ResponseWriter, r *http.Request, a cliowner.Account, conversation int64) {
		serveCollect(rw, r, w, a, conversation, refuse)
	}))
	mux.HandleFunc("DELETE /files/{user}/{conversation}", withFiles(func(rw http.ResponseWriter, r *http.Request, a cliowner.Account, conversation int64) {
		serveRemove(rw, r, w, a, conversation, refuse)
	}))
}

func filesPath(a cliowner.Account, conversation int64, rest string) string {
	return "/files/" + strconv.FormatInt(a.User, 10) + "/" + strconv.FormatInt(conversation, 10) + rest
}

func (c *Remote) filesRequest(ctx context.Context, a cliowner.Account, method, path, contentType string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.origin()+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	setAccountHeaders(req, a)
	res, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, ErrRedirect) {
			return nil, ErrRedirect
		}
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	if c.strict {
		if res.StatusCode != http.StatusOK {
			defer res.Body.Close()
			if err := c.strictReply(res, statusLimit(http.StatusOK), nil); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("%w: status %d", ErrBadReply, res.StatusCode)
		}
		return res, nil
	}
	if res.StatusCode >= 300 {
		defer res.Body.Close()
		return nil, remoteFailure(res)
	}
	return res, nil
}

func (c *Remote) filesReply(res *http.Response, limit int64, out any) error {
	if !c.strict {
		return json.NewDecoder(res.Body).Decode(out)
	}
	return DecodeStrict(cutIsUnreachable{res.Body}, limit, out)
}

func (r PutResult) check(lim FileLimits) error {
	if len(r.Written) > lim.Files {
		return fmt.Errorf("%w: more files than were sent", ErrBadReply)
	}
	seen := map[string]bool{}
	var total int64
	for _, f := range r.Written {
		if err := checkFilePath(f.Path); err != nil || seen[f.Path] || f.Size < 0 || f.Size > lim.File || !validSHA256(f.SHA256) {
			return fmt.Errorf("%w: a written file", ErrBadReply)
		}
		seen[f.Path] = true
		if total += f.Size; total > lim.Bytes {
			return fmt.Errorf("%w: more bytes than were sent", ErrBadReply)
		}
	}
	return nil
}

func validSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func (c *Remote) FilesPut(ctx context.Context, a cliowner.Account, conversation int64, lim FileLimits, remove []string, tarStream io.Reader) (PutResult, error) {
	line, err := json.Marshal(putEnvelope{Limits: lim, Remove: remove})
	if err != nil {
		return PutResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, lim.timeout()+NodeCallTimeout)
	defer cancel()
	res, err := c.filesRequest(ctx, a, http.MethodPost, filesPath(a, conversation, "/put"), "application/octet-stream", io.MultiReader(bytes.NewReader(append(line, '\n')), tarStream))
	if err != nil {
		return PutResult{}, err
	}
	defer res.Body.Close()
	var out PutResult
	if err := c.filesReply(res, maxManifest, &out); err != nil {
		return PutResult{}, err
	}
	if c.strict {
		if err := out.check(lim); err != nil {
			return PutResult{}, err
		}
	}
	return out, nil
}

func (c *Remote) FilesCollect(ctx context.Context, a cliowner.Account, conversation int64, lim FileLimits, manifest []FileState, out io.Writer) error {
	body, err := json.Marshal(collectRequest{Limits: lim, Files: manifest})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, lim.timeout()+NodeCallTimeout)
	defer cancel()
	res, err := c.filesRequest(ctx, a, http.MethodPost, filesPath(a, conversation, "/collect"), "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if !c.strict {
		_, err = io.Copy(out, res.Body)
		return err
	}
	budget := lim.Bytes + int64(lim.Files+1)*2048 + maxManifest + 1<<20
	n, err := io.Copy(out, io.LimitReader(cutIsUnreachable{res.Body}, budget+1))
	if err == nil && n > budget {
		err = ErrFilesLimit
	}
	return err
}

func (c *Remote) FilesRemove(ctx context.Context, a cliowner.Account, conversation int64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, DefaultFileLimits().timeout()+NodeCallTimeout)
	defer cancel()
	res, err := c.filesRequest(ctx, a, http.MethodDelete, filesPath(a, conversation, ""), "application/json", nil)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	var out struct {
		Removed bool `json:"removed"`
	}
	err = c.filesReply(res, NodeMaxSmallReply, &out)
	return out.Removed, err
}
