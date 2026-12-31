package conversations

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/providers"
)

var (
	ErrChildAccount = errors.New("the owner has not allowed this coding agent account for this delegation")
	ErrChildCoding  = errors.New("child conversations cannot run on a coding agent yet")
)

type ChildAccount struct {
	Account string   `json:"account"`
	CLI     string   `json:"cli"`
	Label   string   `json:"label"`
	Number  int      `json:"number"`
	Login   int64    `json:"-"`
	Models  []string `json:"-"`
}

type ChildAccountList struct {
	Accounts []ChildAccount `json:"accounts" apitypes:"nonnull"`
}

type AllowedChildAccount struct {
	Delegation int64  `json:"delegation"`
	Account    string `json:"account"`
	Message    string `json:"message"`
	ChosenAt   string `json:"chosen_at"`
}

type ChildLogins interface {
	ChildAccounts(ctx context.Context, tx *sql.Tx, workspace, user int64) ([]ChildAccount, error)
}

func (s *Service) SetChildLogins(l ChildLogins) { s.childLogins = l }

const liveChildAccount = `recorded=1 AND joined=0 AND account<>'' AND account_ended=''`

type accountChoice struct {
	account string
	message string
	session func(context.Context, *sql.Tx) error
}

func (s *Service) accountChoice(w http.ResponseWriter, r *http.Request, req messageRequest) (accountChoice, bool) {
	choice := accountChoice{account: req.CodingAccount, message: messageStart(req.Content)}
	if choice.account == "" {
		return choice, true
	}
	if _, bearer := auth.BearerToken(r); bearer {
		apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "session required")
		return choice, false
	}
	if !req.Delegate {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "coding_account needs delegate: choosing an account doesn't allow child conversations")
		return choice, false
	}
	user, _ := caller(r)
	choice.session = func(ctx context.Context, tx *sql.Tx) error {
		accounts := s.assistantAccounts.Load()
		if accounts == nil {
			return ErrChildAccount
		}
		if _, err := accounts.SessionSignIn(ctx, tx, r, user); err != nil {
			return ErrChildAccount
		}
		return nil
	}
	return choice, true
}

const messageStartLength = 80

func messageStart(content string) string {
	text := []rune(strings.Join(strings.Fields(content), " "))
	if len(text) <= messageStartLength {
		return string(text)
	}
	return strings.TrimSpace(string(text[:messageStartLength])) + "…"
}

func (s *Service) reserveAccount(ctx context.Context, tx *sql.Tx, p Principal, request string, fresh bool, choice accountChoice) error {
	if !fresh {
		var chosen string
		if err := tx.QueryRowContext(ctx, `SELECT account FROM conversation_delegations WHERE parent_id=? AND request_id=?`, p.Conversation, request).Scan(&chosen); err != nil {
			return err
		}
		if chosen != choice.account {
			return ErrChildAccount
		}
		return nil
	}
	if choice.account == "" {
		return nil
	}
	if err := choice.session(ctx, tx); err != nil {
		return err
	}
	a, err := s.findChildAccount(ctx, tx, p, choice.account)
	if err != nil {
		return err
	}
	if err := s.permitChildAccount(ctx, tx, p, a); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE conversation_delegations SET account=?,account_login=?,account_message=?,account_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE parent_id=? AND request_id=?`, a.Account, a.Login, choice.message, p.Conversation, request)
	return err
}

func (s *Service) findChildAccount(ctx context.Context, tx *sql.Tx, p Principal, account string) (ChildAccount, error) {
	if s.childLogins == nil {
		return ChildAccount{}, ErrChildAccount
	}
	accounts, err := s.childLogins.ChildAccounts(ctx, tx, p.Workspace, p.User)
	if err != nil {
		return ChildAccount{}, err
	}
	i := slices.IndexFunc(accounts, func(a ChildAccount) bool { return a.Account == account })
	if i < 0 {
		return ChildAccount{}, ErrChildAccount
	}
	return accounts[i], nil
}

func (s *Service) permitChildAccount(ctx context.Context, tx *sql.Tx, p Principal, a ChildAccount) error {
	err := ErrChildAccount
	for _, model := range a.Models {
		err = s.permitChildModel(ctx, tx, p, agentrt.ModelRef{Provider: providers.CLIProviderPrefix + a.CLI, ModelID: model})
		if err == nil || !isPolicyDenied(err) {
			return err
		}
	}
	return err
}

func (s *Service) permitChildModel(ctx context.Context, tx *sql.Tx, p Principal, model agentrt.ModelRef) error {
	if s.policy == nil {
		return agentpolicy.ErrNoPolicy
	}
	policy := agentpolicy.On(s.policy, tx)
	if err := agentpolicy.CheckModel(ctx, policy, p.User, p.Workspace, agentpolicy.SourcePersonalCLI, model.Provider, model.ModelID); err != nil {
		return err
	}
	decision, err := policy.Admit(ctx, agentpolicy.Request{Workspace: p.Workspace, User: p.User, Kind: agentpolicy.KindToolCall, Class: "external"})
	if err != nil {
		return err
	}
	if !decision.Allowed {
		return &agentpolicy.DeniedError{Reason: decision.Reason}
	}
	return nil
}

func (s *Service) mayUseChildAccount(ctx context.Context, tx *sql.Tx, p Principal, delegation int64, model agentrt.ModelRef) error {
	var account string
	var login int64
	err := tx.QueryRowContext(ctx, `SELECT account,account_login FROM conversation_delegations WHERE id=? AND parent_id=? AND `+liveChildAccount, delegation, p.Conversation).Scan(&account, &login)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrChildAccount
	}
	if err != nil {
		return err
	}
	a, err := s.findChildAccount(ctx, tx, p, account)
	if err != nil {
		return err
	}
	if a.Login != login || model.Provider != providers.CLIProviderPrefix+a.CLI || !slices.Contains(a.Models, model.ModelID) {
		return ErrChildAccount
	}
	return s.permitChildModel(ctx, tx, p, model)
}

func (s *Service) keepCodingChild(ctx context.Context, tx *sql.Tx, r *childRun) error {
	if !isCLIProvider(r.start.Model.Provider) || r.state == "stopping" {
		return nil
	}
	var delegation int64
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(delegation,0) FROM conversation_children WHERE id=?`, r.id).Scan(&delegation); err != nil {
		return err
	}
	err := s.mayUseChildAccount(ctx, tx, r.parent, delegation, r.start.Model)
	if errors.Is(err, ErrChildAccount) || isPolicyDenied(err) {
		return r.set(ctx, tx, "stopping")
	}
	return err
}

func (s *Service) recordChildAccount(ctx context.Context, tx *sql.Tx, p Principal, request string) error {
	var id int64
	var account string
	err := tx.QueryRowContext(ctx, `SELECT id,account FROM conversation_delegations WHERE parent_id=? AND request_id=? AND `+liveChildAccount, p.Conversation, request).Scan(&id, &account)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.armChildren(ctx, tx, p.User, p.Workspace); err != nil {
		return err
	}
	return auditChildAccount(ctx, tx, p, audit.ChildAccountChosen, id)
}

func auditChildAccount(ctx context.Context, tx *sql.Tx, p Principal, action string, delegation int64) error {
	return audit.Record(ctx, tx, audit.Event{Workspace: p.Workspace, Actor: p.User, Action: action,
		TargetType: audit.TargetConversation, Target: p.Conversation, Details: audit.Details{"delegation": delegation}})
}

func (s *Service) allowedChildAccounts(ctx context.Context, p Principal) ([]AllowedChildAccount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,account,account_message,account_at FROM conversation_delegations WHERE parent_id=? AND `+liveChildAccount+` ORDER BY id`, p.Conversation)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AllowedChildAccount
	for rows.Next() {
		var a AllowedChildAccount
		if err := rows.Scan(&a.Delegation, &a.Account, &a.Message, &a.ChosenAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Service) handleChildAccounts(w http.ResponseWriter, r *http.Request) {
	if _, bearer := auth.BearerToken(r); bearer {
		apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "session required")
		return
	}
	user, workspace := caller(r)
	list, err := s.offeredChildAccounts(r.Context(), Principal{Workspace: workspace, User: user})
	if err != nil {
		serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, list)
}

func (s *Service) offeredChildAccounts(ctx context.Context, p Principal) (ChildAccountList, error) {
	list := ChildAccountList{Accounts: []ChildAccount{}}
	if s.childLogins == nil || s.childAccess == nil {
		return list, nil
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return list, err
	}
	defer func() { _ = tx.Rollback() }()
	accounts, err := s.childLogins.ChildAccounts(ctx, tx, p.Workspace, p.User)
	if err != nil {
		return list, err
	}
	for _, a := range accounts {
		err := s.permitChildAccount(ctx, tx, p, a)
		if isPolicyDenied(err) {
			continue
		}
		if err != nil {
			return list, err
		}
		list.Accounts = append(list.Accounts, a)
	}
	return list, nil
}

func (s *Service) withdrawChildAccount(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := s.ownedInPath(w, r)
		if !ok {
			return
		}
		var req struct {
			Delegation int64 `json:"delegation"`
		}
		if !apierr.ReadJSON(w, r, &req, maxBody) {
			return
		}
		p := principalOf(r, c)
		done, err := a.InSession(w, r, func(ctx context.Context, tx *sql.Tx, _ int64) error {
			res, err := tx.ExecContext(ctx, `UPDATE conversation_delegations SET account_ended='owner' WHERE id=? AND parent_id=? AND `+liveChildAccount+`
 AND EXISTS (SELECT 1 FROM conversations WHERE id=parent_id AND owner_id=? AND workspace_id=? AND agent_id=?)`, req.Delegation, p.Conversation, p.User, p.Workspace, p.AgentConversation)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return errors.Join(err, ErrChildAccount)
			}
			if s.sched != nil {
				if err := s.armChildren(ctx, tx, p.User, p.Workspace); err != nil {
					return err
				}
			}
			return auditChildAccount(ctx, tx, p, audit.ChildAccountWithdrawn, req.Delegation)
		})
		if err != nil {
			if !refuseChildAccount(w, err) {
				serverError(w, r, err)
			}
			return
		}
		if !done {
			return
		}
		if s.sched != nil {
			s.sched.Wake()
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func refuseChildAccount(w http.ResponseWriter, err error) bool {
	if errors.Is(err, ErrChildAccount) {
		apierr.Write(w, http.StatusConflict, apierr.CodeChildAccountUnavailable, "this coding agent account isn't available for child conversations")
		return true
	}
	return answerDefiniteRefusal(w, err)
}
