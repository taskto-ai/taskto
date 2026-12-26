package nodefolders

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodeactivity"
)

const (
	IdentityHeader = "X-Taskto-Identity"
	SizeHeader     = "X-Taskto-Size"
	SHA256Header   = "X-Taskto-Sha256"
	AttemptHeader  = "X-Taskto-Commit-Attempt"
	bodyLimit      = 16 << 10
)

type Reply struct {
	Error  string `json:"error"`
	Code   string `json:"code"`
	Offset *int64 `json:"offset,omitempty"`
}

type Folders struct {
	Folders []Info `json:"folders"`
}

type ListRequest struct {
	Path string `json:"path"`
}

type ReadRequest struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset"`
	Length int64  `json:"length"`
}

var codes = []struct {
	err    error
	code   string
	status int
}{
	{ErrFolderGone, "folder_gone", http.StatusNotFound},
	{ErrNotFound, "not_found", http.StatusNotFound},
	{ErrUploadMissing, "upload_missing", http.StatusNotFound},
	{ErrOutside, "outside", http.StatusForbidden},
	{ErrReadOnly, "read_only", http.StatusForbidden},
	{ErrDenied, "denied", http.StatusForbidden},
	{ErrStagingForeign, "staging_foreign", http.StatusConflict},
	{ErrExists, "exists", http.StatusConflict},
	{ErrNotFile, "not_file", http.StatusConflict},
	{ErrNotDir, "not_dir", http.StatusConflict},
	{ErrChanged, "changed", http.StatusConflict},
	{ErrUploadOffset, "upload_offset", http.StatusConflict},
	{ErrUploadHash, "upload_hash", http.StatusUnprocessableEntity},
	{ErrTooLarge, "too_large", http.StatusRequestEntityTooLarge},
	{ErrBusy, "busy", http.StatusInsufficientStorage},
	{ErrPaused, "paused", http.StatusConflict},
	{ErrUnsafeAccount, "unsafe_account", http.StatusConflict},
	{ErrInvalid, "invalid", http.StatusBadRequest},
	{ErrFailed, "failed", http.StatusInternalServerError},
}

func refuse(w http.ResponseWriter, cause error) {
	err := refusal(cause)
	if errors.Is(err, ErrFailed) && !errors.Is(cause, ErrFailed) {
		slog.Error("nodefolders: a request failed", "err", cause)
	}
	var held *OffsetError
	for _, c := range codes {
		if errors.Is(err, c.err) {
			reply := Reply{Error: c.err.Error(), Code: c.code}
			if errors.As(err, &held) {
				reply.Offset = &held.Held
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(c.status)
			_ = json.NewEncoder(w).Encode(reply)
			return
		}
	}
	refuse(w, ErrFailed)
}

type handler struct {
	source  Source
	pin     cliowner.Account
	uploads *Uploads
	reads   *begunReads
	hold    nodeactivity.Holding
}

type Option func(*handler)

func WithHold(hold nodeactivity.Holding) Option { return func(h *handler) { h.hold = hold } }

func NewNodeHandler(source Source, pin cliowner.Account, opts ...Option) (http.Handler, error) {
	if source == nil || !pin.Valid() {
		return nil, errors.New("shared folders need a source and the paired account")
	}
	h := &handler{source: source, pin: cliowner.Account{User: pin.User, Identity: pin.Identity}, uploads: NewUploads(), reads: newBegunReads()}
	for _, opt := range opts {
		opt(h)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /folders/users/{user}", h.paired(h.list))
	mux.HandleFunc("POST /folders/users/{user}/{folder}/list", h.paired(h.starting(h.in(h.entries))))
	mux.HandleFunc("POST /folders/users/{user}/{folder}/read", h.paired(h.in(h.read)))
	mux.HandleFunc("POST /folders/users/{user}/{folder}/uploads", h.paired(h.in(h.uploadStart)))
	mux.HandleFunc("PUT /folders/users/{user}/{folder}/uploads/{upload}", h.paired(h.in(h.uploadAppend)))
	mux.HandleFunc("POST /folders/users/{user}/{folder}/uploads/{upload}/finish", h.paired(h.in(h.uploadFinish)))
	mux.HandleFunc("POST /folders/users/{user}/{folder}/uploads/{upload}/commit", h.paired(h.in(h.uploadCommit)))
	mux.HandleFunc("POST /folders/users/{user}/{folder}/uploads/{upload}/abort", h.paired(h.in(h.uploadAbort)))
	return mux, nil
}

func (h *handler) paired(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
		sent := r.Header.Values(IdentityHeader)
		if err != nil || id != h.pin.User || len(sent) != 1 || subtle.ConstantTimeCompare([]byte(sent[0]), []byte(h.pin.Identity)) != 1 || r.URL.RawQuery != "" {
			refuse(w, ErrInvalid)
			return
		}
		next(w, r)
	}
}

func (h *handler) held() error {
	switch h.hold.Now() {
	case nodeactivity.Free:
		return nil
	case nodeactivity.Paused:
		return ErrPaused
	}
	return ErrUnsafeAccount
}

func (h *handler) starting(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := h.held(); err != nil {
			refuse(w, err)
			return
		}
		next(w, r)
	}
}

func (h *handler) list(w http.ResponseWriter, _ *http.Request) {
	folders, err := h.source.Folders()
	if err != nil {
		refuse(w, err)
		return
	}
	out := Folders{Folders: []Info{}}
	for _, f := range folders {
		if h.admitted(f) {
			out.Folders = append(out.Folders, f.Info())
		}
	}
	writeJSON(w, out)
}

func (h *handler) admitted(f Folder) bool {
	root, err := os.OpenRoot(f.Path)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	return h.source.Guard().Admit(root, f) == nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

type inFolder func(w http.ResponseWriter, r *http.Request, root *os.Root, f Folder)

func (h *handler) in(next inFolder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("folder")
		if !ValidID(id) {
			refuse(w, ErrFolderGone)
			return
		}
		folders, err := h.source.Folders()
		if err != nil {
			refuse(w, err)
			return
		}
		for _, f := range folders {
			if f.ID != id {
				continue
			}
			root, err := os.OpenRoot(f.Path)
			if err != nil {
				refuse(w, ErrFolderGone)
				return
			}
			defer func() { _ = root.Close() }()
			if h.source.Guard().Admit(root, f) != nil {
				refuse(w, ErrFolderGone)
				return
			}
			next(w, r, root, f)
			return
		}
		refuse(w, ErrFolderGone)
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyLimit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		refuse(w, ErrInvalid)
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		refuse(w, ErrInvalid)
		return false
	}
	return true
}

func (h *handler) entries(w http.ResponseWriter, r *http.Request, root *os.Root, _ Folder) {
	var req ListRequest
	if !decode(w, r, &req) {
		return
	}
	rel, err := Resolve(root, req.Path)
	if err != nil {
		refuse(w, err)
		return
	}
	out, err := List(root, rel)
	if err != nil {
		refuse(w, err)
		return
	}
	writeJSON(w, out)
}

func (h *handler) read(w http.ResponseWriter, r *http.Request, root *os.Root, f Folder) {
	var req ReadRequest
	if !decode(w, r, &req) {
		return
	}
	rel, err := Resolve(root, req.Path)
	if err != nil {
		refuse(w, err)
		return
	}
	if held := h.held(); held != nil && !h.reads.continues(f.ID, rel, req.Offset) {
		refuse(w, held)
		return
	}
	chunk, err := OpenChunk(root, rel, req.Offset, req.Length)
	if err != nil {
		refuse(w, err)
		return
	}
	defer func() { _ = chunk.Close() }()
	h.reads.served(f.ID, rel)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(SizeHeader, strconv.FormatInt(chunk.Size, 10))
	w.Header().Set(SHA256Header, chunk.SHA256)
	w.Header().Set("Content-Length", strconv.FormatInt(chunk.Length, 10))
	_, _ = io.Copy(w, chunk.Section())
}

func (h *handler) uploadStart(w http.ResponseWriter, r *http.Request, root *os.Root, f Folder) {
	var spec UploadSpec
	if !decode(w, r, &spec) {
		return
	}
	if held := h.held(); held != nil && !h.uploads.began(root, f, spec) {
		refuse(w, held)
		return
	}
	state, err := h.uploads.Start(root, f.Write, f.ID, spec)
	if err != nil {
		refuse(w, err)
		return
	}
	writeJSON(w, state)
}

func (h *handler) uploadAppend(w http.ResponseWriter, r *http.Request, root *os.Root, f Folder) {
	ranges := r.Header.Values("Content-Range")
	if len(ranges) != 1 {
		refuse(w, ErrInvalid)
		return
	}
	rng, ok := cliworker.ParseContentRange(ranges[0])
	if !ok || r.ContentLength != rng.Length() {
		refuse(w, ErrInvalid)
		return
	}
	progress, err := h.uploads.Append(root, f.Write, r.PathValue("upload"), rng, http.MaxBytesReader(w, r.Body, rng.Length()))
	if err != nil {
		refuse(w, err)
		return
	}
	writeJSON(w, progress)
}

func (h *handler) uploadFinish(w http.ResponseWriter, r *http.Request, root *os.Root, f Folder) {
	state, err := h.uploads.Finish(root, f.Write, r.PathValue("upload"))
	if err != nil {
		refuse(w, err)
		return
	}
	writeJSON(w, state)
}

func (h *handler) uploadCommit(w http.ResponseWriter, r *http.Request, root *os.Root, f Folder) {
	state, err := h.uploads.Commit(r.Context(), root, f.Write, r.PathValue("upload"), r.Header.Get(AttemptHeader))
	if err != nil {
		refuse(w, err)
		return
	}
	writeJSON(w, state)
}

func (h *handler) uploadAbort(w http.ResponseWriter, r *http.Request, _ *os.Root, f Folder) {
	if !f.Write {
		refuse(w, ErrReadOnly)
		return
	}
	if err := h.uploads.Abort(r.Header.Get(AttemptHeader)); err != nil {
		refuse(w, err)
		return
	}
	writeJSON(w, struct{}{})
}
