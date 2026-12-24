package whiteboard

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

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/live"
	"taskto.ai/taskto/internal/whiteboard/scene"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

const (
	maxBody  = scene.MaxElementBytes + 32<<10
	opsTail  = "/ops"
	liveTail = "/live"
)

type OpsRequest struct {
	Format int             `json:"format"`
	Ops    json.RawMessage `json:"ops"`
}

type OpsReply struct {
	Seq int64 `json:"seq"`
}

func (s *Service) Routes(mux *http.ServeMux, c *access.Checker) {
	const route = "/api/workspaces/{workspace}/spaces/{space}/whiteboards/{path...}"
	mux.Handle("GET "+route, c.RequireSpace(access.Read, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.handleGet(w, r, c) })))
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
