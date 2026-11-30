package whiteboard

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/live"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

const (
	EventCursor = "cursor"

	cursorTail    = "/cursor"
	maxCursorBody = 128
	cursorRate    = 20
	cursorWindow  = time.Second
	maxNameRunes  = 60
)

type CursorRequest struct {
	X *float64 `json:"x"`
	Y *float64 `json:"y"`
}

type Who struct {
	User  int64  `json:"user"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

func whoIs(u auth.User) json.RawMessage {
	return whoWithin(u, live.MaxWhoBytes)
}

func whoWithin(u auth.User, limit int) json.RawMessage {
	sum := fnv.New32a()
	_ = binary.Write(sum, binary.BigEndian, u.ID)
	color := shapes.ColorAt(sum.Sum32())
	name := []rune(u.Name)[:min(utf8.RuneCountInString(u.Name), maxNameRunes)]
	for {
		raw, _ := json.Marshal(Who{User: u.ID, Name: string(name), Color: color})
		if len(raw) <= limit || len(name) == 0 {
			return raw
		}
		name = name[:len(name)-1]
	}
}

func (s *Service) boardTopic(r *http.Request, sp access.Space, path string) (live.Topic, bool, error) {
	var id int64
	err := s.db.QueryRowContext(r.Context(), `SELECT id FROM whiteboards WHERE space_id = ? AND generation = ? AND path = ? AND version <> ''`,
		sp.ID, sp.Generation, path).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return live.Topic{}, false, nil
	}
	return live.Topic{Kind: Kind, SpaceID: sp.ID, Generation: sp.Generation, ResourceID: id}, err == nil, err
}

func (s *Service) handleCursor(w http.ResponseWriter, r *http.Request) {
	sp, _ := access.SpaceFrom(r.Context())
	u, _ := auth.UserFrom(r.Context())
	path, _ := strings.CutSuffix(r.PathValue("path"), cursorTail)
	if !shapes.IsPath(path) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeDocNotFound, "not a whiteboard route")
		return
	}
	if ok, _ := s.cursors.Take(fmt.Sprint(u.ID)); !ok {
		apierr.Write(w, http.StatusTooManyRequests, apierr.CodeWhiteboardCursorRateLimited, "too many pointer updates: slow down")
		return
	}
	var req CursorRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCursorBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || req.X == nil || req.Y == nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return
	}
	if !shapes.WithinCanvas(*req.X) || !shapes.WithinCanvas(*req.Y) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeWhiteboardInvalid, "the pointer is outside the whiteboard")
		return
	}
	topic, found, err := s.boardTopic(r, sp, path)
	if err != nil {
		fail(w, r, err)
		return
	}
	if found && s.hub.Present(topic, u.ID) {
		payload, _ := json.Marshal(map[string]any{"user": u.ID, "x": *req.X, "y": *req.Y})
		if _, err := s.hub.PublishExcept(topic, EventCursor, payload, u.ID); err != nil {
			fail(w, r, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
