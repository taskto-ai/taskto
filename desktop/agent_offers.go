package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/egress"
)

type agentOffer string

const (
	offersNoServer    agentOffer = "no_server"
	offersAgents      agentOffer = "ready"
	offersNone        agentOffer = "none"
	offersUnreachable agentOffer = "unreachable"
)

func agentsOffered(server string) agentOffer {
	if !strings.HasPrefix(server, "https://") {
		return offersNone
	}
	client := egress.Any.Client(offersWait)
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), offersWait)
	defer cancel()
	return offerFrom(server, func(path string) (string, []byte) { return fetch(ctx, client, server+path) })
}

func offerFrom(server string, get func(path string) (string, []byte)) agentOffer {
	kind, body := get("/.well-known/oauth-protected-resource" + agentEntryRoute)
	if kind == "application/json" && isAgentResource(server, body) {
		return offersAgents
	}
	kind, body = get("/healthz")
	if kind == "application/json" && isTasktoHealth(body) {
		return offersNone
	}
	return offersUnreachable
}

func isAgentResource(server string, body []byte) bool {
	var said struct {
		Resource string   `json:"resource"`
		Servers  []string `json:"authorization_servers"`
	}
	return json.Unmarshal(body, &said) == nil && said.Resource == agentAddress(server) && slices.Equal(said.Servers, []string{server})
}
