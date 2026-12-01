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
	case errors.Is(err, errDriveNotFound):
		return apierr.New(http.StatusNotFound, apierr.CodeFilesItemNotFound, "file not found")
	case errors.Is(err, errDriveTooLarge):
		return apierr.New(http.StatusRequestEntityTooLarge, apierr.CodeFilesTooLarge, "file too large")
	case errors.Is(err, errDriveRefused):
		return apierr.New(http.StatusBadGateway, apierr.CodeIntegrationProviderRefused, "file request refused")
	case errors.Is(err, errNotFound):
		return apierr.New(http.StatusNotFound, apierr.CodeIntegrationNotFound, "integration not found")
	default:
		return err
	}
}

func (s *Service) fileReader(ctx context.Context, workspace, integration, user int64) (driveReader, *connectionSource, []byte, error) {
	rec, err := s.fileAccess(ctx, workspace, integration, user, 0, 0, nil)
	if err != nil {
		return driveReader{}, nil, nil, fileAgentError(err)
	}
	source, err := s.connectionTokenSource(ctx, workspace, integration, user)
	if err != nil {
		return driveReader{}, nil, nil, fileAgentError(err)
	}
	token, sealed, err := source.tokenWithSeal()
	if err != nil {
		return driveReader{}, nil, nil, fileAgentError(err)
	}
	return driveReader{client: s.Client(Lookup(rec.Provider), rec.Settings, s.clientOpts...), token: token.AccessToken}, source, sealed, nil
}

func (s *Service) SearchFiles(ctx context.Context, workspace, integration, user int64, query, page string) (FileList, error) {
	if len(page) > 2048 {
		return FileList{}, fileAgentError(errDriveRefused)
	}
	reader, source, sealed, err := s.fileReader(ctx, workspace, integration, user)
	if err != nil {
		return FileList{}, err
	}
	list, err := reader.search(ctx, query, page)
	if err != nil {
		return FileList{}, fileAgentError(err)
	}
	if _, err = s.fileAccess(ctx, workspace, integration, user, 0, source.id, sealed); err != nil {
		return FileList{}, fileAgentError(err)
	}
	if len(list.Files) > 100 || len(list.Next) > 2048 {
		return FileList{}, fileAgentError(errDriveRefused)
	}
	out := FileList{Items: []FileItem{}, Next: list.Next}
	for _, f := range list.Files {
		item, ok := fileItem(f)
		if !ok {
			return FileList{}, fileAgentError(errDriveRefused)
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

func (s *Service) ReadFile(ctx context.Context, workspace, integration, user int64, id string) (string, error) {
	reader, source, sealed, err := s.fileReader(ctx, workspace, integration, user)
	if err != nil {
		return "", err
	}
	meta, err := reader.metadata(ctx, id)
	if err != nil {
		return "", fileAgentError(err)
	}
	if meta.MimeType == "application/pdf" || meta.MimeType == "application/vnd.google-apps.presentation" {
		if _, err = s.fileAccess(ctx, workspace, integration, user, 0, source.id, sealed); err != nil {
			return "", fileAgentError(err)
		}
		return "This file is a PDF: ask the person to export it as text.", nil
	}
	_, b, mime, err := reader.content(ctx, id, 200<<10)
	if err != nil {
		return "", fileAgentError(err)
	}
	if _, err = s.fileAccess(ctx, workspace, integration, user, 0, source.id, sealed); err != nil {
		return "", fileAgentError(err)
	}
	if mime == "application/pdf" {
		return "This file is a PDF: ask the person to export it as text.", nil
	}
	if !strings.HasPrefix(mime, "text/") || !utf8.Valid(b) {
		return "", fileAgentError(errDriveRefused)
	}
	return string(b), nil
}
