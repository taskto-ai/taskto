package main

import (
	"context"
	"net/http"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/mcpserver"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/serverkey"
)

var activateNodeTools = enableNodeTools

func enableNodeTools(cli *cliaccounts.Service, computers *nodes.Service, tools *agenttools.Service, key *serverkey.Key) bool {
	if computers == nil || key == nil || cli.Mode() == "off" {
		return false
	}
	cli.SetNodeTools(key)
	cli.SetNodeSpaceGate(tools.KeptOffComputers)
	cli.SetNodes(computers)
	cli.StartStopReaper()
	server := mcpserver.ForNodes(version, tools)
	computers.SetTools(func(ctx context.Context, node int64, token string) (http.Handler, error) {
		admit, err := cli.NodeTools(ctx, node, token)
		if err != nil {
			return nil, err
		}
		return server.Bind(mcpserver.NodeAdmit(admit)), nil
	})
	computers.SetApprovals(cli.ServeNodeApprovals())
	return true
}
