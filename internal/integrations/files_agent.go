package integrations

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
)

type FileSource struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (s *Service) FileSources(ctx context.Context, workspace, user int64) ([]FileSource, error) {
	var records []record
	err := s.store.read(ctx, func(tx *sql.Tx) error { var e error; records, e = s.store.load(ctx, tx, workspace, 0); return e })
	if err != nil {
		return nil, err
	}
	out := []FileSource{}
	for _, rec := range records {
		if _, err := s.fileAccess(ctx, workspace, rec.ID, user, 0, 0, nil); err != nil {
			if errors.Is(err, errNotFound) {
				continue
			}
			return nil, err
		}
		err := s.store.read(ctx, func(tx *sql.Tx) error {
			c, e := s.store.connectionOf(ctx, tx, workspace, rec.ID, user)
			if e != nil {
				return e
			}
			if c.state != connectionActive {
				return errConnectionNotFound
			}
			return nil
		})
		if errors.Is(err, errConnectionNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		current, err := s.fileAccess(ctx, workspace, rec.ID, user, 0, 0, nil)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, FileSource{current.ID, current.DisplayName})
	}
	return out, nil
}

func fileAgentError(err error) error {
	switch {
	case errors.Is(err, errConnectionNotFound):
		return apierr.New(http.StatusNotFound, apierr.CodeFilesNotConnected, "files connection not found")
	case errors.Is(err, errFileNotFound):
		return apierr.New(http.StatusNotFound, apierr.CodeFilesItemNotFound, "file not found")
	case errors.Is(err, errFileTooLarge):
		return apierr.New(http.StatusRequestEntityTooLarge, apierr.CodeFilesTooLarge, "file too large")
	case errors.Is(err, errFileRefused):
		return apierr.New(http.StatusBadGateway, apierr.CodeIntegrationProviderRefused, "file request refused")
	case errors.Is(err, errNotFound):
		return apierr.New(http.StatusNotFound, apierr.CodeIntegrationNotFound, "integration not found")
	default:
		return err
	}
}

func (s *Service) fileReader(ctx context.Context, workspace, integration, user int64) (FilesProvider, *Client, *fileCall, error) {
	rec, err := s.fileAccess(ctx, workspace, integration, user, 0, 0, nil)
	if err != nil {
		return nil, nil, nil, fileAgentError(err)
	}
	call, err := s.newFileCall(ctx, workspace, integration, user)
	if err != nil {
		return nil, nil, nil, fileAgentError(err)
	}
	return filesProvider(rec.Provider), s.Client(Lookup(rec.Provider), rec.Settings, s.clientOpts...), call, nil
}

func (s *Service) SearchFiles(ctx context.Context, workspace, integration, user int64, query, page string) (FileList, error) {
	return s.SearchFilesScope(ctx, workspace, integration, user, query, "", page)
}

func (s *Service) SearchFilesScope(ctx context.Context, workspace, integration, user int64, query, scope, page string) (FileList, error) {
	if len(page) > filesSearchPageLimit(scope) {
		return FileList{}, fileAgentError(errFileRefused)
	}
	reader, client, call, err := s.fileReader(ctx, workspace, integration, user)
	if err != nil {
		return FileList{}, err
	}
	var list FileList
	err = call.do(ctx, func(token string) (e error) {
		list, e = searchFiles(ctx, reader, client, token, query, scope, page)
		return e
	})
	if err != nil {
		return FileList{}, fileAgentError(err)
	}
	if _, err = s.fileAccess(ctx, workspace, integration, user, 0, call.source.id, call.sealed); err != nil {
		return FileList{}, fileAgentError(err)
	}
	if page == "" {
		s.countFile(ctx, workspace, user, reader.ID(), FileUseSearch)
	}
	return list, nil
}

func (s *Service) ReadFile(ctx context.Context, workspace, integration, user int64, id string) (string, error) {
	read, err := s.ReadFileSourced(ctx, workspace, integration, user, id)
	return read.Text, err
}

func (s *Service) ReadFileSourced(ctx context.Context, workspace, integration, user int64, id string) (FileRead, error) {
	reader, client, call, err := s.fileReader(ctx, workspace, integration, user)
	if err != nil {
		return FileRead{}, err
	}
	var meta FileItem
	err = call.do(ctx, func(token string) (e error) {
		meta, e = reader.Item(ctx, client, token, id)
		return e
	})
	if err != nil {
		return FileRead{}, fileAgentError(err)
	}
	if meta.MimeType == "application/pdf" || meta.MimeType == "application/vnd.google-apps.presentation" {
		rec, err := s.fileAccess(ctx, workspace, integration, user, 0, call.source.id, call.sealed)
		if err != nil {
			return FileRead{}, fileAgentError(err)
		}
		s.countFile(ctx, workspace, user, reader.ID(), FileUseRead)
		return FileRead{Text: "This file is a PDF: ask the person to export it as text.", FileProvenance: s.provenance(rec, meta)}, nil
	}
	var content FileContent
	err = call.do(ctx, func(token string) (e error) {
		content, e = reader.Content(ctx, client, token, id, 200<<10)
		return e
	})
	if err != nil {
		return FileRead{}, fileAgentError(err)
	}
	rec, err := s.fileAccess(ctx, workspace, integration, user, 0, call.source.id, call.sealed)
	if err != nil {
		return FileRead{}, fileAgentError(err)
	}
	if content.MimeType != "application/pdf" && (!strings.HasPrefix(content.MimeType, "text/") || !utf8.Valid(content.Data)) {
		return FileRead{}, fileAgentError(errFileRefused)
	}
	s.countFile(ctx, workspace, user, reader.ID(), FileUseRead)
	if content.MimeType == "application/pdf" {
		return FileRead{Text: "This file is a PDF: ask the person to export it as text.", FileProvenance: s.provenance(rec, content.Item)}, nil
	}
	return FileRead{Text: string(content.Data), HasText: true, FileProvenance: s.provenance(rec, content.Item)}, nil
}
