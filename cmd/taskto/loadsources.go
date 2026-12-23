package main

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"taskto.ai/taskto/internal/agentbrowser"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/hostmetrics"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/live"
	"taskto.ai/taskto/internal/loadgauges"
	"taskto.ai/taskto/internal/loadstats"
	"taskto.ai/taskto/internal/schedule"
)

var errNotInThisProcess = errors.New("the figure is not kept in this process")

var errNoWorker = errors.New("there is no CLI worker or agent browser to read")

type loadSourceParts struct {
	db       *sql.DB
	dataDir  string
	jobs     *schedule.Service
	convs    *conversations.Service
	cli      *cliaccounts.Service
	hub      *live.Hub
	browsers *agentbrowser.Service
	host     *hostmetrics.Sampler
	turns    *instancelimits.Counter
}

func wireLoadSources(load *loadstats.Stats, p loadSourceParts) {
	load.SetSources(loadSources(p))
}

func loadSources(p loadSourceParts) loadstats.Sources {
	return loadstats.Sources{
		Queues: loadgauges.Queues(p.db, func() []string {
			kinds := p.jobs.Kinds()
			names := make([]string, len(kinds))
			for i, k := range kinds {
				names[i] = string(k)
			}
			return names
		}),
		Turns: func(context.Context, time.Time) (loadstats.Turns, error) {
			c, ok := p.convs.Gate().Counts()
			if !ok {
				return loadstats.Turns{}, errNotInThisProcess
			}
			return loadstats.Turns{Running: c.Holding, Queued: c.Waiting}, nil
		},
		AgentTurns: func(context.Context, time.Time) (loadstats.AgentTurns, error) {
			return loadstats.AgentTurns{Running: int64(p.turns.Held()), Max: int64(p.turns.Limit())}, nil
		},
		CLITurns: func(ctx context.Context, _ time.Time) (loadstats.CLITurns, error) {
			o, ok, err := p.cli.TurnOccupancy(ctx)
			if err != nil {
				return loadstats.CLITurns{}, err
			}
			if !ok {
				return loadstats.CLITurns{}, errNoWorker
			}
			return loadstats.CLITurns{
				Running: int64(o.Running), Waiting: int64(o.Waiting), MaxTurns: int64(o.MaxTurns),
				MaxTurnsPerPerson: int64(o.MaxPerUser), BusiestPerson: int64(o.BusiestPerson),
			}, nil
		},
		Streams: func(context.Context, time.Time) (loadstats.Streams, error) {
			c := p.hub.Counts()
			return loadstats.Streams{Open: c.Open, Topics: c.Topics, Refused: c.Refused, MaxPerPerson: c.MaxPerUser}, nil
		},
		ConversationStreams: func(context.Context, time.Time) (loadstats.ConversationStreams, error) {
			c := p.convs.StreamCounts()
			return loadstats.ConversationStreams{Open: c.Open, BusiestPerson: c.BusiestPerson, MaxPerPerson: c.MaxPerPerson}, nil
		},
		Browsers: func(ctx context.Context, _ time.Time) (loadstats.Browsers, error) {
			running, limit, ok, err := p.browsers.Occupancy(ctx)
			if err != nil {
				return loadstats.Browsers{}, err
			}
			if !ok {
				return loadstats.Browsers{}, errNoWorker
			}
			return loadstats.Browsers{Running: int64(running), Max: int64(limit)}, nil
		},
		Backup: loadgauges.Backup(p.dataDir),
		Host:   loadgauges.Host(p.host.Source()),
	}
}
