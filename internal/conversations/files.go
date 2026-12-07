package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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
	Space int64  `json:"space"`
	Path  string `json:"path"`
}

type FileCheck func(ctx context.Context, workspace, user int64, file FileRef) bool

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
		writeError(w, http.StatusForbidden, apierr.CodeConversationReadOnly, "only the conversation's owner can attach files")
	case others:
		writeError(w, http.StatusConflict, apierr.CodeConversationFilesShared, "files can't be attached to a conversation that other people can read")
	case len(files) > MaxFiles:
		writeError(w, http.StatusBadRequest, apierr.CodeConversationFileInvalid, fmt.Sprintf("at most %d files can be attached to a message", MaxFiles), apierr.Params{"max": MaxFiles})
	default:
		if s.usable(r.Context(), c, user, files) {
			return false
		}
		writeError(w, http.StatusBadRequest, apierr.CodeConversationFileInvalid, "an attached file is not one of your files in attachments/", apierr.Params{"max": MaxFiles})
	}
	return true
}

func (s *Service) usable(ctx context.Context, c Conversation, user int64, files []FileRef) bool {
	if s.fileCheck == nil {
		return false
	}
	seen := map[FileRef]bool{}
	for _, f := range files {
		if f.Space < 1 || !validFilePath(f.Path) || seen[f] {
			return false
		}
		seen[f] = true
		if !s.fileCheck(ctx, c.WorkspaceID, user, f) {
			return false
		}
	}
	return true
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
	b.WriteString("Attached files (in the user's knowledge base):")
	for _, f := range files {
		fmt.Fprintf(&b, "\n- %s (space_id %d)", f.Path, f.Space)
	}
	return b.String(), out, nil
}
