package capacity

import (
	"context"
	"time"

	"taskto.ai/taskto/internal/hostreport"
)

type DrillSource interface {
	ReadDrill(ctx context.Context, now time.Time) hostreport.DrillOutcome
}

type RestoreDrill struct {
	State              hostreport.State            `json:"state"`
	CollectedAt        *time.Time                  `json:"collected_at"`
	Result             *hostreport.DrillResultCode `json:"result"`
	DurationMS         *int64                      `json:"duration_ms"`
	SnapshotAgeSeconds *int64                      `json:"snapshot_age_seconds"`
	Bytes              *int64                      `json:"bytes"`
}

func (s *Service) WithRestoreDrill(source DrillSource) *Service {
	s.drill = source
	return s
}

func (s *Service) restoreDrill(ctx context.Context) RestoreDrill {
	if s.drill == nil {
		return RestoreDrill{State: hostreport.StateMissing}
	}
	outcome := s.drill.ReadDrill(ctx, s.now().UTC())
	switch outcome.State {
	case hostreport.StateCurrent, hostreport.StateStale:
		if outcome.Drill == nil {
			return RestoreDrill{State: hostreport.StateInvalid}
		}
		return filled(outcome)
	case hostreport.StateMissing, hostreport.StateInvalid:
		return RestoreDrill{State: outcome.State}
	}
	return RestoreDrill{State: hostreport.StateUnavailable}
}

func filled(outcome hostreport.DrillOutcome) RestoreDrill {
	d := outcome.Drill
	at := d.Collected.UTC()
	out := RestoreDrill{
		State:              outcome.State,
		CollectedAt:        &at,
		Result:             &d.Result,
		SnapshotAgeSeconds: d.SnapshotAgeSeconds,
		Bytes:              d.Bytes,
	}
	if total, known := d.TotalMS(); known {
		out.DurationMS = &total
	}
	return out
}
