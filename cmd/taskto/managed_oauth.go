package main

import (
	"fmt"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/integrations"
	"taskto.ai/taskto/internal/oauthbrokerclient"
)

func integrationOptions(cfg config.Config) (integrations.Options, error) {
	opts := integrations.Options{PublicURL: cfg.PublicURL, Egress: integrationEgress(cfg)}
	if cfg.ManagedOAuthURL == "" {
		return opts, nil
	}
	broker, err := oauthbrokerclient.New(cfg.ManagedOAuthURL, *opts.Egress)
	if err != nil {
		return integrations.Options{}, fmt.Errorf("the managed sign-in broker address is not usable: want an https origin")
	}
	opts.ManagedBroker, opts.ManagedRefresher = broker, broker
	return opts, nil
}
