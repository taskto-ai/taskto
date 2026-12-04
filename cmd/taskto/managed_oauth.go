package main

import (
	"database/sql"
	"fmt"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/integrations"
	"taskto.ai/taskto/internal/managedcred"
	"taskto.ai/taskto/internal/oauthbrokerclient"
	"taskto.ai/taskto/internal/serverkey"
)

func integrationOptions(cfg config.Config, db *sql.DB, key *serverkey.Key) (integrations.Options, *managedcred.Store, error) {
	opts := integrations.Options{PublicURL: cfg.PublicURL, Egress: integrationEgress(cfg)}
	if cfg.ManagedOAuthURL == "" {
		return opts, nil, nil
	}
	credential := managedcred.New(db, key, cfg.ManagedOAuthURL)
	broker, err := oauthbrokerclient.New(cfg.ManagedOAuthURL, *opts.Egress, credential.Credential)
	if err != nil {
		return integrations.Options{}, nil, fmt.Errorf("the managed sign-in broker address is not usable: want an https origin")
	}
	opts.ManagedBroker, opts.ManagedRefresher = broker, broker
	return opts, credential, nil
}
