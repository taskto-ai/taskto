package integrations

import (
	"context"
	"strconv"
	"time"
)

type FileProvenance struct {
	Ref         string  `json:"ref"`
	Source      string  `json:"source"`
	ModifiedAt  *string `json:"modifiedAt"`
	RetrievedAt string  `json:"retrievedAt"`
}

type SourcedFile struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	MimeType string `json:"mimeType"`
	Kind     string `json:"kind"`
	Size     *int64 `json:"size"`
	WebURL   string `json:"webURL"`
	FileProvenance
}

type SourcedFileList struct {
	Items []SourcedFile `json:"items"`
	Next  string        `json:"next"`
}

type FileRead struct {
	Text    string
	HasText bool
	FileProvenance
}

func FileRef(integration int64, id string) string {
	return "drive:" + strconv.FormatInt(integration, 10) + ":" + id
}

func providerTime(value string) *string {
	if value == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return nil
	}
	out := t.UTC().Format(timeFormat)
	return &out
}

func (s *Service) provenance(rec record, item FileItem) FileProvenance {
	return FileProvenance{
		Ref:         FileRef(rec.ID, item.ID),
		Source:      rec.DisplayName,
		ModifiedAt:  providerTime(item.ModifiedAt),
		RetrievedAt: s.now().UTC().Format(timeFormat),
	}
}

func (s *Service) SearchFilesSourced(ctx context.Context, workspace, integration, user int64, query, scope, page string) (SourcedFileList, error) {
	list, err := s.SearchFilesScope(ctx, workspace, integration, user, query, scope, page)
	if err != nil {
		return SourcedFileList{}, err
	}
	rec, err := s.fileAccess(ctx, workspace, integration, user, 0, 0, nil)
	if err != nil {
		return SourcedFileList{}, fileAgentError(err)
	}
	out := SourcedFileList{Items: make([]SourcedFile, 0, len(list.Items)), Next: list.Next}
	for _, item := range list.Items {
		out.Items = append(out.Items, SourcedFile{
			ID: item.ID, Name: item.Name, MimeType: item.MimeType, Kind: item.Kind, Size: item.Size, WebURL: item.WebURL,
			FileProvenance: s.provenance(rec, item),
		})
	}
	return out, nil
}
