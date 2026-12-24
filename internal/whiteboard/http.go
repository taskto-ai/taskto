package whiteboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/live"
	"taskto.ai/taskto/internal/picture"
	"taskto.ai/taskto/internal/whiteboard/scene"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

const (
	maxBody  = scene.MaxElementBytes + 32<<10
	opsTail  = "/ops"
	liveTail = "/live"
	fileTail = "/file"
)

const route = "/api/workspaces/{workspace}/spaces/{space}/whiteboards/{path...}"

var RawBodyRoutes = []string{"PUT " + route}

var imagePath = regexp.MustCompile(`^(.*)/images/([0-9a-f]{32})$`)

func splitImage(path string) (board, id string, ok bool) {
	m := imagePath.FindStringSubmatch(path)
	if m == nil || !shapes.IsPath(m[1]) {
		return "", "", false
	}
	return m[1], m[2], true
}

type OpsRequest struct {
	Format int             `json:"format"`
	Ops    json.RawMessage `json:"ops"`
}

type OpsReply struct {
	Seq int64 `json:"seq"`
}

func (s *Service) Routes(mux *http.ServeMux, c *access.Checker) {
	mux.Handle("GET "+route, c.RequireSpace(access.Read, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.handleGet(w, r, c) })))
	mux.Handle("PUT "+route, c.RequireSpace(access.Write, http.HandlerFunc(s.handlePutImage)))
	ops := c.RequireSpace(access.Write, http.HandlerFunc(s.handlePost))
	cursor := c.RequireSpace(access.Read, http.HandlerFunc(s.handleCursor))
	mux.HandleFunc("POST "+route, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.PathValue("path"), cursorTail) {
			cursor.ServeHTTP(w, r)
			return
		}
		ops.ServeHTTP(w, r)
	})
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request, c *access.Checker) {
	sp, _ := access.SpaceFrom(r.Context())
	u, _ := auth.UserFrom(r.Context())
	if board, id, isImage := splitImage(r.PathValue("path")); isImage {
		s.serveImage(w, r, sp, board, id)
		return
	}
	if board, isFile := strings.CutSuffix(r.PathValue("path"), fileTail); isFile && shapes.IsPath(board) {
		s.serveDocument(w, r, sp, board)
		return
	}
	path, isLive := strings.CutSuffix(r.PathValue("path"), liveTail)
	if !shapes.IsPath(path) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "not a whiteboard")
		return
	}
	if !isLive {
		if r.URL.Query().Get("format") != strconv.Itoa(scene.Version) {
			outdated(w)
			return
		}
		snap, err := s.Snapshot(r.Context(), sp, path)
		if err != nil {
			fail(w, r, err)
			return
		}
		writeJSON(w, snap)
		return
	}
	b, err := s.board(r.Context(), sp, path)
	if err != nil {
		fail(w, r, err)
		return
	}
	spaceCheck := live.RecheckSpace(c, u.ID, sp)
	s.hub.ServePresent(w, r, b.topic(), u.ID, whoIs(u), func(ctx context.Context) error {
		if err := spaceCheck(ctx); err != nil {
			return err
		}
		return s.stillThere(ctx, b)
	})
}

func (s *Service) handlePost(w http.ResponseWriter, r *http.Request) {
	sp, _ := access.SpaceFrom(r.Context())
	u, _ := auth.UserFrom(r.Context())
	path, isOps := strings.CutSuffix(r.PathValue("path"), opsTail)
	if !isOps || !shapes.IsPath(path) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeDocNotFound, "not a whiteboard route")
		return
	}
	var req OpsRequest
	capped := http.MaxBytesReader(w, r.Body, maxBody)
	err := decodeOne(capped, &req)
	if err != nil {
		tooBig := (*http.MaxBytesError)(nil)
		if !errors.As(err, &tooBig) {
			_, drain := io.Copy(io.Discard, capped)
			if over := (*http.MaxBytesError)(nil); errors.As(drain, &over) {
				err = drain
			}
		}
	}
	if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
		apierr.Write(w, http.StatusRequestEntityTooLarge, apierr.CodeRequestTooLarge,
			fmt.Sprintf("the request body is over %d bytes", maxBody), apierr.Params{"max": maxBody})
		return
	}
	if err == nil && req.Format != 0 && req.Format != scene.Version {
		outdated(w)
		return
	}
	var ops []scene.Op
	if err == nil && req.Format == scene.Version {
		err = decodeOne(bytes.NewReader(req.Ops), &ops)
	}
	if err != nil || req.Format == 0 {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return
	}
	seq, err := s.Apply(r.Context(), u.ID, sp, path, ops)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, OpsReply{Seq: seq})
}

func (s *Service) handlePutImage(w http.ResponseWriter, r *http.Request) {
	sp, _ := access.SpaceFrom(r.Context())
	u, _ := auth.UserFrom(r.Context())
	path, id, ok := splitImage(r.PathValue("path"))
	if !ok {
		apierr.Write(w, http.StatusNotFound, apierr.CodeDocNotFound, "not a whiteboard's image")
		return
	}
	if r.ContentLength > MaxImageBytes {
		fail(w, r, imageTooLarge())
		return
	}
	done, err := s.admitUpload(u.ID)
	if err != nil {
		fail(w, r, err)
		return
	}
	defer done()
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxImageBytes))
	if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
		err = imageTooLarge()
	} else if err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "the image didn't arrive whole")
		return
	}
	var saved Image
	if err == nil {
		saved, err = s.SaveImage(r.Context(), u.ID, sp, path, id, data)
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, saved)
}

func (s *Service) serveDocument(w http.ResponseWriter, r *http.Request, sp access.Space, board string) {
	doc, err := s.kb.Read(r.Context(), sp, board, "")
	if err != nil {
		fail(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(board)}))
	h.Set("Cache-Control", "private, no-store")
	if err := s.WriteDocument(r.Context(), w, sp, board, doc.Content); err != nil && r.Context().Err() == nil {
		slog.Warn("whiteboard: sending a whiteboard's file", "err", err)
		panic(http.ErrAbortHandler)
	}
}

func (s *Service) serveImage(w http.ResponseWriter, r *http.Request, sp access.Space, path, id string) {
	f, err := s.OpenImage(r.Context(), sp, path, id)
	if err != nil {
		fail(w, r, err)
		return
	}
	defer f.Close()
	name := "image-" + id[:8] + "." + picture.Extension(f.ContentType)
	h := w.Header()
	h.Set("Content-Type", f.ContentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", `inline; filename="`+name+`"`)
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", `"`+f.Sum+`"`)
	http.ServeContent(w, r, name, time.Time{}, f)
}

func decodeOne(r io.Reader, v any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	_, tail := dec.Token()
	if errors.Is(tail, io.EOF) {
		return nil
	}
	if tail == nil {
		return errors.New("a second JSON value follows the body")
	}
	return tail
}

func outdated(w http.ResponseWriter) {
	apierr.Write(w, http.StatusBadRequest, apierr.CodeWhiteboardOutdated, "this client doesn't speak the server's whiteboard format")
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var refusal *apierr.Error
	switch {
	case errors.As(err, &refusal):
		apierr.WriteError(w, refusal)
	case errors.Is(err, access.ErrNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeSpaceNotFound, access.ErrNotFound.Error())
	default:
		knowledge.Fail(w, r, err)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
