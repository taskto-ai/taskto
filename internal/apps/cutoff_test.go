package apps

import (
	"time"

	"taskto.ai/taskto/internal/retention"
)

func cutBefore(at time.Time) retention.Cutoffs {
	return retention.Resolve(retention.Decision{Keep: time.Hour}, nil, at.Add(time.Hour))
}
