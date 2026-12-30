package vault

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/integrations"
	"taskto.ai/taskto/internal/serverkey"
)

type Connectors struct {
	db     *sql.DB
	key    *serverkey.Key
	client *http.Client
	read   resolver
}

func NewConnectors(db *sql.DB, key *serverkey.Key, policy egress.Policy, workerMode string) *Connectors {
	var read resolver
	if workerMode == "container" {
		read = onePassword
	}
	exclusions := egress.HardExclusions()
	exclusions.Match = func(ip netip.Addr) bool { return egress.Special(ip) != "" || egress.OwnAddress(ip) }
	transport := policy.WithExclusions(exclusions).Transport(nil)
	transport.Proxy = nil
	transport.DisableKeepAlives = true
	transport.MaxResponseHeaderBytes = 32 << 10
	return &Connectors{read: read, db: db, key: key, client: &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type Action struct {
	Name        string
	answers     bool
	id, version int64
	owner       conversations.Principal
	service     *Connectors
}

const granted = ` FROM workspace_keys k JOIN workspace_key_users g ON g.workspace_id=k.workspace_id AND g.key_id=k.id
 WHERE k.workspace_id=? AND g.user_id=? AND k.endpoint<>''`

func (s *Connectors) List(ctx context.Context, workspace, user, conversation int64) []Action {
	if s == nil || s.db == nil || s.key == nil || conversation <= 0 {
		return nil
	}
	owner, err := conversations.PrivatePrincipalOf(ctx, s.db, conversation)
	if err != nil || owner.User != user || owner.Workspace != workspace {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT k.id,k.version,k.name,k.answer_pin IS NOT NULL"+granted+" ORDER BY k.id", workspace, user)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var actions []Action
	for rows.Next() {
		a := Action{service: s, owner: owner}
		var name string
		if rows.Scan(&a.id, &a.version, &name, &a.answers) != nil || !validLabel(name) {
			return nil
		}
		a.Name = fmt.Sprintf("team_%d_%s", a.id, name)
		if a.answers {
			a.Name = fmt.Sprintf("team_answer_%d_%s", a.id, name)
		}
		actions = append(actions, a)
	}
	if rows.Err() != nil {
		return nil
	}
	return actions
}

func (a Action) current(ctx context.Context) bool {
	p, err := conversations.PrivatePrincipalOf(ctx, a.service.db, a.owner.Conversation)
	if err != nil || p != a.owner {
		return false
	}
	var ok bool
	err = a.service.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1"+granted+" AND k.id=? AND k.version=?)", p.Workspace, p.User, a.id, a.version).Scan(&ok)
	return err == nil && ok
}

type invocation struct {
	binding
	secret   integrations.Secret
	session  integrations.Secret
	protocol string
	client   *http.Client
	allowed  func() bool
	content  []json.RawMessage
}

func (a Action) Run(ctx context.Context, args json.RawMessage, live func() bool) bool {
	_, ok := a.RunWithAnswer(ctx, args, live)
	return ok
}

func (a Action) Answers() bool { return a.answers }

func (a Action) RunWithAnswer(ctx context.Context, args json.RawMessage, live func() bool) (string, bool) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	args = bytes.TrimSpace(args)
	if len(args) == 0 || len(args) > 16<<10 || args[0] != '{' || !json.Valid(args) {
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	s := a.service
	inv := invocation{client: s.client, allowed: func() bool { return ctx.Err() == nil && live() && a.current(ctx) }}
	if !inv.allowed() {
		return "", false
	}
	var sealed, pin []byte
	err := s.db.QueryRowContext(ctx, "SELECT k.name,k.endpoint,k.tool,k.header,k.source,k.sealed,k.answer_pin"+granted+" AND k.id=? AND k.version=?", a.owner.Workspace, a.owner.User, a.id, a.version).Scan(&inv.Name, &inv.Endpoint, &inv.Tool, &inv.Header, &inv.Source, &sealed, &pin)
	if err != nil || !inv.valid() {
		return "", false
	}
	raw, err := s.key.Open(sealed, inv.associated(a.owner.Workspace))
	if err != nil {
		return "", false
	}
	if !inv.allowed() {
		return "", false
	}
	inv.secret = connectorValue(ctx, inv.Source, raw, s.read)
	if !headerValue(inv.secret.Reveal()) || accountPattern.MatchString(inv.secret.Reveal()) {
		return "", false
	}
	if !a.matches(ctx, pin, inv.secret) {
		return "", false
	}
	init := map[string]any{"protocolVersion": "2025-06-18", "capabilities": struct{}{}, "clientInfo": map[string]string{"name": "taskto", "version": "1"}}
	ok := inv.post(ctx, 1, "initialize", init) && inv.post(ctx, 0, "notifications/initialized", nil) && inv.post(ctx, 2, "tools/call", map[string]any{"name": inv.Tool, "arguments": args})

	if !ok || !a.answers {
		return "", ok
	}
	answer, ok := connectorText(a.Name, inv.content, inv.secret)
	if !ok || !inv.allowed() {
		return "", false
	}
	marked, err := conversations.MarkOwnerOnly(ctx, s.db, a.owner)
	if err != nil || !marked || !inv.allowed() {
		return "", false
	}
	return answer, true
}

func (i *invocation) post(ctx context.Context, id int, method string, params any) bool {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if id > 0 {
		msg["id"] = id
		msg["params"] = params
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, i.Endpoint, bytes.NewReader(body))
	if err != nil || !i.allowed() {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if i.Header == "bearer" {
		req.Header.Set("Authorization", "Bearer "+i.secret.Reveal())
	} else {
		req.Header.Set("X-API-Key", i.secret.Reveal())
	}
	if i.session != "" {
		req.Header.Set("Mcp-Session-Id", i.session.Reveal())
	}
	if i.protocol != "" {
		req.Header.Set("Mcp-Protocol-Version", i.protocol)
	}
	res, err := i.client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if id == 0 {
		return res.StatusCode == http.StatusAccepted || res.StatusCode == http.StatusNoContent
	}
	if res.StatusCode != http.StatusOK {
		return false
	}
	if id == 1 {
		if session := res.Header.Get("Mcp-Session-Id"); session != "" {
			if !headerValue(session) || len(session) > 512 {
				return false
			}
			i.session = integrations.Secret(session)
		}
	}
	media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil {
		return false
	}
	reply, ok := response(res.Body, media, id)
	if !ok {
		return false
	}
	if id == 1 {
		switch reply.Protocol {
		case "2025-03-26", "2025-06-18":
			i.protocol = reply.Protocol
			return true
		}
		return false
	}
	i.content = reply.Content
	return !reply.IsError && reply.Content != nil
}

type result struct {
	Protocol string            `json:"protocolVersion"`
	IsError  bool              `json:"isError"`
	Content  []json.RawMessage `json:"content"`
}

func response(body io.Reader, media string, id int) (result, bool) {
	const limit = 256 << 10
	reader := io.LimitReader(body, limit+1)
	parse := func(data []byte) (result, bool) {
		var reply struct {
			Version string          `json:"jsonrpc"`
			ID      int             `json:"id"`
			Error   json.RawMessage `json:"error"`
			Result  *result         `json:"result"`
		}
		if len(data) > limit || json.Unmarshal(data, &reply) != nil || reply.Version != "2.0" || reply.ID != id || reply.Error != nil || reply.Result == nil {
			return result{}, false
		}
		return *reply.Result, true
	}
	switch media {
	case "application/json":
		data, err := io.ReadAll(reader)
		if err == nil {
			return parse(data)
		}
	case "text/event-stream":
		lines := bufio.NewScanner(reader)
		lines.Buffer(nil, limit)
		var data strings.Builder
		for lines.Scan() {
			if line := lines.Text(); line == "" {
				if reply, ok := parse([]byte(data.String())); ok {
					return reply, true
				}
				data.Reset()
			} else if text, ok := strings.CutPrefix(line, "data:"); ok {
				data.WriteString(text)
				data.WriteByte('\n')
			}
		}
	}
	return result{}, false
}
