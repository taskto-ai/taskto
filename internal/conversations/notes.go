package conversations

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
)

const maxNoteChars = 8000

type NoteReply struct {
	SubmissionID int64 `json:"submission_id"`
}

func (s *Service) handleNote(w http.ResponseWriter, r *http.Request) {
	c, ok := s.writable(w, r)
	if !ok {
		return
	}
	var req struct {
		Content   string `json:"content"`
		RequestID string `json:"request_id"`
	}
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	if strings.TrimSpace(req.Content) == "" || utf8.RuneCountInString(req.Content) > maxNoteChars {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeConversationNoteInvalid,
			fmt.Sprintf("a note must have 1 to %d characters", maxNoteChars), apierr.Params{"max": maxNoteChars})
		return
	}
	if len(req.RequestID) > maxRequestIDLen || !printableASCII(req.RequestID) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "request_id must be up to 128 printable ASCII characters")
		return
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	if !s.stillWritable(w, r) {
		return
	}
	user, workspace := caller(r)
	if s.citesPrivateFiles(r.Context(), workspace, user, req.Content) {
		releaseSharing, ok := s.useSharing(w, r, c.ID)
		if !ok {
			return
		}
		defer releaseSharing()
		others, err := s.hasOtherPeople(r.Context(), c.ID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		if others {
			apierr.Write(w, http.StatusConflict, apierr.CodeConversationFilesShared, "a personal file can't be cited in a conversation that other people can read")
			return
		}
	}
	if err := s.markHasMessages(r.Context(), c.ID, c.agentID); err != nil {
		serverError(w, r, err)
		return
	}
	sub, err := rt.Note(r.Context(), c.agentID, agentrt.NoteInput{Text: req.Content, Author: user, RequestID: req.RequestID})
	if err != nil {
		conversationError(w, r, c, err)
		return
	}
	if err := s.touch(context.WithoutCancel(r.Context()), c.ID, c.agentID); err != nil {
		slog.WarnContext(r.Context(), "conversations: marking a conversation updated", "conversation", c.ID, "err", err)
	}
	writeJSON(w, http.StatusAccepted, NoteReply{SubmissionID: sub})
}
