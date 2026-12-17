package nodefolders

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

const (
	callTimeout     = 45 * time.Second
	transferTimeout = 2 * time.Minute
	finishTimeout   = 15 * time.Minute
	commitTimeout   = 5 * time.Minute
	listReplyLimit  = 1 << 20
	errorReplyLimit = 16 << 10
	uploadTries     = 4
	nodeHost        = "http://node"
)

var (
	ErrOffline   = errors.New("the computer did not answer")
	ErrBadNode   = errors.New("the computer's answer was not valid")
	ErrWithdrawn = errors.New("the folder is not shared with the agent any more")
)

type Client struct {
	http *http.Client
	user int64
	gate CommitGate
}

type CommitGate func(ctx context.Context, send func() error) error

func (c *Client) WithCommitGate(gate CommitGate) *Client {
	next := *c
	next.gate = gate
	return &next
}

func NewClient(client *http.Client, user int64) *Client {
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{http: &c, user: user}
}

func (c *Client) base(folder string) string {
	path := nodeHost + "/folders/users/" + strconv.FormatInt(c.user, 10)
	if folder != "" {
		path += "/" + url.PathEscape(folder)
	}
	return path
}

func (c *Client) send(ctx context.Context, method, target string, header http.Header, body io.Reader, size int64, timeout time.Duration) (*http.Response, context.CancelFunc, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	req.ContentLength = size
	for k, v := range header {
		req.Header[k] = v
	}
	res, err := c.http.Do(req)
	if err != nil {
		cancel()
		return nil, nil, fmt.Errorf("%w: %w", ErrOffline, err)
	}
	return res, cancel, nil
}

func decodeBody(body io.Reader, limit int64, out any) error {
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrOffline, err)
	}
	if err := cliworker.DecodeStrict(bytes.NewReader(data), limit, out); err != nil {
		return fmt.Errorf("%w: %w", ErrBadNode, err)
	}
	return nil
}

func failure(res *http.Response) error {
	var reply Reply
	if err := decodeBody(res.Body, errorReplyLimit, &reply); err != nil {
		if errors.Is(err, ErrOffline) {
			return err
		}
		return ErrBadNode
	}
	for _, c := range codes {
		if c.code != reply.Code {
			continue
		}
		if c.status != res.StatusCode {
			return ErrBadNode
		}
		if !errors.Is(c.err, ErrUploadOffset) {
			return c.err
		}
		if reply.Offset == nil || *reply.Offset < 0 {
			return ErrBadNode
		}
		return &OffsetError{Held: *reply.Offset}
	}
	return ErrBadNode
}

func (c *Client) json(ctx context.Context, method, target string, in, out any, timeout time.Duration, limit int64) error {
	return c.jsonWith(ctx, method, target, nil, in, out, timeout, limit)
}

func (c *Client) jsonWith(ctx context.Context, method, target string, extra http.Header, in, out any, timeout time.Duration, limit int64) error {
	var body io.Reader
	var size int64
	header := http.Header{}
	for k, v := range extra {
		header[k] = v
	}
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, size = bytes.NewReader(data), int64(len(data))
		header.Set("Content-Type", "application/json")
	}
	res, cancel, err := c.send(ctx, method, target, header, body, size, timeout)
	if err != nil {
		return err
	}
	defer cancel()
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return failure(res)
	}
	return decodeBody(res.Body, limit, out)
}

func (c *Client) Folders(ctx context.Context) ([]Info, error) {
	var out Folders
	if err := c.json(ctx, http.MethodGet, c.base(""), nil, &out, callTimeout, cliworker.NodeMaxSmallReply); err != nil {
		return nil, err
	}
	if len(out.Folders) > MaxFolders {
		return nil, ErrBadNode
	}
	seen := map[string]bool{}
	for _, f := range out.Folders {
		if !ValidID(f.ID) || ValidLabel(f.Label) != nil || seen[f.ID] {
			return nil, ErrBadNode
		}
		seen[f.ID] = true
	}
	return out.Folders, nil
}

func (c *Client) List(ctx context.Context, folder, path string) (Listing, error) {
	var out Listing
	if err := c.json(ctx, http.MethodPost, c.base(folder)+"/list", ListRequest{Path: path}, &out, callTimeout, listReplyLimit); err != nil {
		return Listing{}, err
	}
	if len(out.Entries) > MaxEntries {
		return Listing{}, ErrBadNode
	}
	for _, e := range out.Entries {
		if e.Name == "" || e.Size < 0 || (e.Kind != KindFile && e.Kind != KindDir && e.Kind != KindLink) {
			return Listing{}, ErrBadNode
		}
	}
	return out, nil
}

type Part struct {
	Data []byte
	Size int64
}

func (c *Client) Read(ctx context.Context, folder, path string, offset, length int64) (Part, error) {
	if offset < 0 || length < 1 || length > ReadChunk {
		return Part{}, ErrInvalid
	}
	data, err := json.Marshal(ReadRequest{Path: path, Offset: offset, Length: length})
	if err != nil {
		return Part{}, err
	}
	header := http.Header{"Content-Type": {"application/json"}}
	res, cancel, err := c.send(ctx, http.MethodPost, c.base(folder)+"/read", header, bytes.NewReader(data), int64(len(data)), transferTimeout)
	if err != nil {
		return Part{}, err
	}
	defer cancel()
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return Part{}, failure(res)
	}
	size, err := strconv.ParseInt(res.Header.Get(SizeHeader), 10, 64)
	sum := res.Header.Get(SHA256Header)
	if err != nil || size < 0 || offset > size || !ValidSHA256(sum) || len(res.Header.Values(SizeHeader)) != 1 || len(res.Header.Values(SHA256Header)) != 1 {
		return Part{}, ErrBadNode
	}
	want := min(length, size-offset)
	body, err := io.ReadAll(io.LimitReader(res.Body, want+1))
	if err != nil {
		return Part{}, fmt.Errorf("%w: %w", ErrOffline, err)
	}
	got := sha256.Sum256(body)
	if int64(len(body)) != want || hex.EncodeToString(got[:]) != sum {
		return Part{}, ErrBadNode
	}
	return Part{Data: body, Size: size}, nil
}

type Download struct {
	Size   int64
	SHA256 string
}

func (c *Client) Download(ctx context.Context, folder, path string, to io.Writer) (Download, error) {
	h := sha256.New()
	var offset, size int64
	for first := true; first || offset < size; first = false {
		part, err := c.Read(ctx, folder, path, offset, ReadChunk)
		if err != nil {
			return Download{}, err
		}
		if !first && part.Size != size {
			return Download{}, ErrChanged
		}
		size = part.Size
		if len(part.Data) == 0 && offset < size {
			return Download{}, ErrChanged
		}
		if _, err := to.Write(part.Data); err != nil {
			return Download{}, err
		}
		_, _ = h.Write(part.Data)
		offset += int64(len(part.Data))
	}
	return Download{Size: size, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

func (c *Client) uploadStart(ctx context.Context, folder string, spec UploadSpec) (UploadState, error) {
	var out UploadState
	if err := c.json(ctx, http.MethodPost, c.base(folder)+"/uploads", spec, &out, callTimeout, cliworker.NodeMaxSmallReply); err != nil {
		return UploadState{}, err
	}
	if !cliworker.ValidUploadID(out.ID) || out.Offset < 0 || out.Offset > spec.Size {
		return UploadState{}, ErrBadNode
	}
	return out, nil
}

func (c *Client) uploadAppend(ctx context.Context, folder, id string, offset, total int64, chunk []byte) (int64, error) {
	rng := cliworker.ContentRange{Start: offset, End: offset + int64(len(chunk)) - 1, Total: total}
	header := http.Header{"Content-Type": {"application/octet-stream"}, "Content-Range": {rng.String()}}
	res, cancel, err := c.send(ctx, http.MethodPut, c.base(folder)+"/uploads/"+url.PathEscape(id), header, bytes.NewReader(chunk), int64(len(chunk)), transferTimeout)
	if err != nil {
		return 0, err
	}
	defer cancel()
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return 0, failure(res)
	}
	var out UploadProgress
	if err := decodeBody(res.Body, cliworker.NodeMaxSmallReply, &out); err != nil {
		return 0, err
	}
	if out.Offset != rng.End+1 {
		return 0, ErrBadNode
	}
	return out.Offset, nil
}

func newAttempt() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (c *Client) uploadAbort(ctx context.Context, folder, id, attempt string) {
	ctx = context.WithoutCancel(ctx)
	header := http.Header{AttemptHeader: {attempt}}
	var out struct{}
	_ = c.jsonWith(ctx, http.MethodPost, c.base(folder)+"/uploads/"+url.PathEscape(id)+"/abort", header, nil, &out, callTimeout, cliworker.NodeMaxSmallReply)
}

func (c *Client) uploadStep(ctx context.Context, folder, id, step, attempt string, spec UploadSpec) (FileState, error) {
	var out FileState
	header := http.Header{}
	if attempt != "" {
		header.Set(AttemptHeader, attempt)
	}
	timeout := finishTimeout
	if step == "commit" {
		timeout = commitTimeout
	}
	if err := c.jsonWith(ctx, http.MethodPost, c.base(folder)+"/uploads/"+url.PathEscape(id)+"/"+step, header, nil, &out, timeout, cliworker.NodeMaxSmallReply); err != nil {
		return FileState{}, err
	}
	if out.Path != spec.Path || out.Size != spec.Size || out.SHA256 != spec.SHA256 {
		return FileState{}, ErrBadNode
	}
	return out, nil
}

func retryable(err error) bool { return errors.Is(err, ErrOffline) && !errors.Is(err, ErrWithdrawn) }

func Digest(data io.ReaderAt, size int64) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(data, 0, size)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (c *Client) Upload(ctx context.Context, folder, path string, overwrite bool, data io.ReaderAt, size int64) (FileState, error) {
	sum, err := Digest(data, size)
	if err != nil {
		return FileState{}, err
	}
	spec := UploadSpec{Path: path, Size: size, SHA256: sum, Overwrite: overwrite}
	var failed error
	for range uploadTries {
		state, err := c.uploadOnce(ctx, folder, spec, data)
		if err == nil {
			return state, nil
		}
		failed = err
		var held *OffsetError
		if !retryable(err) && !errors.As(err, &held) {
			return FileState{}, err
		}
		if ctx.Err() != nil {
			return FileState{}, ctx.Err()
		}
	}
	return FileState{}, failed
}

func (c *Client) uploadOnce(ctx context.Context, folder string, spec UploadSpec, data io.ReaderAt) (FileState, error) {
	state, err := c.uploadStart(ctx, folder, spec)
	if err != nil {
		return FileState{}, err
	}
	for offset := state.Offset; offset < spec.Size; {
		chunk := make([]byte, min(int64(cliworker.UploadChunk), spec.Size-offset))
		if _, err := data.ReadAt(chunk, offset); err != nil && !errors.Is(err, io.EOF) {
			return FileState{}, err
		}
		if offset, err = c.uploadAppend(ctx, folder, state.ID, offset, spec.Size, chunk); err != nil {
			return FileState{}, err
		}
	}
	if _, err := c.uploadStep(ctx, folder, state.ID, "finish", "", spec); err != nil {
		return FileState{}, err
	}
	attempt, err := newAttempt()
	if err != nil {
		return FileState{}, err
	}
	var placed FileState
	commit := func() (err error) {
		placed, err = c.uploadStep(ctx, folder, state.ID, "commit", attempt, spec)
		if errors.Is(err, ErrOffline) {
			c.uploadAbort(ctx, folder, state.ID, attempt)
		}
		return err
	}
	if c.gate == nil {
		return placed, commit()
	}
	err = c.gate(ctx, commit)
	return placed, err
}
