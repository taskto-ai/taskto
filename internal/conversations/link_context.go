package conversations

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	skipUnavailable = "unavailable"
	skipTooLarge    = "too_large"

	maxLinkedBytes      = 24 << 10
	maxLinkedTotalBytes = 48 << 10
	minLinkedBytes      = 1 << 10
	maxEntryData        = 4096
	maxProviderName     = 64
	providerRoom        = 512

	lineCutMarker = "… [line cut]"
)

type LinkSkip struct {
	Conversation int64  `json:"conversation"`
	Reason       string `json:"reason"`
}

type attachedConversation struct {
	Conversation int64  `json:"conversation"`
	Title        string `json:"title"`

	text      string
	ownerOnly bool
}

type inputData struct {
	SuggestedBy int64                  `json:"suggested_by,omitempty"`
	Suggestion  int64                  `json:"suggestion,omitempty"`
	V           int                    `json:"v"`
	Author      int64                  `json:"author"`
	Provider    string                 `json:"provider,omitempty"`
	Text        string                 `json:"text,omitempty"`
	Attached    []attachedConversation `json:"attached,omitempty"`
	Files       []FileRef              `json:"files,omitempty"`
	Cited       bool                   `json:"cited,omitempty"`
	Private     bool                   `json:"private,omitempty"`
	Plain       bool                   `json:"plain,omitempty"`
}

func tail(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := len(text) - limit
	kept := text[cut:]
	if text[cut-1] == '\n' {
		return kept
	}
	if i := strings.IndexByte(kept, '\n'); i >= 0 && i+1 < len(kept) {
		return kept[i+1:]
	}
	return cutLine(text, limit)
}

func cutLine(text string, limit int) string {
	line := strings.TrimRight(text, "\n")
	line = line[strings.LastIndexByte(line, '\n')+1:]
	room := max(0, limit-len(lineCutMarker))
	if room >= len(line) {
		return line
	}
	for room > 0 && !utf8.RuneStart(line[room]) {
		room--
	}
	return line[:room] + lineCutMarker
}

func (s *Service) readLinked(ctx context.Context, workspace, user, id int64) (attachedConversation, bool, error) {
	c, err := s.reach(ctx, workspace, user, id)
	if err != nil || c.Role != RoleOwner {
		return attachedConversation{}, false, nil
	}
	waitCtx, cancel := context.WithTimeout(ctx, s.linkWait)
	defer cancel()
	text, err := s.Transcript(waitCtx, c.agentID)
	if err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "conversations: a linked conversation's transcript could not be read", "conversation", id, "err", err)
	}
	again, err := s.reach(ctx, workspace, user, id)
	if err != nil || again.Role != RoleOwner || again.agentID != c.agentID {
		return attachedConversation{}, false, nil
	}
	held, err := HoldsAccountContent(ctx, s.db, id)
	if err != nil {
		return attachedConversation{}, false, err
	}
	if held {
		return attachedConversation{}, false, errAccountLink
	}
	if strings.TrimSpace(text) == "" {
		return attachedConversation{}, false, nil
	}
	return attachedConversation{Conversation: id, Title: again.Title, text: text, ownerOnly: s.countsAsOwnerOnly(ctx, again)}, true, nil
}

func (s *Service) countsAsOwnerOnly(ctx context.Context, c Conversation) bool {
	pending, marked, err := s.legacyState(ctx, c.ID)
	if err != nil || !pending || marked {
		return marked || err != nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.linkWait)
	defer cancel()
	rt, err := s.transcriptRuntime(ctx)
	if err != nil {
		return true
	}
	held, err := s.heldWithoutWriting(ctx, rt, c)
	return held || err != nil
}

func (s *Service) attach(ctx context.Context, workspace, user, current int64, content string) ([]attachedConversation, []LinkSkip, error) {
	ids := s.linkedIn(content, workspace, current)
	if len(ids) == 0 {
		return nil, nil, nil
	}
	if s.othersCanRead(ctx, current) {
		return nil, unavailableAll(ids), nil
	}
	var attached []attachedConversation
	var skipped []LinkSkip
	budget := maxLinkedTotalBytes
	for _, id := range ids {
		a, ok, err := s.readLinked(ctx, workspace, user, id)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			skipped = append(skipped, LinkSkip{Conversation: id, Reason: skipUnavailable})
			continue
		}
		if budget < minLinkedBytes {
			skipped = append(skipped, LinkSkip{Conversation: id, Reason: skipTooLarge})
			continue
		}
		a.text = tail(a.text, min(maxLinkedBytes, budget))
		budget -= len(a.text)
		attached = append(attached, a)
	}
	if len(attached) > 0 && s.othersCanRead(ctx, current) {
		return nil, unavailableAll(ids), nil
	}
	return attached, skipped, nil
}

func (s *Service) othersCanRead(ctx context.Context, current int64) bool {
	others, err := s.hasOtherPeople(ctx, current)
	return err != nil || others
}

func unavailableAll(ids []int64) []LinkSkip {
	skipped := make([]LinkSkip, 0, len(ids))
	for _, id := range ids {
		skipped = append(skipped, LinkSkip{Conversation: id, Reason: skipUnavailable})
	}
	return skipped
}

func withContext(typed string, attached []attachedConversation) string {
	var b strings.Builder
	b.WriteString(typed)
	for _, a := range attached {
		title := strings.NewReplacer(`"`, `'`, "\n", " ", "\r", " ").Replace(a.Title)
		fmt.Fprintf(&b, "\n\n---\nContext from the conversation \"%s\" (%d), as the person attached it:\n%s", title, a.Conversation, strings.TrimRight(a.text, "\n"))
	}
	return b.String()
}

func (s *Service) messageWithLinks(ctx context.Context, workspace, user, current int64, typed string) (string, json.RawMessage, []LinkSkip, bool, error) {
	var attached []attachedConversation
	var skipped []LinkSkip
	if probe := probeFrom(ctx); probe == nil || !probe.plain {
		var err error
		if attached, skipped, err = s.attach(ctx, workspace, user, current, typed); err != nil {
			return "", nil, nil, false, err
		}
	}
	data, err := json.Marshal(inputData{V: 1, Author: user})
	if err != nil || len(attached) == 0 {
		return typed, data, skipped, false, err
	}
	withText, err := json.Marshal(inputData{V: 1, Author: user, Text: typed, Attached: attached})
	if err != nil {
		return "", nil, nil, false, err
	}
	if len(withText) > maxEntryData-providerRoom {
		for _, a := range attached {
			skipped = append(skipped, LinkSkip{Conversation: a.Conversation, Reason: skipTooLarge})
		}
		return typed, data, skipped, false, nil
	}
	ownerOnly := slices.ContainsFunc(attached, func(a attachedConversation) bool { return a.ownerOnly })
	return withContext(typed, attached), withText, skipped, ownerOnly, nil
}

func withProvider(data json.RawMessage, provider string) (json.RawMessage, error) {
	if provider == "" || len(provider) > maxProviderName {
		return data, nil
	}
	var in inputData
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, err
	}
	in.Provider = provider
	return json.Marshal(in)
}
