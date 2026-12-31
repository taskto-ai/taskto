package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/suspension"
)

type sendProbeKey struct{}

type SendTarget struct {
	Provider string
	Account  string
}

type sendProbe struct {
	guard func(context.Context, SendTarget) error
	plain bool
	err   error
}

func probeFrom(ctx context.Context) *sendProbe {
	probe, _ := ctx.Value(sendProbeKey{}).(*sendProbe)
	return probe
}

type SendFailure struct {
	Status int
	Code   string
}

func (e *SendFailure) Error() string {
	return "conversations: the message was refused with status " + strconv.Itoa(e.Status) + " " + e.Code
}

const captureLimit = 8 << 10

type captured struct {
	header http.Header
	status int
	body   []byte
}

func (c *captured) Header() http.Header { return c.header }

func (c *captured) WriteHeader(status int) {
	if c.status == 0 {
		c.status = status
	}
}

func (c *captured) Write(p []byte) (int, error) {
	c.WriteHeader(http.StatusOK)
	if room := captureLimit - len(c.body); room > 0 {
		c.body = append(c.body, p[:min(len(p), room)]...)
	}
	return len(p), nil
}

func (s *Service) callerOf(ctx context.Context, owner, workspace int64) (auth.User, auth.Membership, error) {
	var u auth.User
	var m auth.Membership
	err := s.db.QueryRowContext(ctx, `SELECT u.id, u.email, u.name, m.workspace_id, w.name, m.role, w.locale
		FROM users u JOIN memberships m ON m.user_id = u.id JOIN workspaces w ON w.id = m.workspace_id
		WHERE u.id = ? AND m.workspace_id = ? AND u.disabled_at IS NULL AND `+suspension.NotSuspendedSQL(`m.workspace_id`), owner, workspace).
		Scan(&u.ID, &u.Email, &u.Name, &m.WorkspaceID, &m.WorkspaceName, &m.Role, &m.Locale)
	if errors.Is(err, sql.ErrNoRows) {
		return u, m, errNotFound
	}
	return u, m, err
}

func (s *Service) SendForOwner(ctx context.Context, owner, workspace, conversation int64, content, requestID string, guard func(context.Context, SendTarget) error) error {
	return s.sendFor(ctx, owner, workspace, conversation, content, requestID, guard, false)
}

func (s *Service) SendPlainForOwner(ctx context.Context, owner, workspace, conversation int64, content, requestID string, guard func(context.Context, SendTarget) error) error {
	return s.sendFor(ctx, owner, workspace, conversation, content, requestID, guard, true)
}

func (s *Service) sendFor(ctx context.Context, owner, workspace, conversation int64, content, requestID string, guard func(context.Context, SendTarget) error, plain bool) error {
	user, member, err := s.callerOf(ctx, owner, workspace)
	if err != nil {
		return &SendFailure{Status: http.StatusNotFound, Code: "conversation_not_found"}
	}
	probe := &sendProbe{guard: guard, plain: plain}
	ctx = context.WithValue(auth.WithCaller(ctx, user, member), sendProbeKey{}, probe)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	if err != nil {
		return err
	}
	out := &captured{header: http.Header{}}
	s.SendOwned(out, r, conversation, content, requestID)
	if probe.err != nil {
		return probe.err
	}
	switch {
	case out.status == 0 || out.status/100 == 2:
		return nil
	case out.status/100 == 4 && out.status != http.StatusTooManyRequests:
		var body struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(out.body, &body)
		return &SendFailure{Status: out.status, Code: body.Code}
	}
	return fmt.Errorf("conversations: sending a message for its owner answered status %d", out.status)
}

const NodeOfflineMessage = "your computer is offline: open it and try again"

var ErrNotOfflineFailure = errors.New("conversations: the entry is not a failed message to an offline computer")

type offlinePage struct {
	Entries []struct {
		ID   int64 `json:"id"`
		Data struct {
			SuggestedBy int64 `json:"suggested_by"`
			Plain       bool  `json:"plain"`
		} `json:"data"`
		Model []struct {
			Role         string          `json:"role"`
			Content      json.RawMessage `json:"content"`
			StopReason   string          `json:"stopReason"`
			ErrorMessage string          `json:"errorMessage"`
		} `json:"model"`
	} `json:"entries"`
}

func (s *Service) OfflineMessage(ctx context.Context, owner, workspace, conversation, entry int64) (string, error) {
	c, err := s.reach(ctx, workspace, owner, conversation)
	if err != nil {
		return "", err
	}
	if c.Role != RoleOwner {
		return "", errNotFound
	}
	if s.agent == nil {
		return "", fmt.Errorf("%w: the agent runtime is off", ErrNoTranscript)
	}
	rt, err := s.exportRuntime(ctx)
	if err != nil {
		return "", err
	}
	callCtx, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	last, err := s.offlineEntries(callCtx, rt, c.agentID, 0, 1)
	if err != nil {
		return "", err
	}
	if len(last.Entries) != 1 || last.Entries[0].ID != entry {
		return "", ErrNotOfflineFailure
	}
	page, err := s.offlineEntries(callCtx, rt, c.agentID, entry+1, offlineLook)
	if err != nil {
		return "", err
	}
	if err := s.stillSame(ctx, c); err != nil {
		return "", err
	}
	failed, text := false, ""
	for _, e := range page.Entries {
		if e.ID == entry {
			for _, m := range e.Model {
				if m.Role == "assistant" && m.StopReason == "error" && (m.ErrorMessage == "" || strings.Contains(m.ErrorMessage, NodeOfflineMessage)) {
					failed = true
				}
			}
		}
	}
	if !failed {
		return "", ErrNotOfflineFailure
	}
	newest := int64(-1)
	for _, e := range page.Entries {
		if e.ID >= entry || e.ID <= newest {
			continue
		}
		for _, m := range e.Model {
			if m.Role == "user" {
				newest, text = e.ID, textOfMessage(m.Content)
				if e.Data.SuggestedBy != 0 || e.Data.Plain {
					text = ""
				}
			}
		}
	}
	if strings.TrimSpace(text) == "" {
		return "", ErrNotOfflineFailure
	}
	return text, nil
}

const offlineLook = 16

func (s *Service) offlineEntries(ctx context.Context, rt Runtime, agent, before int64, limit int) (offlinePage, error) {
	raw, err := rt.Entries(ctx, agent, before, limit)
	if err != nil {
		if ctx.Err() != nil {
			return offlinePage{}, ctx.Err()
		}
		return offlinePage{}, fmt.Errorf("%w: %w", ErrNoTranscript, err)
	}
	var page offlinePage
	if err := json.Unmarshal(raw, &page); err != nil {
		return offlinePage{}, fmt.Errorf("%w: %w", ErrNoTranscript, err)
	}
	return page, nil
}

func textOfMessage(content json.RawMessage) string {
	var plain string
	if json.Unmarshal(content, &plain) == nil {
		return plain
	}
	return textOf(content)
}
