package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/suspension"
)

var ErrAssistantCLIBusy = apierr.New(http.StatusConflict, apierr.CodeAssistantCLIBusy, "another coding CLI turn this assistant started is still running: wait for it to finish")

type AssistantCLIs interface {
	AdmitAssistantCLI(ctx context.Context, p Principal, model agentrt.ModelRef, starting bool) error
	AssistantAccounts(ctx context.Context, p Principal) ([]AssistantAccount, error)
}

type assistantCLIs struct {
	admit      AssistantCLIs
	capability func(Principal) string
	accounts   *auth.Service
	known      chan struct{}
	once       sync.Once
}

func (c *assistantCLIs) ready(a *auth.Service) {
	c.once.Do(func() {
		c.accounts = a
		close(c.known)
	})
}

const assistantAccountsWait = 20 * time.Second

func (c *assistantCLIs) accountsNow(ctx context.Context) (*auth.Service, error) {
	wait, cancel := context.WithTimeout(ctx, assistantAccountsWait)
	defer cancel()
	select {
	case <-c.known:
		return c.accounts, nil
	case <-wait.Done():
		return nil, ErrInactive
	}
}

func (s *Service) SetAssistantCLIs(admit AssistantCLIs, capability func(Principal) string) {
	s.assistantCLIs.admit, s.assistantCLIs.capability = admit, capability
}

func assistantCLI(provider string) string {
	name, ok := strings.CutPrefix(provider, providers.CLIProviderPrefix)
	if !ok || !cliworker.CLI(name).AsksFirst() {
		return ""
	}
	return name
}

func asksForCLIs(g *auth.AssistantGrant) bool { return g.AsksForCLI() && g.Open != "blocked" }

func (s *Service) AssistantCLIPrincipal(ctx context.Context, id int64) (Principal, error) {
	accounts, err := s.assistantCLIs.accountsNow(ctx)
	if err != nil {
		return Principal{}, err
	}
	p := Principal{Conversation: id}
	a := auth.AssistantClient{Accounts: accounts}
	t := &a.Token
	err = s.db.QueryRowContext(ctx, `SELECT c.agent_id,c.workspace_id,c.owner_id,a.accepted_cli,t.id,t.scope_revision,t.read_conversations,t.file_tools,t.assistant
 FROM assistant_starts a JOIN conversations c ON c.id=a.conversation_id
 JOIN access_tokens t ON t.id=a.token_id AND t.scope_revision=a.revision AND t.user_id=c.owner_id AND t.workspace_id=c.workspace_id
 WHERE a.conversation_id=? AND a.accepted_cli IS NOT NULL AND a.concluded=0 AND a.state IN ('starting','started')
 AND c.tools_held=1 AND c.archived_at IS NULL AND c.trashed_at IS NULL AND `+suspension.NotSuspendedSQL(`c.workspace_id`)+`
 AND NOT EXISTS(SELECT 1 FROM conversation_members m WHERE m.conversation_id=c.id)`, id).
		Scan(&p.AgentConversation, &p.Workspace, &p.User, &p.Assistant.CLI, &t.ID, &t.ScopeRevision, &t.ReadConversations, &t.FileTools, &t.Assistant)
	if errors.Is(err, sql.ErrNoRows) {
		return Principal{}, ErrInactive
	}
	if err != nil {
		return Principal{}, err
	}
	a.User, t.WorkspaceID = p.User, p.Workspace
	if !asksForCLIs(t.Assistant) {
		return Principal{}, ErrInactive
	}
	if err := a.Check(ctx, nil); errors.Is(err, auth.ErrTokenInvalid) {
		return Principal{}, ErrInactive
	} else if err != nil {
		return Principal{}, err
	}
	p.Assistant.Token, p.Assistant.Revision = t.ID, t.ScopeRevision
	return p, nil
}

func (s *Service) admitAssistantCLI(ctx context.Context, a auth.AssistantClient, p AssistantPrompt) error {
	cli := assistantCLI(p.Provider)
	if cli == "" || !asksForCLIs(a.Token.Assistant) || s.assistantCLIs.admit == nil {
		return ErrAssistantRequest
	}
	who := Principal{Workspace: a.Token.WorkspaceID, User: a.User, Assistant: AssistantCLITurn{CLI: cli, Token: a.Token.ID, Revision: a.Token.ScopeRevision}}
	return s.assistantCLIs.admit.AdmitAssistantCLI(ctx, who, p.ref(), false)
}

func (s *Service) assistantCLIInput(ctx context.Context, a auth.AssistantClient, id int64, model agentrt.ModelRef, in *agentrt.Input) error {
	if s.assistantCLIs.admit == nil || s.assistantCLIs.capability == nil {
		return ErrModelUnknown
	}
	p, err := s.AssistantCLIPrincipal(ctx, id)
	if err != nil {
		return err
	}
	want := AssistantCLITurn{CLI: assistantCLI(model.Provider), Token: a.Token.ID, Revision: a.Token.ScopeRevision}
	if p.User != a.User || p.Assistant != want {
		return ErrGone
	}
	if err := s.assistantCLIs.admit.AdmitAssistantCLI(ctx, p, model, true); err != nil {
		return err
	}
	if in.DeniedClasses, err = s.deniedToolClasses(ctx, p.Workspace); err != nil {
		return err
	}
	data, err := json.Marshal(inputData{V: 1, Author: a.User, Provider: model.Provider, Plain: true})
	if err != nil {
		return err
	}
	in.Entry = &agentrt.InputEntry{Kind: inputKind, Data: data}
	in.OfferedTools, in.Capability = nil, s.assistantCLIs.capability(p)
	return nil
}

func (s *Service) lockAssistantCLIs(ctx context.Context, token int64) (func(), error) {
	return s.lockOrigin(ctx, "assistant-cli:"+strconv.FormatInt(token, 10))
}

func (s *Service) assistantCLIsIdle(ctx context.Context, rt Runtime, token, except int64) error {
	last, err := s.lastSentCLIs(ctx, token, except)
	if err != nil {
		return err
	}
	for _, agent := range last {
		busy, err := rt.Busy(ctx, agent)
		var gone *agentrt.StatusError
		if errors.As(err, &gone) && gone.Code == http.StatusNotFound {
			continue
		}
		if err != nil {
			return err
		}
		if busy {
			return ErrAssistantCLIBusy
		}
	}
	return nil
}

func (s *Service) lastSentCLIs(ctx context.Context, token, except int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.agent_id FROM assistant_starts a JOIN conversations c ON c.id=a.conversation_id AND c.tools_held=1
 WHERE a.token_id=?1 AND a.accepted_cli IS NOT NULL AND a.state='started' AND a.conversation_id<>?2
 AND (a.submission IS NULL OR a.submission=(SELECT max(submission) FROM assistant_starts WHERE token_id=?1 AND accepted_cli IS NOT NULL))`, token, except)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var agent int64
		if err := rows.Scan(&agent); err != nil {
			return nil, err
		}
		out = append(out, agent)
	}
	return out, rows.Err()
}

func (s *Service) refuseAssistantAllowAll(w http.ResponseWriter, r *http.Request, id int64) bool {
	var held bool
	err := s.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM assistant_starts a JOIN conversations c ON c.id=a.conversation_id
 WHERE c.id=? AND c.tools_held=1 AND a.accepted_cli IS NOT NULL)`, id).Scan(&held)
	if err != nil {
		serverError(w, r, err)
		return true
	}
	if held {
		apierr.Write(w, http.StatusConflict, apierr.CodeAssistantAsksOnly, "a connected assistant writes in this conversation, so its coding CLI always asks: send a message yourself to take it over first")
	}
	return held
}

func writeAssistantCLIRefusal(w http.ResponseWriter, err error) bool {
	var refused *apierr.Error
	if errors.As(err, &refused) {
		apierr.WriteError(w, refused)
		return true
	}
	return answerDefiniteRefusal(w, err)
}
