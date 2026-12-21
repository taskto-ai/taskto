package loadgauges

import (
	"context"
	"errors"
	"time"

	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/hostmetrics"
	"taskto.ai/taskto/internal/loadstats"
)

const BackupIntervalSeconds = int64(24 * time.Hour / time.Second)

func Backup(dataDir string) func(context.Context, time.Time) (loadstats.Backup, error) {
	return func(_ context.Context, now time.Time) (loadstats.Backup, error) {
		st, ok, err := backup.ReadStatus(dataDir)
		if err != nil {
			return loadstats.Backup{}, err
		}
		if !ok {
			return loadstats.Backup{Health: string(backup.HealthNone)}, nil
		}
		return FromStatus(st, now), nil
	}
}

func FromStatus(st backup.Status, now time.Time) loadstats.Backup {
	interval, retryWindow := BackupIntervalSeconds, int64(st.Retries)*st.RetryEverySeconds
	out := loadstats.Backup{
		Health:              string(st.Health(now)),
		IntervalSeconds:     &interval,
		RetryWindowSeconds:  &retryWindow,
		LastDurationSeconds: st.LastDurationSeconds,
		LastBytes:           st.LastBytes,
		LastAddedBytes:      st.LastAddedBytes,
	}
	if !st.LastSuccess.IsZero() {
		age := seconds(now.Sub(st.LastSuccess))
		out.LastSuccessAgeSeconds = &age
	}
	if !st.DueBy.IsZero() {
		due := seconds(st.DueBy.Sub(now))
		out.DueInSeconds = &due
	}
	if !st.LastSuccess.IsZero() && !st.DueBy.IsZero() {
		covered := st.DueBy
		if now.After(covered) {
			covered = now
		}
		loss := seconds(covered.Sub(st.LastSuccess))
		if st.LastDurationSeconds != nil {
			loss += int64(*st.LastDurationSeconds)
		}
		out.WorstCaseLossSeconds = &loss
	}
	return out
}

func seconds(d time.Duration) int64 { return int64(d / time.Second) }

var errNoSampler = errors.New("there is no host sampler")

func Host(snapshot func(context.Context) (hostmetrics.Snapshot, error)) func(context.Context, time.Time) (loadstats.Host, error) {
	return func(ctx context.Context, _ time.Time) (loadstats.Host, error) {
		if snapshot == nil {
			return loadstats.Host{}, errNoSampler
		}
		snap, err := snapshot(ctx)
		if err != nil {
			return loadstats.Host{}, err
		}
		out := loadstats.Host{Samples: make([]loadstats.HostSample, 0, len(snap.History))}
		for _, s := range snap.History {
			sample := loadstats.HostSample{At: s.At.UTC(), MemUsedBytes: s.MemUsedBytes, MemTotalBytes: s.MemTotalBytes, Load1: s.Load1}
			if s.HasCPU {
				cpu := s.CPUPercent
				sample.CPUPercent = &cpu
			}
			out.Samples = append(out.Samples, sample)
		}
		return out, nil
	}
}
