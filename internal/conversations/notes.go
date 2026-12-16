package conversations

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/notifications"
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
	release, ok := s.useSharing(w, r, c.ID)
	if !ok {
		return
	}
	defer release()
	if !s.stillWritable(w, r) {
		return
	}
	user, workspace := caller(r)
	cited, err := s.citesPrivateFiles(r.Context(), workspace, user, req.Content)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if cited {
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
	members, err := s.members(r.Context(), c)
	if err != nil {
		if errors.Is(err, errNotFound) {
			apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
			return
		}
		serverError(w, r, err)
		return
	}
	if err := s.markHasMessages(r.Context(), c.ID, c.agentID); err != nil {
		serverError(w, r, err)
		return
	}
	admitBy := time.Now().Add(s.admitLimit)
	noteCtx, cancel := context.WithDeadline(r.Context(), admitBy)
	defer cancel()
	result, err := rt.Note(noteCtx, c.agentID, agentrt.NoteInput{Text: req.Content, Author: user, RequestID: req.RequestID})
	if err != nil {
		s.settleAdmission(err, admitBy)
		var status *agentrt.StatusError
		if errors.As(err, &status) {
			conversationError(w, r, c, &agentrt.StatusError{Code: status.Code, Message: "note refused"})
		} else {
			unavailable(w)
		}
		return
	}
	ctx := context.WithoutCancel(r.Context())
	if result.Created && result.SubmissionID > 0 && len(members.Members) > 0 {
		recipients := make([]int64, 0, len(members.Members))
		for _, member := range members.Members {
			recipients = append(recipients, member.User.ID)
		}
		key := fmt.Sprintf("note:%d:%d", c.agentID, result.SubmissionID)
		if _, err := s.notifyReaders(ctx, c, user, recipients, notifications.KindConversationNote, key); err != nil {
			slog.WarnContext(ctx, "conversations: could not notify readers of a note", "conversation", c.ID)
		}
	}
	if err := s.touch(ctx, c.ID, c.agentID); err != nil {
		slog.WarnContext(r.Context(), "conversations: marking a conversation updated", "conversation", c.ID, "err", err)
	}
	writeJSON(w, http.StatusAccepted, NoteReply{SubmissionID: result.SubmissionID})
}
