package auth

import (
	"context"
	"errors"
	"slices"
)

var errTokenReauth = errors.New("giving an access token wider permissions needs your password")

type heldScope struct {
	readConversations, fileTools, appControl bool
	assistant                                *AssistantGrant
}

func (h heldScope) widenedBy(readConversations bool, fileTools, appControl *bool, grant *AssistantGrant) bool {
	asked := func(b *bool) bool { return b != nil && *b }
	return readConversations && !h.readConversations ||
		asked(fileTools) && !h.fileTools ||
		asked(appControl) && !h.appControl ||
		grant.widens(h.assistant)
}

func (h heldScope) keptBy(readConversations bool, fileTools, appControl *bool, grant *AssistantGrant) bool {
	same := func(asked *bool, held bool) bool { return asked == nil || *asked == held }
	return readConversations == h.readConversations && same(fileTools, h.fileTools) && same(appControl, h.appControl) &&
		(grant == nil || h.assistant != nil && *grant == *h.assistant)
}

var plainTokenHolds = AssistantGrant{Open: "blocked", Files: true, WriteDocs: true, Boards: true, Apps: true}

func (g *AssistantGrant) widens(held *AssistantGrant) bool {
	if g == nil {
		return false
	}
	if held == nil {
		held = &plainTokenHolds
	}
	if openRank(g.Open) > openRank(held.Open) || g.AsksForCLI() && !held.AsksForCLI() {
		return true
	}
	before := held.switches()
	for i, on := range g.switches() {
		if on && !before[i] {
			return true
		}
	}
	return false
}

func openRank(open string) int {
	return slices.Index([]string{"blocked", "ask", "automatic"}, open)
}

func (g *AssistantGrant) switches() []bool {
	return []bool{g.Change, g.Files, g.Routines, g.Shared, g.Skills, g.Questions, g.TurnFiles, g.Attach,
		g.CLIAccounts, g.Waiting, g.Load, g.WriteDocs, g.Boards, g.Apps}
}

func (s *Service) hasPassword(ctx context.Context, user int64) bool {
	var has bool
	err := s.db.QueryRowContext(ctx, `SELECT password_hash <> '' FROM users WHERE id = ?`, user).Scan(&has)
	return err != nil || has
}
