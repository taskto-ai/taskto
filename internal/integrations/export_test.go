package integrations

import (
	"database/sql"
	"testing"
)

type CountsFixture struct {
	Svc                                  *Service
	DB                                   *sql.DB
	Workspace, Owner, Other, Integration int64
	Counts                               func(user int64) map[string]int64
	Probes                               map[string]string
	Logs                                 func() string
	DuringRead                           func(func())
}

func NewCountsFixture(t *testing.T) CountsFixture {
	w := newCountsWorld(t)
	return CountsFixture{
		Svc: w.e.svc, DB: w.e.db, Workspace: w.ws, Owner: w.owner.id, Other: w.other.id, Integration: w.integration,
		Counts: w.counts, Probes: probes(w.integration), Logs: w.e.logs.String,
		DuringRead: func(hook func()) {
			if hook == nil {
				w.duringRead.Store(nil)
				return
			}
			w.duringRead.Store(&hook)
		},
	}
}

const ProbeFileID, ProbeQuery, ProbeContent, ProbeMissingID = probeFileID, probeQuery, probeContent, probeMissingID
