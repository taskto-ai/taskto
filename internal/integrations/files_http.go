package integrations

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"slices"
	"unicode/utf8"

	"golang.org/x/oauth2"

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
type FileReadRequest struct {
	Folder string `json:"folder,omitempty"`
	Query  string `json:"q,omitempty"`
	Scope  string `json:"scope,omitempty"`
	Page   string `json:"page,omitempty"`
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
	return s.connectionAccess(ctx, workspace, integration, user, session, connectionID, sealed, true)
}

func (s *Service) connectionAccess(ctx context.Context, workspace, integration, user, session, connectionID int64, sealed []byte, filesOnly bool) (record, error) {
	var rec record
	err := s.store.read(ctx, func(tx *sql.Tx) (err error) {
		rec, err = s.connectionAccessTx(ctx, tx, workspace, integration, user, session, connectionID, sealed, filesOnly)
		return err
	})
	return rec, err
}

func (s *Service) connectionAccessTx(ctx context.Context, tx *sql.Tx, workspace, integration, user, session, connectionID int64, sealed []byte, filesOnly bool) (record, error) {
	rec, err := s.store.get(ctx, tx, workspace, integration)
	if err != nil {
		return rec, err
	}
	err = func() error {
		if _, consent := Lookup(rec.Provider).(consentProvider); rec.Disabled || filesOnly && filesProvider(rec.Provider) == nil || !filesOnly && !consent {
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
	}()
	return rec, err
}

func (s *Service) fileRoute(w http.ResponseWriter, r *http.Request, accounts *auth.Service, action string) {
	w.Header().Set("Cache-Control", "no-store")
	if _, bearer := auth.BearerToken(r); bearer {
		apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "use a browser session")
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
	var read FileReadRequest
	if action == "send" {
		if !readJSON(w, r, &send) {
			return
		}
		if send.ConversationID <= 0 {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "invalid conversation_id")
			return
		}
	} else if !readJSON(w, r, &read) {
		return
	}
	workspace, user := workspaceOf(r), actorOf(r)
	rec, err := s.fileAccess(r.Context(), workspace, id, user, session, 0, nil)
	if err != nil {
		fileError(w, r, err)
		return
	}
	query := read.Query
	if action == "search" && (!utf8.ValidString(query) || utf8.RuneCountInString(query) < 1 || utf8.RuneCountInString(query) > 200) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "query must be 1 to 200 characters")
		return
	}
	call, err := s.newFileCall(r.Context(), workspace, id, user)
	if err != nil {
		fileError(w, r, err)
		return
	}
	reader := filesProvider(rec.Provider)
	client := s.Client(Lookup(rec.Provider), rec.Settings, s.clientOpts...)
	var list FileList
	var content []byte
	var contentType, name string
	err = call.do(r.Context(), func(token string) (err error) {
		switch action {
		case "list":
			if len(read.Page) > maxFilesPageBytes {
				return errFileRefused
			}
			list, err = reader.List(r.Context(), client, token, read.Folder, read.Page)
		case "search":
			list, err = searchFiles(r.Context(), reader, client, token, query, read.Scope, read.Page)
		case "send":
			var item FileItem
			item, err = reader.Item(r.Context(), client, token, r.PathValue("id"))
			if err == nil && (item.Kind == "folder" || item.ID == "root") {
				err = errFileRefused
			}
		case "content":
			var result FileContent
			result, err = reader.Content(r.Context(), client, token, r.PathValue("id"), fileContentLimit)
			name, content, contentType = result.Item.Name, result.Data, result.MimeType
		}
		return err
	})
	if err != nil {
		fileError(w, r, err)
		return
	}
	if _, err = s.fileAccess(r.Context(), workspace, id, user, session, call.source.id, call.sealed); err != nil {
		fileError(w, r, err)
		return
	}
	if action == "send" {
		if s.chat == nil {
			apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeAgentOff, "agent unavailable")
			return
		}
		message := fmt.Sprintf("Read the file at taskto file ref drive:%d:%s and tell me about it.", id, r.PathValue("id"))
		if s.chat.SendOwned(w, r, send.ConversationID, message, send.RequestID) {
			s.countFile(r.Context(), workspace, user, reader.ID(), FileUseSend)
		}
		return
	}
	if action != "content" {
		if action == "list" && (len(list.Items) > 100 || len(list.Next) > maxFilesPageBytes) {
			fileError(w, r, errFileRefused)
			return
		}
		use := FileUseList
		if action == "search" {
			use = FileUseSearch
		}
		if read.Page == "" {
			s.countFile(r.Context(), workspace, user, reader.ID(), use)
		}
		writeJSON(w, http.StatusOK, list)
		return
	}
	s.countFile(r.Context(), workspace, user, reader.ID(), FileUseRead)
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

func fileError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errConnectionNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeFilesNotConnected, "files connection not found")
	case errors.Is(err, errFileNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeFilesItemNotFound, "file not found")
	case errors.Is(err, errFileTooLarge):
		apierr.Write(w, http.StatusRequestEntityTooLarge, apierr.CodeFilesTooLarge, "file too large")
	case errors.Is(err, errFileRefused):
		apierr.Write(w, http.StatusBadGateway, apierr.CodeIntegrationProviderRefused, "file request refused")
	default:
		fail(w, r, err)
	}
}

func (s *Service) connectionStatus(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	w.Header().Set("Cache-Control", "no-store")
	if _, bearer := auth.BearerToken(r); bearer {
		apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "use a browser session")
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
	rec, err := s.connectionAccess(r.Context(), workspace, id, user, session, 0, nil, false)
	if err != nil {
		fail(w, r, err)
		return
	}
	status := ConnectionStatus{
		State:            "disconnected",
		ManagedAvailable: s.managedOnly(rec),
		CustomAvailable:  rec.Settings[SettingClientID] != "" && rec.Secrets[SecretClientSecret] == secretSet,
	}
	c, err := s.store.connectionOf(r.Context(), s.store.db, workspace, id, user)
	if err == nil {
		status.State = "connected"
		status.Account = c.label
		token, held, err := s.store.storedOAuthToken(c, user)
		if err != nil || !s.renewable(held, token) {
			status.State = "reconnect"
		} else if c.provider.ID() == "google_drive" {
			status.DriveSource = "custom"
			if held.Managed {
				status.DriveSource = "managed"
			}
			status.DriveScopes = driveGrants(c.scopes)
		}
	} else if !errors.Is(err, errConnectionNotFound) {
		fail(w, r, err)
		return
	}
	if _, err = s.connectionAccess(r.Context(), workspace, id, user, session, 0, nil, false); err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func driveGrants(raw string) []string {
	var scopes []string
	if json.Unmarshal([]byte(raw), &scopes) != nil {
		return nil
	}
	var granted []string
	for _, scope := range (googleDrive{}).scopes() {
		if slices.Contains(scopes, scope) {
			if scope == driveScope {
				scope = "drive.readonly"
			}
			granted = append(granted, scope)
		}
	}
	return granted
}

type ConnectionStatus struct {
	DriveSource      string   `json:"drive_source,omitempty"`
	DriveScopes      []string `json:"drive_scopes,omitempty"`
	State            string   `json:"state"`
	Account          string   `json:"account"`
	ManagedAvailable bool     `json:"managed_available"`
	CustomAvailable  bool     `json:"custom_available"`
}

func (s *Service) renewable(held sealedToken, token *oauth2.Token) bool {
	if token.Expiry.IsZero() || token.Expiry.After(s.now().Add(tokenSkew)) {
		return true
	}
	if held.Managed {
		return s.managedRenewable(held)
	}
	return token.RefreshToken != ""
}
