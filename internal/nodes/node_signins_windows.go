package nodes

import (
	"context"
	"errors"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodereport"
)

var errSignInsUnread = errors.New("the pairing record can't be read")

func NodeSignIns(ctx context.Context, state *NodeState) (nodereport.SignIns, error) {
	return nodeSignIns(ctx, state, cliworker.WindowsNode{State: state.Path, Program: findCLI("claude"), Codex: findCLI("codex"), Grok: findCLI("grok")})
}

func nodeSignIns(ctx context.Context, state *NodeState, node cliworker.WindowsNode) (nodereport.SignIns, error) {
	record, paired := state.store().load()
	return signInsOf(ctx, node.Installed, func(ctx context.Context, cli cliworker.CLI, number int) (bool, error) {
		switch paired {
		case recordPaired:
			return node.SignedIn(ctx, record.account, cli, number)
		case recordUnpaired:
			return false, nil
		}
		return false, errSignInsUnread
	}), nil
}
