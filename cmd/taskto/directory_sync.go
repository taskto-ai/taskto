package main

import (
	"database/sql"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/directory"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/serverkey"
)

func directorySync(cfg config.Config, sqlDB *sql.DB, key *serverkey.Key, sch *schedule.Service) (*directory.Service, error) {
	google, err := directory.NewGoogle(cfg.IntegrationEgressPolicy(), directory.DefaultEndpoints)
	if err != nil {
		return nil, err
	}
	svc := directory.New(sqlDB, key, google)
	if err := svc.Attach(sch); err != nil {
		return nil, err
	}
	return svc, nil
}
