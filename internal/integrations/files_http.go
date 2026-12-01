package integrations

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

type FileItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	MimeType   string `json:"mimeType"`
	Kind       string `json:"kind"`
	Size       *int64 `json:"size"`
	ModifiedAt string `json:"modifiedAt"`
	WebURL     string `json:"webURL"`
}
type FileSendRequest struct {
	ConversationID int64  `json:"conversation_id"`
	RequestID      string `json:"request_id,omitempty"`
}

type FileList struct {
	Items []FileItem `json:"items" apitypes:"nonnull"`
	Next  string     `json:"next"`
}

func (s *Service) fileAccess(ctx context.Context, workspace, integration, user, session, connectionID int64, sealed []byte) (record, error) {
	var rec record
	err := s.store.read(ctx, func(tx *sql.Tx) error {
		var err error
		rec, err = s.store.get(ctx, tx, workspace, integration)
		if err != nil {
			return err
		}
		if rec.Disabled || rec.Provider != "google_drive" {
			return errNotFound
		}
		readable := false
		for _, id := range rec.Spaces {
			sp, e := s.spaces.CheckTx(ctx, tx, user, id)
			if errors.Is(e, access.ErrNotFound) {
				continue
			}
			if e != nil {
				return e
			}
			if sp.WorkspaceID == workspace {
				readable = true
				break
			}
		}
		if !readable {
			return errNotFound
		}
		if session != 0 {
			var exists int
			err = tx.QueryRowContext(ctx, `SELECT 1 FROM sessions WHERE id = ? AND user_id = ? AND expires_at > ?`, session, user, s.store.stamp(s.now())).Scan(&exists)
			if errors.Is(err, sql.ErrNoRows) {
				return errNotFound
			}
			if err != nil {
				return err
			}
		}
		if connectionID != 0 {
			c, e := s.store.connectionOf(ctx, tx, workspace, integration, user)
			if e != nil {
				return e
			}
			if c.id != connectionID || c.state != connectionActive || !bytes.Equal(c.sealed, sealed) {
				return errConnectionNotFound
			}
		}
		return nil
	})
	return rec, err
}

func (s *Service) fileRoute(w http.ResponseWriter, r *http.Request, accounts *auth.Service, action string) {
	w.Header().Set("Cache-Control", "no-store")
	if _, bearer := auth.BearerToken(r); bearer {
		writeError(w, http.StatusForbidden, apierr.CodeTokenRefused, "use a browser session")
		return
	}
	session, ok, err := accounts.SessionID(r)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if !ok {
		fail(w, r, errNotFound)
		return
	}
	id, ok := integrationID(w, r)
	if !ok {
		return
	}
	var send FileSendRequest
	if action == "send" {
		if !readJSON(w, r, &send) {
			return
		}
		if send.ConversationID <= 0 {
			writeError(w, http.StatusBadRequest, apierr.CodeBadRequest, "invalid conversation_id")
			return
		}
	}
	workspace, user := workspaceOf(r), actorOf(r)
	rec, err := s.fileAccess(r.Context(), workspace, id, user, session, 0, nil)
	if err != nil {
		fileError(w, r, err)
		return
	}
	source, err := s.connectionTokenSource(r.Context(), workspace, id, user)
	if err != nil {
		fileError(w, r, err)
		return
	}
	token, sealed, err := source.tokenWithSeal()
	if err != nil {
		fileError(w, r, err)
		return
	}
	reader := driveReader{client: s.Client(Lookup(rec.Provider), rec.Settings, s.clientOpts...), token: token.AccessToken}
	var list driveList
	var content []byte
	var contentType, name string
	switch action {
	case "list":
		folder := r.URL.Query().Get("folder")
		if folder == "" {
			folder = "root"
		}
		page := r.URL.Query().Get("page")
		if len(page) > 2048 {
			err = errDriveRefused
		} else {
			list, err = reader.folder(r.Context(), folder, page)
		}
	case "search":
		query := r.URL.Query().Get("q")
		if !utf8.ValidString(query) || utf8.RuneCountInString(query) < 1 || utf8.RuneCountInString(query) > 200 {
			writeError(w, http.StatusBadRequest, apierr.CodeBadRequest, "query must be 1 to 200 characters")
			return
		}
		page := r.URL.Query().Get("page")
		if len(page) > 2048 {
			err = errDriveRefused
		} else {
			list, err = reader.search(r.Context(), query, page)
		}
	case "send":
		var f driveFile
		f, err = reader.metadata(r.Context(), r.PathValue("id"))
		if err == nil {
			var item FileItem
			var valid bool
			item, valid = fileItem(f)
			if !valid || item.Kind == "folder" || item.ID == "root" {
				err = errDriveRefused
			}
		}
	case "content":
		var f driveFile
		f, content, contentType, err = reader.content(r.Context(), r.PathValue("id"), driveContentLimit)
		name = f.Name
	}
	if err != nil {
		fileError(w, r, err)
		return
	}
	if _, err = s.fileAccess(r.Context(), workspace, id, user, session, source.id, sealed); err != nil {
		fileError(w, r, err)
		return
	}
	if action == "send" {
		if s.chat == nil {
			writeError(w, http.StatusServiceUnavailable, apierr.CodeAgentOff, "agent unavailable")
			return
		}
		message := fmt.Sprintf("Read the Google Drive file at taskto file ref drive:%d:%s and tell me about it.", id, r.PathValue("id"))
		s.chat.SendOwned(w, r, send.ConversationID, message, send.RequestID)
		return
	}
	if action != "content" {
		if len(list.Files) > 100 || len(list.Next) > 2048 {
			fileError(w, r, errDriveRefused)
			return
		}
		out := FileList{Items: make([]FileItem, 0, len(list.Files)), Next: list.Next}
		for _, f := range list.Files {
			item, valid := fileItem(f)
			if !valid {
				fileError(w, r, errDriveRefused)
				return
			}
			out.Items = append(out.Items, item)
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	disposition := "attachment"
	switch contentType {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "application/pdf":
		disposition = "inline"
	default:
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	_, _ = w.Write(content)
}

func fileItem(f driveFile) (FileItem, bool) {
	if !driveID.MatchString(f.ID) || !utf8.ValidString(f.Name) {
		return FileItem{}, false
	}
	item := FileItem{ID: f.ID, Name: f.Name, MimeType: f.MimeType, Kind: "other", ModifiedAt: f.ModifiedTime}
	switch f.MimeType {
	case "application/vnd.google-apps.folder":
		item.Kind = "folder"
	case "application/vnd.google-apps.document":
		item.Kind = "doc"
	case "application/vnd.google-apps.spreadsheet":
		item.Kind = "sheet"
	case "application/vnd.google-apps.presentation":
		item.Kind = "slides"
	case "application/pdf":
		item.Kind = "pdf"
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		item.Kind = "image"
	}
	if f.Size != "" {
		n, e := strconv.ParseInt(f.Size, 10, 64)
		if e != nil || n < 0 {
			return FileItem{}, false
		}
		item.Size = &n
	}
	if u, e := url.Parse(f.WebViewLink); e == nil && u.Scheme == "https" && u.User == nil && (u.Hostname() == "drive.google.com" || u.Hostname() == "docs.google.com") && (u.Port() == "" || u.Port() == "443") {
		item.WebURL = u.String()
	}
	return item, true
}

func fileError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errConnectionNotFound):
		writeError(w, http.StatusNotFound, apierr.CodeFilesNotConnected, "files connection not found")
	case errors.Is(err, errDriveNotFound):
		writeError(w, http.StatusNotFound, apierr.CodeFilesItemNotFound, "file not found")
	case errors.Is(err, errDriveTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, apierr.CodeFilesTooLarge, "file too large")
	case errors.Is(err, errDriveRefused):
		writeError(w, http.StatusBadGateway, apierr.CodeIntegrationProviderRefused, "file request refused")
	default:
		fail(w, r, err)
	}
}

func (s *Service) connectionStatus(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	w.Header().Set("Cache-Control", "no-store")
	if _, bearer := auth.BearerToken(r); bearer {
		writeError(w, http.StatusForbidden, apierr.CodeTokenRefused, "use a browser session")
		return
	}
	session, ok, err := accounts.SessionID(r)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if !ok {
		fail(w, r, errNotFound)
		return
	}
	id, ok := integrationID(w, r)
	if !ok {
		return
	}
	workspace, user := workspaceOf(r), actorOf(r)
	if _, err = s.fileAccess(r.Context(), workspace, id, user, session, 0, nil); err != nil {
		fail(w, r, err)
		return
	}
	state := "disconnected"
	c, err := s.store.connectionOf(r.Context(), s.store.db, workspace, id, user)
	if err == nil {
		state = "connected"
		token, err := s.store.storedOAuthToken(c, user)
		if err != nil || (!token.Expiry.IsZero() && !token.Expiry.After(s.now().Add(tokenSkew)) && token.RefreshToken == "") {
			state = "reconnect"
		}
	} else if !errors.Is(err, errConnectionNotFound) {
		fail(w, r, err)
		return
	}
	if _, err = s.fileAccess(r.Context(), workspace, id, user, session, 0, nil); err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"state": state})
}
