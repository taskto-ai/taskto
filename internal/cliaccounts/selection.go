package cliaccounts

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

func (r row) selection() string {
	if r.state != Connected || r.ref.cli == cliworker.OpenCode || r.generation <= 0 {
		return ""
	}
	return r.ref.handle() + "." + strconv.FormatInt(r.generation, 10)
}

func (s *Service) selectedRow(ctx context.Context, p conversations.Principal, cli cliworker.CLI, selection string) (row, bool, error) {
	handle, _, _ := strings.Cut(selection, ".")
	a, ok := parseHandle(handle)
	if !ok || a.cli != cli || cli == cliworker.OpenCode || selection == "" {
		return row{}, false, nil
	}
	mode, err := s.modeOf(ctx, p.Workspace, p.User)
	if err != nil || !mode.usesOwn() {
		return row{}, false, err
	}
	r, found, err := s.load(ctx, p.User, a)
	if err != nil || !found || r.selection() != selection {
		return row{}, false, err
	}
	if err := s.Usable(ctx); s.worker == nil || err != nil && (!errors.Is(err, ErrNoBoundary) || r.node == 0) {
		return row{}, false, nil
	}
	return r, s.candidateOn(ctx, p, r, s.availability(ctx)), nil
}

func (s *Service) CanSelect(ctx context.Context, p conversations.Principal, provider, model, selection string) (bool, error) {
	cli, ok := strings.CutPrefix(provider, cliProviderPrefix)
	if !ok || !knownModel(cliworker.CLI(cli), model) {
		return false, nil
	}
	r, allowed, err := s.selectedRow(ctx, p, cliworker.CLI(cli), selection)
	if err != nil || !allowed {
		return false, err
	}
	if err := s.admitChoice(ctx, p.User, p.Workspace, choice{row: r}, cliworker.CLI(cli), model); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) AdmitTurn(ctx context.Context, p conversations.Principal, provider, model, account string) error {
	return s.askTurn(ctx, p, provider, model, account, s.admitChoice)
}

func (s *Service) CheckTurn(ctx context.Context, p conversations.Principal, provider, model, account string) error {
	return s.askTurn(ctx, p, provider, model, account, s.checkChoice)
}

type askChoice func(ctx context.Context, user, workspace int64, c choice, cli cliworker.CLI, model string) error

func (s *Service) askTurn(ctx context.Context, p conversations.Principal, provider, model, account string, ask askChoice) error {
	cli, ok := strings.CutPrefix(provider, cliProviderPrefix)
	if !ok {
		return nil
	}
	d, err := s.turnDecision(ctx, p, turnRequest{CLI: cliworker.CLI(cli), Model: model, Account: account})
	if err != nil || d.refusal != "" || d.login {
		return err
	}
	return ask(ctx, p.User, p.Workspace, d.c, cliworker.CLI(cli), model)
}

func (s *Service) LastAccount(ctx context.Context, p conversations.Principal, provider string) string {
	cli, ok := strings.CutPrefix(provider, cliProviderPrefix)
	if !ok {
		return ""
	}
	last, err := s.lastSession(ctx, p.Conversation)
	if err != nil || last.account == 0 {
		return ""
	}
	r, err := scanRow(s.db.QueryRowContext(ctx, `SELECT `+rowColumns+` FROM cli_accounts WHERE user_id=? AND id=? AND generation=? AND cli=? AND slot IS NOT NULL`, p.User, last.account, last.generation, cli))
	if err != nil {
		return ""
	}
	return r.selection()
}

func (s *Service) turnDecision(ctx context.Context, p conversations.Principal, req turnRequest) (decision, error) {
	if req.ResumeAttempt != "" {
		return s.resumeDecision(ctx, p, req)
	}
	if req.Account == "" {
		plan, err := s.planStart(ctx, p, req.CLI)
		if err != nil {
			return decision{}, err
		}
		return plan.forModel(req.Model), nil
	}
	r, ok, err := s.selectedRow(ctx, p, req.CLI, req.Account)
	if err != nil {
		return decision{}, err
	}
	if !ok {
		return decision{refusal: "the selected account is unavailable: choose another account and try again"}, nil
	}
	return decision{c: choice{row: r}}, nil
}

func (s *Service) loadSelected(ctx context.Context, p conversations.Principal, a ref) (row, bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return row{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	mode, err := modeIn(ctx, tx, p.Workspace, p.User)
	if err != nil || !mode.usesOwn() {
		return row{}, false, err
	}
	r, err := scanRow(tx.QueryRowContext(ctx, `SELECT `+rowColumns+` FROM cli_accounts WHERE user_id = ? AND cli = ? AND slot = ?`, p.User, string(a.cli), a.number()))
	if errors.Is(err, sql.ErrNoRows) {
		return row{}, false, nil
	}
	return r, err == nil, err
}

func (s *Service) selectedState(ctx context.Context, p conversations.Principal, cli cliworker.CLI, selection string) (State, error) {
	handle, generation, _ := strings.Cut(selection, ".")
	a, ok := parseHandle(handle)
	if !ok || a.cli != cli || cli == cliworker.OpenCode {
		return Connected, nil
	}
	r, found, err := s.loadSelected(ctx, p, a)
	if err != nil || !found || strconv.FormatInt(r.generation, 10) != generation {
		return Connected, err
	}
	return r.state, nil
}

func RoutineLogin(ctx context.Context, tx *sql.Tx, workspace, user int64, provider, model, selection string) (int64, bool, error) {
	handle, _, _ := strings.Cut(selection, ".")
	a, ok := parseHandle(handle)
	if !ok || (a.cli != cliworker.Claude && a.cli != cliworker.Codex) || provider != cliProviderPrefix+string(a.cli) || !knownModel(a.cli, model) {
		return 0, false, nil
	}
	mode, err := modeIn(ctx, tx, workspace, user)
	if err != nil || !mode.usesOwn() {
		return 0, false, err
	}
	r, err := scanRow(tx.QueryRowContext(ctx, `SELECT `+rowColumns+` FROM cli_accounts
 WHERE user_id=? AND cli=? AND slot=? AND node_id IS NULL AND shared_account_id IS NULL`, user, a.cli, a.number()))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return r.waitLogin, err == nil && selection != "" && r.selection() == selection, err
}
