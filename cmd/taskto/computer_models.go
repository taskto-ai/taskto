package main

import (
	"database/sql"
	"net/http"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/computermodels"
	"taskto.ai/taskto/internal/providers"
)

type computerModelsOf struct {
	list  providers.Computers
	calls computermodels.Computers
}

func (c computerModelsOf) route(db *sql.DB, tools *agenttools.Service, policy agentpolicy.Admitter) http.Handler {
	return computermodels.New(computermodels.Options{DB: db, Authorize: tools.Authorize, Policy: policy, Computers: c.calls})
}
