package cliworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	UploadCallTimeout   = 2 * time.Minute
	UploadFinishTimeout = 15 * time.Minute
)

func uploadsPath(a cliowner.Account, conversation int64, rest string) string {
	return filesPath(a, conversation, "/uploads"+rest)
}

func (c *Remote) uploadCall(ctx context.Context, a cliowner.Account, method, path string, header http.Header, body io.Reader, size int64, timeout time.Duration, out any) error {
	if !c.strict {
		return ErrNotStrictRemote
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.origin()+path, body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	for k, v := range header {
		req.Header[k] = v
	}
	setAccountHeaders(req, a)
	if a.CopyKey != "" {
		req.Header.Set(copyKeyHeader, a.CopyKey)
	}
	if a.CopyAdopt {
		req.Header.Set(copyAdoptHeader, "1")
	}
	res, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, ErrRedirect) {
			return ErrRedirect
		}
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		return DecodeStrict(cutIsUnreachable{res.Body}, NodeMaxSmallReply, out)
	}
	return uploadFailure(res)
}

func uploadFailure(res *http.Response) error {
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return ErrRedirect
	}
	var refusal uploadRefusal
	if err := DecodeStrict(cutIsUnreachable{res.Body}, NodeMaxErrorReply, &refusal); err != nil {
		return err
	}
	sentinel, ok := remoteErrors[refusal.Code]
	if !ok {
		if res.StatusCode == http.StatusNotFound {
			return ErrNotFound
		}
		return fmt.Errorf("the computer answered with status %d", res.StatusCode)
	}
	if sentinelStatus(sentinel) != res.StatusCode {
		return fmt.Errorf("%w: an error code with the wrong status", ErrBadReply)
	}
	if !errors.Is(sentinel, ErrUploadOffset) {
		return sentinel
	}
	if refusal.Offset == nil || *refusal.Offset < 0 {
		return fmt.Errorf("%w: an offset refusal with no offset", ErrBadReply)
	}
	return &UploadOffsetError{Held: *refusal.Offset}
}

func (c *Remote) UploadStart(ctx context.Context, a cliowner.Account, conversation int64, spec UploadSpec) (UploadState, error) {
	body, err := json.Marshal(spec)
	if err != nil {
		return UploadState{}, err
	}
	var out UploadState
	header := http.Header{"Content-Type": {"application/json"}}
	if err := c.uploadCall(ctx, a, http.MethodPost, uploadsPath(a, conversation, ""), header, bytes.NewReader(body), int64(len(body)), UploadCallTimeout, &out); err != nil {
		return UploadState{}, err
	}
	if !ValidUploadID(out.ID) || out.Offset < 0 || out.Offset > spec.Size {
		return UploadState{}, fmt.Errorf("%w: an upload", ErrBadReply)
	}
	return out, nil
}

func (c *Remote) UploadAppend(ctx context.Context, a cliowner.Account, conversation int64, id string, offset, total int64, chunk []byte) (int64, error) {
	if !ValidUploadID(id) || len(chunk) == 0 || len(chunk) > UploadChunk || offset < 0 || offset+int64(len(chunk)) > total {
		return 0, badRequest{errors.New("invalid chunk")}
	}
	rng := ContentRange{Start: offset, End: offset + int64(len(chunk)) - 1, Total: total}
	header := http.Header{
		"Content-Type":  {"application/octet-stream"},
		"Content-Range": {rng.String()},
	}
	var out UploadProgress
	if err := c.uploadCall(ctx, a, http.MethodPut, uploadsPath(a, conversation, "/"+url.PathEscape(id)), header, bytes.NewReader(chunk), int64(len(chunk)), UploadCallTimeout, &out); err != nil {
		return 0, err
	}
	if out.Offset < offset || out.Offset > rng.End+1 {
		return 0, fmt.Errorf("%w: an upload's offset", ErrBadReply)
	}
	return out.Offset, nil
}

func (c *Remote) UploadFinish(ctx context.Context, a cliowner.Account, conversation int64, id string) (FileState, error) {
	if !ValidUploadID(id) {
		return FileState{}, badRequest{errors.New("invalid upload")}
	}
	var out FileState
	if err := c.uploadCall(ctx, a, http.MethodPost, uploadsPath(a, conversation, "/"+url.PathEscape(id)+"/finish"), nil, nil, 0, UploadFinishTimeout, &out); err != nil {
		return FileState{}, err
	}
	if checkFilePath(out.Path) != nil || out.Size < 0 || !validSHA256(out.SHA256) {
		return FileState{}, fmt.Errorf("%w: a finished upload", ErrBadReply)
	}
	return out, nil
}
