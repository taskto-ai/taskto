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

var fileSourcesRefusal = &Refusal{Status: http.StatusForbidden, Code: apierr.CodeConversationFileSourcesPrivate,
	Message: "file sources are off in a conversation that anyone else can read: their text is private to the person who connected them"}

var browserRefusal = &Refusal{Status: http.StatusForbidden, Code: apierr.CodeConversationBrowserPrivate,
	Message: "the personal browser can't be read in a conversation that anyone else can read: its pages are private to the person who is signed in"}

type sharingHeld struct{}

func (s *Service) holdSharing(ctx context.Context, conversation int64) (context.Context, func(), error) {
	if held, _ := ctx.Value(sharingHeld{}).(int64); held == conversation {
		return ctx, func() {}, nil
	}
	holdCtx, stop := context.WithTimeout(ctx, holdWait)
	release, err := s.o.Gate.Use(holdCtx, conversation)
	stop()
	if err != nil {
		return ctx, nil, &Refusal{Status: http.StatusServiceUnavailable, Message: "the conversation is changing who can use it: try again shortly"}
	}
	return context.WithValue(ctx, sharingHeld{}, conversation), release, nil
}

type ownerOnlyPolicy struct {
	refusal *Refusal
	marks   bool
	account bool
}

func ownerOnlyPolicyOf(name string, args json.RawMessage) *ownerOnlyPolicy {
	switch {
	case name == "list_file_sources":
		return &ownerOnlyPolicy{refusal: fileSourcesRefusal}
	case conversations.IsFileSourceTool(name):
		return &ownerOnlyPolicy{refusal: fileSourcesRefusal, marks: true}
	case conversations.IsAccountTool(name):
		return &ownerOnlyPolicy{refusal: accountToolsRefusal, marks: true, account: true}
	case conversations.IsBrowserPageTool(name) && conversations.UsesPersonalBrowser(args):
		return &ownerOnlyPolicy{refusal: browserRefusal, marks: true}
	}
	return nil
}

func (s *Service) callOwnerOnly(ctx context.Context, c Caller, name string, args json.RawMessage, policy *ownerOnlyPolicy, granted Rechecker) (Content, error) {
	ctx, release, err := s.holdSharing(ctx, c.Conversation)
	if err != nil {
		return Content{}, err
	}
	defer release()
	ctx, reads := withFileReads(ctx)
	ctx, checks := withReleaseChecks(ctx)
	k := &call{Caller: c}
	if err := s.stillPrivate(ctx, k, policy.refusal); err != nil {
		return Content{}, s.refusal(ctx, name, err)
	}
	content, err := s.callContent(ctx, c, name, args)
	if err != nil {
		return Content{}, err
	}
	if err := s.commitOwnerOnly(ctx, k, policy, checks); err != nil {
		return Content{}, s.refusal(ctx, name, err)
	}
	if err := recheck(ctx, granted); err != nil {
		return Content{}, s.refusal(ctx, name, err)
	}
	recorded, err := conversations.RecordFileReads(ctx, s.o.DB, conversations.Principal{Conversation: c.Conversation, Workspace: c.Workspace, User: c.User}, reads.list...)
	if err != nil {
		return Content{}, s.refusal(ctx, name, err)
	}
	if !recorded {
		return Content{}, s.refusal(ctx, name, policy.refusal)
	}
	return content, nil
}

func (s *Service) commitOwnerOnly(ctx context.Context, c *call, policy *ownerOnlyPolicy, checks *releaseChecks) error {
	if !policy.marks {
		return s.stillPrivate(ctx, c, policy.refusal)
	}
	p := conversations.Principal{Conversation: c.Conversation, Workspace: c.Workspace, User: c.User}
	var marked bool
	var err error
	if policy.account {
		marked, err = conversations.MarkAccountContent(ctx, s.o.DB, p, checks.hold)
	} else {
		marked, err = conversations.MarkOwnerOnly(ctx, s.o.DB, p)
	}
	if err != nil {
		return err
	}
	if !marked {
		return policy.refusal
	}
	return nil
}

func (s *Service) stillPrivate(ctx context.Context, c *call, refused *Refusal) error {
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
	if sourced, ok := s.o.FileService.(sourcedFileTools); ok {
		result, err := sourced.SearchFilesSourced(ctx, c.Workspace, a.Integration, c.User, a.Query, a.Scope, a.Page)
		if err != nil {
			return nil, err
		}
		return map[string]any{"items": result.Items, "next": result.Next}, nil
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
	var content string
	var provenance *integrations.FileProvenance
	var hasText bool
	if sourced, ok := s.o.FileService.(sourcedFileTools); ok {
		read, err := sourced.ReadFileSourced(ctx, c.Workspace, id, c.User, parts[2])
		if err != nil {
			return nil, err
		}
		content, provenance, hasText = read.Text, &read.FileProvenance, read.HasText
	} else if content, err = s.o.FileService.ReadFile(ctx, c.Workspace, id, c.User, parts[2]); err != nil {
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
	if provenance != nil {
		out["ref"], out["source"], out["modifiedAt"], out["retrievedAt"] = provenance.Ref, provenance.Source, provenance.ModifiedAt, provenance.RetrievedAt
		if hasText {
			noteFileRead(ctx, *provenance)
		}
	}
	return out, nil
}

type fileReadsKey struct{}

type fileReads struct {
	list []conversations.ConversationFileRead
}

func withFileReads(ctx context.Context) (context.Context, *fileReads) {
	reads := &fileReads{}
	return context.WithValue(ctx, fileReadsKey{}, reads), reads
}

func noteFileRead(ctx context.Context, p integrations.FileProvenance) {
	if reads, ok := ctx.Value(fileReadsKey{}).(*fileReads); ok {
		reads.list = append(reads.list, conversations.ConversationFileRead{Ref: p.Ref, Source: p.Source, ModifiedAt: p.ModifiedAt, RetrievedAt: p.RetrievedAt})
	}
}
