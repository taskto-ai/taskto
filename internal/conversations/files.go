package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
)

const (
	MaxFiles    = 10
	FilesFolder = "attachments/"
	maxFilePath = 1024
)

var errFilesTooLarge = errors.New("the attached files' names are too long for one message")

type FileRef struct {
	Space   int64  `json:"space"`
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
}

type FileCheck func(ctx context.Context, workspace, user int64, file FileRef) string

func (s *Service) SetFileCheck(check FileCheck) { s.fileCheck = check }

func validFilePath(p string) bool {
	if !strings.HasPrefix(p, FilesFolder) || len(p) <= len(FilesFolder) || len(p) > maxFilePath || !utf8.ValidString(p) {
		return false
	}
	return !strings.ContainsFunc(p, unicode.IsControl)
}

func (s *Service) refuseFiles(w http.ResponseWriter, r *http.Request, c Conversation, user int64, others bool, files []FileRef) bool {
	if len(files) == 0 {
		return false
	}
	switch {
	case c.Role != RoleOwner:
		apierr.Write(w, http.StatusForbidden, apierr.CodeConversationReadOnly, "only the conversation's owner can attach files")
	case others:
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationFilesShared, "files can't be attached to a conversation that other people can read")
	case len(files) > MaxFiles:
		apierr.Write(w, http.StatusBadRequest, apierr.CodeConversationFileInvalid, fmt.Sprintf("at most %d files can be attached to a message", MaxFiles), apierr.Params{"max": MaxFiles})
	default:
		if s.usable(r.Context(), c, user, files) {
			return false
		}
		apierr.Write(w, http.StatusBadRequest, apierr.CodeConversationFileInvalid, "an attached file is unavailable or has changed", apierr.Params{"max": MaxFiles})
	}
	return true
}

func (s *Service) usable(ctx context.Context, c Conversation, user int64, files []FileRef) bool {
	if s.fileCheck == nil {
		return false
	}
	seen := map[FileRef]bool{}
	for i, f := range files {
		f.Version = ""
		if f.Space < 1 || !validFilePath(f.Path) || seen[f] {
			return false
		}
		seen[f] = true
		version := s.fileCheck(ctx, c.WorkspaceID, user, f)
		if version == "" || (files[i].Version != "" && files[i].Version != version) {
			return false
		}
		files[i].Version = version
	}
	return true
}

func (s *Service) AttachedFile(ctx context.Context, workspace, user, conversation int64, file FileRef) (bool, error) {
	if conversation < 1 || file.Version == "" {
		return false, nil
	}
	p, err := s.attachingPrincipal(ctx, conversation)
	if errors.Is(err, ErrInactive) {
		return false, nil
	}
	if err != nil || p.Workspace != workspace || p.User != user {
		return false, err
	}
	if others, err := s.hasOtherPeople(ctx, conversation); others || err != nil {
		return false, err
	}
	rt, err := s.exportRuntime(ctx)
	if err != nil {
		return false, err
	}
	return s.matchPrivateInput(ctx, rt, Conversation{agentID: p.AgentConversation}, func(in inputData) bool {
		return in.Author == user && slices.Contains(in.Files, file)
	})
}

func withFiles(content string, data json.RawMessage, files []FileRef) (string, json.RawMessage, error) {
	if len(files) == 0 {
		return content, data, nil
	}
	var in inputData
	if err := json.Unmarshal(data, &in); err != nil {
		return "", nil, err
	}
	in.Files = files
	out, err := json.Marshal(in)
	if err != nil {
		return "", nil, err
	}
	if len(out) > maxEntryData-providerRoom {
		return "", nil, errFilesTooLarge
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(content, "\n"))
	if b.Len() > 0 {
		b.WriteString("\n\n")
	}
	b.WriteString("Attached files (use read_doc with the path and space_id):")
	for _, f := range files {
		fmt.Fprintf(&b, "\n- %s (space_id %d)", f.Path, f.Space)
	}
	return b.String(), out, nil
}
