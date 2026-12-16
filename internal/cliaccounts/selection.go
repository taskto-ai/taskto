package cliaccounts

import (
	"context"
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
	return r, s.candidateOn(ctx, p, r, s.availability(ctx)), nil
}

func (s *Service) CanSelect(ctx context.Context, p conversations.Principal, provider, selection string) (bool, error) {
	cli, ok := strings.CutPrefix(provider, cliProviderPrefix)
	if !ok {
		return false, nil
	}
	_, allowed, err := s.selectedRow(ctx, p, cliworker.CLI(cli), selection)
	return allowed, err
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
	if req.Account == "" {
		return s.decide(ctx, p, req.CLI)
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
