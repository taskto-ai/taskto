package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/auth"
)

type sendProbeKey struct{}

type sendProbe struct {
	guard func(context.Context) error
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
		WHERE u.id = ? AND m.workspace_id = ? AND u.disabled_at IS NULL`, owner, workspace).
		Scan(&u.ID, &u.Email, &u.Name, &m.WorkspaceID, &m.WorkspaceName, &m.Role, &m.Locale)
	if errors.Is(err, sql.ErrNoRows) {
		return u, m, errNotFound
	}
	return u, m, err
}

func (s *Service) SendForOwner(ctx context.Context, owner, workspace, conversation int64, content, requestID string, guard func(context.Context) error) error {
	user, member, err := s.callerOf(ctx, owner, workspace)
	if err != nil {
		return &SendFailure{Status: http.StatusNotFound, Code: "conversation_not_found"}
	}
	probe := &sendProbe{guard: guard}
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
