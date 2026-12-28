package auth

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

type AssistantGrant struct {
	Host        string `json:"host"`
	Open        string `json:"open"`
	Change      bool   `json:"change"`
	Files       bool   `json:"files"`
	Routines    bool   `json:"routines"`
	Shared      bool   `json:"shared"`
	Skills      bool   `json:"skills,omitempty"`
	Questions   bool   `json:"questions,omitempty"`
	TurnFiles   bool   `json:"turn_files,omitempty"`
	Attach      bool   `json:"attach,omitempty"`
	CLI         string `json:"cli,omitempty"`
	CLIAccounts bool   `json:"cli_accounts,omitempty"`
	Waiting     bool   `json:"waiting,omitempty"`
	Load        bool   `json:"load,omitempty"`
	WriteDocs   bool   `json:"write_docs,omitempty"`
	Boards      bool   `json:"boards,omitempty"`
	Apps        bool   `json:"apps,omitempty"`
}

func (g *AssistantGrant) Scan(value any) error {
	raw, ok := value.(string)
	if !ok {
		return ErrTokenInvalid
	}
	return json.Unmarshal([]byte(raw), g)
}

func (g *AssistantGrant) Value() (driver.Value, error) {
	if g == nil {
		return nil, nil
	}
	raw, err := json.Marshal(g)
	return string(raw), err
}

var hostLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
var errAssistantAdmin = errors.New("automatic dispatch requires a workspace admin")
var errAssistantOperator = errors.New("reading the server's load is for an assistant of the server's operator, in the workspace the server was set up with")

func (g *AssistantGrant) valid(w http.ResponseWriter) bool {
	if g == nil {
		return true
	}
	name, port, hasPort := strings.Cut(g.Host, ":")
	ok := len(name) <= 253
	if hasPort {
		_, err := strconv.ParseUint(port, 10, 16)
		ok = ok && name != "" && err == nil && port[0] != '+'
	}
	if name != "" {
		for _, label := range strings.Split(name, ".") {
			ok = ok && hostLabel.MatchString(label)
		}
	}
	if !ok || (g.Open != "blocked" && g.Open != "ask" && g.Open != "automatic") {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "invalid assistant host or open mode")
		return false
	}
	if g.TurnFiles && !g.Files {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "turn_files needs files")
		return false
	}
	if g.Attach && !g.TurnFiles {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "attach needs turn_files")
		return false
	}
	if g.CLI == "off" {
		g.CLI = ""
	}
	if g.CLI != "" && g.CLI != "ask" {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "cli must be off or ask")
		return false
	}
	if g.CLIAccounts && g.CLI != "ask" {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "cli_accounts needs cli to be ask")
		return false
	}
	return true
}

func (g *AssistantGrant) Attaches() bool {
	return g != nil && g.Attach && g.TurnFiles && g.Files
}

func (g *AssistantGrant) authorize(ctx context.Context, tx *sql.Tx, workspace, user int64) error {
	if g == nil {
		return nil
	}
	var role Role
	err := tx.QueryRowContext(ctx, `SELECT m.role FROM memberships m JOIN users u ON u.id=m.user_id
 WHERE m.workspace_id=? AND m.user_id=? AND u.disabled_at IS NULL`, workspace, user).Scan(&role)
	if err != nil {
		return err
	}
	if g.Open == "automatic" && role != RoleAdmin {
		return errAssistantAdmin
	}
	if g.Load {
		ok, err := operatesFrom(ctx, tx, workspace, user)
		if err != nil {
			return err
		}
		if !ok {
			return errAssistantOperator
		}
	}
	return nil
}

func (g *AssistantGrant) offeredOnConsent() bool { return !g.Load && !g.AsksForCLI() }

func operatesFrom(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, workspace, user int64) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships m JOIN workspaces w ON w.id = m.workspace_id
		WHERE m.workspace_id = ? AND m.user_id = ? AND m.role = ? AND w.is_setup = 1)`, workspace, user, RoleAdmin).Scan(&ok)
	return ok, err
}

func (c AssistantClient) Operates(ctx context.Context) (bool, error) {
	return operatesFrom(ctx, c.Accounts.db, c.Token.WorkspaceID, c.User)
}

func (g *AssistantGrant) details(read bool) audit.Details {
	d := audit.Details{"read_conversations": read}
	if g != nil {
		d["open"], d["change"], d["files"], d["routines"], d["shared"] = g.Open, g.Change, g.Files, g.Routines, g.Shared
		d["skills"], d["questions"], d["turn_files"], d["attach"] = g.Skills, g.Questions, g.TurnFiles, g.Attach
		d["waiting"], d["load"] = g.Waiting, g.Load
		d["write_docs"], d["boards"], d["apps"] = g.WriteDocs, g.Boards, g.Apps
		d["cli"], d["propose_accounts"] = "off", g.CLIAccounts
		if g.AsksForCLI() {
			d["cli"] = "ask"
		}
	}
	return d
}

func (g *AssistantGrant) AsksForCLI() bool { return g != nil && g.CLI == "ask" }

func (g *AssistantGrant) ProposesAccounts() bool {
	return g.AsksForCLI() && g.CLIAccounts && g.Open != "blocked"
}

type AssistantClient struct {
	Accounts *Service
	User     int64
	Token    Token
}

func (c AssistantClient) Check(ctx context.Context, tx *sql.Tx) error {
	var q interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	} = c.Accounts.db
	if tx != nil {
		q = tx
	}
	t := c.Token
	var allowed bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 `+liveToken+`
 AND t.id=? AND t.workspace_id=? AND t.user_id=? AND t.scope_revision=? AND t.read_conversations=? AND t.file_tools=?
 AND t.assistant IS ? AND (coalesce(json_extract(t.assistant,'$.open'),'') <> 'automatic' OR EXISTS
 (SELECT 1 FROM memberships m WHERE m.workspace_id=t.workspace_id AND m.user_id=t.user_id AND m.role='admin')))`,
		append(c.Accounts.liveTokenArgs(c.Accounts.now()), t.ID, t.WorkspaceID, c.User, t.ScopeRevision, t.ReadConversations, t.FileTools, t.Assistant)...).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrTokenInvalid
	}
	return nil
}
