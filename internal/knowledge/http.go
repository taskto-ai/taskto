package knowledge

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strconv"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/quota"
)

var RawBodyRoutes = []string{"PUT " + spaceRoute + "/docs/{path...}"}

const spaceRoute = "/api/workspaces/{workspace}/spaces/{space}"

func (s *Store) Routes(mux *http.ServeMux, c *access.Checker) {
	read := func(h http.HandlerFunc) http.Handler { return auth.AcceptTokens(c.RequireSpace(access.Read, h)) }
	write := func(h http.HandlerFunc) http.Handler { return auth.AcceptTokens(c.RequireSpace(access.Write, h)) }
	const space = spaceRoute

	mux.Handle("POST "+space+"/copy", c.RequireSpace(access.Write, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.handleCopy(w, r, c) })))
	mux.Handle("GET "+space+"/docs", read(s.handleList))
	docRead := read(s.handleRead)
	expectedRead := c.ExpectUser(docRead)
	mux.Handle("GET "+space+"/docs/{path...}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		users, hasUser := q["preview_user"]
		logins, hasLogin := q["preview_session"]
		if !hasUser && !hasLogin {
			docRead.ServeHTTP(w, r)
			return
		}
		if len(users) != 1 || users[0] == "" || len(logins) != 1 || logins[0] == "" || q.Get("raw") != "true" || q.Get("version") == "" || access.NamesAnAccountOrLogin(r) {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "invalid preview expectation")
			return
		}
		request := r.Clone(r.Context())
		request.Header.Set(access.ExpectedUserHeader, users[0])
		request.Header.Set(access.ExpectedSessionHeader, logins[0])
		expectedRead.ServeHTTP(w, request)
	}))
	mux.Handle("PUT "+space+"/docs/{path...}", write(s.handlePut))
	mux.Handle("PATCH "+space+"/docs/{path...}", write(s.handleMove))
	mux.Handle("DELETE "+space+"/docs/{path...}", write(s.handleDelete))
	mux.Handle("GET "+space+"/folder-deletion/{path...}", read(s.handleFolderDeletionPreview))
	mux.Handle("POST "+space+"/folder-deletion/{path...}", write(s.handleFolderDeletion))
	mux.Handle("GET "+space+"/history", read(s.handleHistory))
	mux.Handle("GET "+space+"/deleted-documents", read(func(w http.ResponseWriter, r *http.Request) { s.handleDeletedDocuments(w, r, c) }))
	mux.Handle("GET "+space+"/recent-documents", read(func(w http.ResponseWriter, r *http.Request) {
		s.handleRecentDocuments(w, r, c)
	}))
	mux.Handle("GET /api/workspaces/{workspace}/recent-files", c.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.handleRecentFiles(w, r, c)
	})))
	mux.Handle("GET "+space+"/history/{path...}", read(s.handleHistory))
	mux.Handle("POST "+space+"/restore/{path...}", write(s.handleRestore))
	mux.Handle("DELETE "+space+"/history/{path...}", c.RequireSpaceAdmin(http.HandlerFunc(s.handleRemoveOldVersions)))
	mux.Handle("GET "+space+"/history-removal/{path...}", c.RequireSpaceAdmin(http.HandlerFunc(s.handlePreviewRemoval)))
}

func (s *Store) handleFolderDeletionPreview(w http.ResponseWriter, r *http.Request) {
	sp, ok := space(w, r)
	if !ok {
		return
	}
	preview, err := s.PreviewFolderDeletion(r.Context(), sp, r.PathValue("path"))
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Store) handleFolderDeletion(w http.ResponseWriter, r *http.Request) {
	sp, ok := space(w, r)
	if !ok {
		return
	}
	who, ok := author(w, r)
	if !ok {
		return
	}
	var req struct {
		Version string `json:"version"`
	}
	if !readJSON(w, r, &req, maxBody) {
		return
	}
	result, err := s.DeleteFolder(r.Context(), sp, r.PathValue("path"), req.Version, who)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Store) handleRecentDocuments(w http.ResponseWriter, r *http.Request, c *access.Checker) {
	sp, ok := space(w, r)
	if !ok {
		return
	}
	docs, err := s.RecentDocuments(WikiContext(r.Context(), sp), sp)
	if err != nil {
		fail(w, r, err)
		return
	}
	user, _ := auth.UserFrom(r.Context())
	current, err := c.Check(r.Context(), user.ID, sp.ID)
	if err == nil && (current.WorkspaceID != sp.WorkspaceID || current.Generation != sp.Generation) {
		err = access.ErrNotFound
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, RecentDocumentList{Docs: docs})
}

func (s *Store) handleDeletedDocuments(w http.ResponseWriter, r *http.Request, c *access.Checker) {
	sp, ok := space(w, r)
	if !ok {
		return
	}
	limit, ok := queryLimit(w, r)
	if !ok {
		return
	}
	page, err := s.DeletedDocuments(r.Context(), sp, r.URL.Query().Get("cursor"), limit)
	if err != nil {
		fail(w, r, err)
		return
	}
	user, _ := auth.UserFrom(r.Context())
	current, err := c.Check(r.Context(), user.ID, sp.ID)
	if err == nil && (current.WorkspaceID != sp.WorkspaceID || current.Generation != sp.Generation) {
		err = access.ErrNotFound
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

const maxBody = 64 << 10

func (s *Store) handleList(w http.ResponseWriter, r *http.Request) {
	sp, ok := space(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, ok := queryLimit(w, r)
	if !ok {
		return
	}
	ctx := WikiContext(r.Context(), sp)
	if q.Get("collection") == "personal" {
		_, token := auth.TokenFrom(r.Context())
		if token || sp.Kind != access.Private || sp.Role != access.RoleOwner {
			fail(w, r, ErrNotFound)
			return
		}
		ctx = WithHidden(r.Context(), func(name string) bool {
			return name != AttachmentsFolder && !IsPersonalFile(sp, name)
		})
	}
	page, err := s.List(ctx, sp, q.Get("prefix"), q.Get("after"), limit)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

type DocReply struct {
	Entry
	Content       *string `json:"content,omitempty"`
	ContentBase64 *string `json:"content_base64,omitempty"`
	Identity      string  `json:"identity,omitempty"`
}

func (s *Store) handleRead(w http.ResponseWriter, r *http.Request) {
	sp, ok := space(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	raw := false
	switch v := q.Get("raw"); v {
	case "", "false":
	case "true":
		raw = true
	default:
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `raw must be "true" or "false"`)
		return
	}
	if raw {
		s.serveRaw(w, r, sp, q.Get("at"), q.Get("version"))
		return
	}
	metadata := q.Get("metadata")
	if metadata != "" && metadata != "true" && metadata != "false" {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `metadata must be "true" or "false"`)
		return
	}
	at := q.Get("at")
	doc, identity, err := s.readDocument(r.Context(), sp, r.PathValue("path"), at, at == "" && sp.Kind == access.Shared, metadata == "true")
	if err != nil {
		fail(w, r, err)
		return
	}
	reply := DocReply{Entry: doc.Entry, Identity: identity}
	switch {
	case metadata == "true" || !doc.Versioned:
	case IsMarkdown(doc.Path) && utf8.Valid(doc.Content):
		text := string(doc.Content)
		reply.Content = &text
	default:
		b64 := base64.StdEncoding.EncodeToString(doc.Content)
		reply.ContentBase64 = &b64
	}
	writeJSON(w, http.StatusOK, reply)
}

func (s *Store) serveRaw(w http.ResponseWriter, r *http.Request, sp access.Space, at, version string) {
	if err := checkVersion(version); err != nil {
		fail(w, r, err)
		return
	}
	entry, f, err := s.open(r.Context(), sp, r.PathValue("path"), at, version)
	if err != nil {
		fail(w, r, err)
		return
	}
	defer f.Close()
	ctype := RawType(entry.Path)
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(entry.Path)}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Cache-Control", "no-store")
	if version != "" {
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	}
	http.ServeContent(w, r, "", time.Time{}, f)
}

func (s *Store) handlePut(w http.ResponseWriter, r *http.Request) {
	sp, ok := space(w, r)
	if !ok {
		return
	}
	who, ok := author(w, r)
	if !ok {
		return
	}
	name := r.PathValue("path")
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt == "application/octet-stream" {
		s.handlePutRaw(w, r, sp, who, name)
		return
	}
	var req struct {
		Content       *string `json:"content"`
		ContentBase64 *string `json:"content_base64"`
		BaseVersion   string  `json:"base_version"`
		Message       string  `json:"message"`
	}
	if !readJSON(w, r, &req, 2*s.limits().LargeFileSize+maxBody) {
		return
	}
	var content []byte
	switch {
	case IsMarkdown(name) && (req.Content == nil || req.ContentBase64 != nil):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "a Markdown document takes its text in content")
		return
	case IsMarkdown(name):
		content = []byte(*req.Content)
	case req.ContentBase64 == nil || req.Content != nil:
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "a file other than Markdown takes its bytes in content_base64")
		return
	default:
		var err error
		if content, err = base64.StdEncoding.DecodeString(*req.ContentBase64); err != nil {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "content_base64 isn't valid base64")
			return
		}
	}
	res, err := s.Put(r.Context(), sp, name, content, req.BaseVersion, who, req.Message)
	if err != nil {
		fail(w, r, err)
		return
	}
	status := http.StatusOK
	if req.BaseVersion == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, res)
}

func (s *Store) handlePutRaw(w http.ResponseWriter, r *http.Request, sp access.Space, who Author, name string) {
	q := r.URL.Query()
	for k := range q {
		if k != "base_version" && k != "message" {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, fmt.Sprintf("unknown parameter %q", k))
			return
		}
	}
	maxFile := s.limits().MaxFileSize
	body := http.MaxBytesReader(w, r.Body, maxFile+1)
	res, err := s.PutFile(r.Context(), sp, name, body, q.Get("base_version"), who, q.Get("message"))
	if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
		err = errorf(apierr.CodeFileTooLarge, apierr.Params{"path": name, "max": maxFile},
			"%w: %s is over %d bytes", ErrTooLarge, name, maxFile)
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	status := http.StatusOK
	if q.Get("base_version") == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, res)
}

func (s *Store) handleMove(w http.ResponseWriter, r *http.Request) {
	sp, ok := space(w, r)
	if !ok {
		return
	}
	who, ok := author(w, r)
	if !ok {
		return
	}
	var req struct {
		To          string `json:"to"`
		BaseVersion string `json:"base_version"`
		Message     string `json:"message"`
	}
	if !readJSON(w, r, &req, maxBody) {
		return
	}
	ctx := r.Context()
	if _, token := auth.TokenFrom(ctx); token {
		ctx = WikiContext(ctx, sp)
	}
	res, err := s.Move(ctx, sp, r.PathValue("path"), req.To, req.BaseVersion, who, req.Message)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Store) handleDelete(w http.ResponseWriter, r *http.Request) {
	sp, ok := space(w, r)
	if !ok {
		return
	}
	who, ok := author(w, r)
	if !ok {
		return
	}
	var req struct {
		BaseVersion string `json:"base_version"`
		Message     string `json:"message"`
	}
	if !readOptionalJSON(w, r, &req, maxBody) {
		return
	}
	res, err := s.Delete(r.Context(), sp, r.PathValue("path"), req.BaseVersion, who, req.Message)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Store) handleHistory(w http.ResponseWriter, r *http.Request) {
	sp, ok := space(w, r)
	if !ok {
		return
	}
	limit, ok := queryLimit(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if r.PathValue("path") == "" {
		ctx = WikiContext(ctx, sp)
	}
	h, err := s.History(ctx, sp, r.PathValue("path"), r.URL.Query().Get("before"), limit)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

func (s *Store) handleRestore(w http.ResponseWriter, r *http.Request) {
	sp, ok := space(w, r)
	if !ok {
		return
	}
	who, ok := author(w, r)
	if !ok {
		return
	}
	var req struct {
		Commit      string `json:"commit"`
		BaseVersion string `json:"base_version"`
		Message     string `json:"message"`
		IfAbsent    bool   `json:"if_absent"`
		DeletedAt   string `json:"deleted_at"`
	}
	if !readJSON(w, r, &req, maxBody) {
		return
	}
	var res Result
	var err error
	if req.DeletedAt != "" {
		if req.BaseVersion != "" {
			fail(w, r, fmt.Errorf("%w: deleted_at cannot be combined with base_version", ErrInvalid))
			return
		}
		res, err = s.RestoreDeleted(r.Context(), sp, r.PathValue("path"), req.Commit, req.DeletedAt, who, req.Message)
	} else if req.IfAbsent {
		if req.BaseVersion != "" {
			fail(w, r, fmt.Errorf("%w: if_absent cannot be combined with base_version", ErrInvalid))
			return
		}
		res, err = s.RestoreAbsent(r.Context(), sp, r.PathValue("path"), req.Commit, who, req.Message)
	} else {
		res, err = s.Restore(r.Context(), sp, r.PathValue("path"), req.Commit, req.BaseVersion, who, req.Message)
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Store) handleRemoveOldVersions(w http.ResponseWriter, r *http.Request) {
	sp, ok := space(w, r)
	if !ok {
		return
	}
	who, ok := author(w, r)
	if !ok {
		return
	}
	var req struct {
		BaseVersion string `json:"base_version"`
	}
	if !readOptionalJSON(w, r, &req, maxBody) {
		return
	}
	name := r.PathValue("path")
	res, err := s.RemoveOldVersions(r.Context(), sp, name, req.BaseVersion, who)
	if err != nil {
		fail(w, r, err)
		return
	}
	u, _ := auth.UserFrom(r.Context())
	slog.InfoContext(r.Context(), "knowledge: an admin removed a file's old versions from history",
		"user_id", u.ID, "workspace_id", sp.WorkspaceID, "space", sp.ID, "path", name, "versions", res.Removed, "commit", res.Commit)
	if res.Removed > 0 && s.audit != nil {
		audit.Log(r.Context(), s.audit, audit.Event{
			Workspace: sp.WorkspaceID, Action: audit.DocumentVersionsRemoved, TargetType: audit.TargetSpace, Target: sp.ID,
			Details: audit.Details{"versions": res.Removed, "freed_bytes": max(res.SizeBefore-res.SizeAfter, 0)},
		})
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Store) handlePreviewRemoval(w http.ResponseWriter, r *http.Request) {
	sp, ok := space(w, r)
	if !ok {
		return
	}
	res, err := s.PreviewRemoval(r.Context(), sp, r.PathValue("path"))
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func space(w http.ResponseWriter, r *http.Request) (access.Space, bool) {
	sp, ok := access.SpaceFrom(r.Context())
	if !ok {
		slog.Error("knowledge: no space on the request: route mounted without RequireSpace", "method", r.Method, "path", r.URL.Path)
		apierr.Internal(w)
		return access.Space{}, false
	}
	if _, token := auth.TokenFrom(r.Context()); token && IsPersonalFile(sp, r.PathValue("path")) {
		fail(w, r, ErrNotFound)
		return access.Space{}, false
	}
	return sp, true
}

func author(w http.ResponseWriter, r *http.Request) (Author, bool) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeNotLoggedIn, "log in first")
		return Author{}, false
	}
	by := Author{Name: u.Name, Email: u.Email}
	if t, ok := auth.TokenFrom(r.Context()); ok {
		by.Agent = auth.TokenAgent(t.Name)
	}
	return by, true
}

func queryLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return 0, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "limit must be a positive number")
		return 0, false
	}
	return n, true
}

func Fail(w http.ResponseWriter, r *http.Request, err error) { fail(w, r, err) }

func fail(w http.ResponseWriter, r *http.Request, err error) {
	refusal, ok := classify(err)
	if !ok {
		if r.Context().Err() != nil {
			return
		}
		slog.Error("knowledge: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		apierr.Internal(w)
		return
	}
	apierr.WriteError(w, refusal)
}

func classify(err error) (*apierr.Error, bool) {
	if refusal := (*apierr.Error)(nil); errors.As(err, &refusal) {
		return refusal, true
	}
	var status int
	var code apierr.Code
	msg := err.Error()
	if refusal, ok := quota.AsAPI(err); ok {
		return refusal, true
	}
	switch {
	case errors.Is(err, ErrInvalid):
		status, code = http.StatusBadRequest, apierr.CodeBadRequest
	case errors.Is(err, access.ErrNotFound):
		status, code, msg = http.StatusNotFound, apierr.CodeSpaceNotFound, access.ErrNotFound.Error()
	case errors.Is(err, ErrNotFound):
		status, code = http.StatusNotFound, apierr.CodeDocNotFound
	case errors.Is(err, ErrReadOnly):
		status, code = http.StatusForbidden, apierr.CodeSpaceReadOnly
	case errors.Is(err, ErrConflict):
		status, code = http.StatusConflict, apierr.CodeDocConflict
	case errors.Is(err, ErrTooLarge):
		status, code = http.StatusRequestEntityTooLarge, apierr.CodeFileTooLarge
	case errors.Is(err, ErrRepoFull):
		status, code = http.StatusInsufficientStorage, apierr.CodeKnowledgeFull
	case errors.Is(err, ErrSecretFound):
		status, code = http.StatusUnprocessableEntity, apierr.CodeUploadSecretFound
	case errors.Is(err, ErrNotKept):
		status, code = http.StatusGone, apierr.CodeDocNotKept
	default:
		return nil, false
	}
	var params apierr.Params
	if c := (*codedError)(nil); errors.As(err, &c) {
		code, params = c.code, c.params
	}
	return apierr.New(status, code, msg, params), true
}

func readJSON(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	return decodeJSON(w, r, v, limit, false)
}

func readOptionalJSON(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	return decodeJSON(w, r, v, limit, true)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any, limit int64, optional bool) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if optional && errors.Is(err, io.EOF) {
		return true
	}
	if err == nil {
		if _, err = dec.Token(); errors.Is(err, io.EOF) {
			return true
		}
		err = errors.New("one object expected")
	}
	if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
		apierr.Write(w, http.StatusRequestEntityTooLarge, apierr.CodeRequestTooLarge,
			fmt.Sprintf("the request body is over %d bytes", limit), apierr.Params{"max": limit})
		return false
	}
	apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		slog.Error("knowledge: encode response", "err", err)
		status, body = http.StatusInternalServerError, []byte(`{"error":"could not encode the response","code":"internal"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}
