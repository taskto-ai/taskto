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

func readBoundedLine(br *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		part, err := br.ReadSlice('\n')
		if line = append(line, part...); len(line) > limit {
			return nil, errors.New("line too long")
		}
		if err == nil {
			return line, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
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
		br := bufio.NewReaderSize(r.Body, 64<<10)
		line, err := readBoundedLine(br, maxRemovalLine)
		var env putEnvelope
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if err != nil || dec.Decode(&env) != nil {
			refuse(rw, badRequest{errors.New("invalid body")})
			return
		}
		tarStream := io.LimitReader(br, env.Limits.Bytes+int64(env.Limits.Files+1)*2048+(1<<20))
		res, err := w.FilesPut(r.Context(), a, conversation, env.Limits, env.Remove, tarStream)
		if err != nil {
			refuse(rw, err)
			return
		}
		reply(rw, res)
	}))
	mux.HandleFunc("POST /files/{user}/{conversation}/collect", withFiles(func(rw http.ResponseWriter, r *http.Request, a cliowner.Account, conversation int64) {
		var req collectRequest
		if !decodeBodyLimit(rw, r, &req, maxManifest) {
			return
		}
		out := &streamWriter{rw: rw}
		if err := w.FilesCollect(r.Context(), a, conversation, req.Limits, req.Files, out); err != nil && !out.started {
			refuse(rw, err)
		}
	}))
	mux.HandleFunc("DELETE /files/{user}/{conversation}", withFiles(func(rw http.ResponseWriter, r *http.Request, a cliowner.Account, conversation int64) {
		removed, err := w.FilesRemove(r.Context(), a, conversation)
		if err != nil {
			refuse(rw, err)
			return
		}
		reply(rw, map[string]bool{"removed": removed})
	}))
}

func filesPath(a cliowner.Account, conversation int64, rest string) string {
	return "/files/" + strconv.FormatInt(a.User, 10) + "/" + strconv.FormatInt(conversation, 10) + rest
}

func (c *Remote) filesRequest(ctx context.Context, a cliowner.Account, method, path string, body io.Reader) (*http.Response, error) {
	if c.strict {
		return nil, ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, method, c.origin()+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	setAccountHeaders(req, a)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	if res.StatusCode >= 300 {
		defer res.Body.Close()
		return nil, remoteFailure(res)
	}
	return res, nil
}

func (c *Remote) FilesPut(ctx context.Context, a cliowner.Account, conversation int64, lim FileLimits, remove []string, tarStream io.Reader) (PutResult, error) {
	line, err := json.Marshal(putEnvelope{Limits: lim, Remove: remove})
	if err != nil {
		return PutResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, lim.timeout()+NodeCallTimeout)
	defer cancel()
	res, err := c.filesRequest(ctx, a, http.MethodPost, filesPath(a, conversation, "/put"), io.MultiReader(bytes.NewReader(append(line, '\n')), tarStream))
	if err != nil {
		return PutResult{}, err
	}
	defer res.Body.Close()
	var out PutResult
	err = json.NewDecoder(res.Body).Decode(&out)
	return out, err
}

func (c *Remote) FilesCollect(ctx context.Context, a cliowner.Account, conversation int64, lim FileLimits, manifest []FileState, out io.Writer) error {
	body, err := json.Marshal(collectRequest{Limits: lim, Files: manifest})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, lim.timeout()+NodeCallTimeout)
	defer cancel()
	res, err := c.filesRequest(ctx, a, http.MethodPost, filesPath(a, conversation, "/collect"), bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, err = io.Copy(out, res.Body)
	return err
}

func (c *Remote) FilesRemove(ctx context.Context, a cliowner.Account, conversation int64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, DefaultFileLimits().timeout()+NodeCallTimeout)
	defer cancel()
	res, err := c.filesRequest(ctx, a, http.MethodDelete, filesPath(a, conversation, ""), nil)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	var out struct {
		Removed bool `json:"removed"`
	}
	err = json.NewDecoder(res.Body).Decode(&out)
	return out.Removed, err
}
