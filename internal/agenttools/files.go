package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/integrations"
)

func (s *Service) ownFileSources(tool func(context.Context, *call, json.RawMessage) (any, error)) func(context.Context, *call, json.RawMessage) (any, error) {
	return func(ctx context.Context, c *call, args json.RawMessage) (any, error) {
		if err := s.fileSourcesPrivate(ctx, c); err != nil {
			return nil, err
		}
		result, err := tool(ctx, c, args)
		if err != nil {
			return nil, err
		}
		if err := s.fileSourcesPrivate(ctx, c); err != nil {
			return nil, err
		}
		return result, nil
	}
}

func (s *Service) fileSourcesPrivate(ctx context.Context, c *call) error {
	if c.Conversation == 0 {
		return nil
	}
	refused := &Refusal{Status: http.StatusForbidden, Code: apierr.CodeConversationFileSourcesPrivate,
		Message: "file sources are off in a conversation that anyone else can read: their text is private to the person who connected them"}
	p, err := conversations.PrivatePrincipalOf(ctx, s.o.DB, c.Conversation)
	if errors.Is(err, conversations.ErrInactive) || (err == nil && (c.Workspace != p.Workspace || c.User != p.User)) {
		return refused
	}
	return err
}

func (s *Service) listFileSources(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct{}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if s.o.FileService == nil {
		return nil, errNotFound
	}
	sources, err := s.o.FileService.FileSources(ctx, c.Workspace, c.User)
	return map[string]any{"sources": sources}, err
}
func (s *Service) searchFiles(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		Integration int64  `json:"integration"`
		Query       string `json:"query"`
		Scope       string `json:"scope"`
		Page        string `json:"page"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if s.o.FileService == nil {
		return nil, errNotFound
	}
	if a.Integration == 0 {
		sources, err := s.o.FileService.FileSources(ctx, c.Workspace, c.User)
		if err != nil {
			return nil, err
		}
		if len(sources) != 1 {
			return nil, invalidf("specify an integration from list_file_sources")
		}
		a.Integration = sources[0].ID
	}
	var result integrations.FileList
	var err error
	if a.Scope == "" {
		result, err = s.o.FileService.SearchFiles(ctx, c.Workspace, a.Integration, c.User, a.Query, a.Page)
	} else if scoped, ok := s.o.FileService.(scopedFileTools); ok {
		result, err = scoped.SearchFilesScope(ctx, c.Workspace, a.Integration, c.User, a.Query, a.Scope, a.Page)
	} else {
		return nil, invalidf("file search scope is not supported")
	}
	if err != nil {
		return nil, err
	}
	type searchItem struct {
		integrations.FileItem
		Ref string `json:"ref"`
	}
	items := make([]searchItem, 0, len(result.Items))
	prefix := "drive:" + strconv.FormatInt(a.Integration, 10) + ":"
	for _, item := range result.Items {
		items = append(items, searchItem{FileItem: item, Ref: prefix + item.ID})
	}
	return map[string]any{"items": items, "next": result.Next}, nil
}
func (s *Service) readFile(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		Ref    string `json:"ref"`
		Offset int    `json:"offset"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if s.o.FileService == nil {
		return nil, errNotFound
	}
	parts := strings.SplitN(a.Ref, ":", 3)
	if len(parts) != 3 || parts[0] != "drive" || parts[2] == "" {
		return nil, invalidf("invalid file reference")
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != parts[1] {
		return nil, invalidf("invalid file reference")
	}
	content, err := s.o.FileService.ReadFile(ctx, c.Workspace, id, c.User, parts[2])
	if err != nil {
		return nil, err
	}
	if a.Offset < 0 || a.Offset > len(content) || (a.Offset < len(content) && !utf8.RuneStart(content[a.Offset])) {
		return nil, invalidf("invalid offset")
	}
	part, more := cut(content[a.Offset:], 8<<10)
	out := map[string]any{"content": part}
	if more {
		out["next_offset"] = a.Offset + len(part)
	}
	return out, nil
}
