package datasource

import (
	"context"
	"math"
	"time"

	"taskto.ai/taskto/internal/hostmetrics"
)

const HostMetrics Kind = "host_metrics"

const ScopeOperator = "operator"

type HostFunc func(ctx context.Context) (hostmetrics.Snapshot, error)

type OperatorFunc func(ctx context.Context, userID int64) (bool, error)

func (s Sources) WithHost(host HostFunc, operator OperatorFunc) Sources {
	s.Host, s.Operator = host, operator
	return s
}

var hostSpec = Spec{
	Scope:       ScopeOperator,
	SessionOnly: true,
	Outputs: map[string]string{
		"cpu_percent":        "number",
		"memory_used_bytes":  "number",
		"memory_total_bytes": "number",
		"disk_used_bytes":    "number",
		"disk_total_bytes":   "number",
		"load_1m":            "number",
		"memory_percent":     "number",
		"disk_percent":       "number",
		"memory_used_gb":     "number",
		"memory_total_gb":    "number",
		"disk_used_gb":       "number",
		"disk_total_gb":      "number",
		"cpu_last_hour":      "series",
		"memory_last_hour":   "series",
		"network_last_hour":  "series",
	},
}

const gigabyte = 1 << 30

func oneDecimal(v float64) float64 { return math.Round(v*10) / 10 }

func gigabytes(bytes uint64) float64 { return oneDecimal(float64(bytes) / gigabyte) }

func percent(used, total uint64) float64 { return oneDecimal(float64(used) / float64(total) * 100) }

func (s Sources) requireOperator(ctx context.Context, v Viewer) error {
	operator, err := s.Operator(ctx, v.UserID)
	if err != nil {
		return err
	}
	if !operator {
		return ErrUnavailable
	}
	return nil
}

func (s Sources) host(ctx context.Context, v Viewer) (map[string]any, error) {
	if s.Host == nil || s.Operator == nil {
		return nil, ErrUnavailable
	}
	if err := s.requireOperator(ctx, v); err != nil {
		return nil, err
	}
	snap, err := s.Host(ctx)
	if err != nil {
		return nil, ErrUnavailable
	}
	if err := s.requireOperator(ctx, v); err != nil {
		return nil, err
	}
	out := map[string]any{}
	if snap.HasLatest {
		latest := snap.Latest
		out["memory_used_bytes"] = latest.MemUsedBytes
		out["memory_total_bytes"] = latest.MemTotalBytes
		out["memory_used_gb"] = gigabytes(latest.MemUsedBytes)
		out["memory_total_gb"] = gigabytes(latest.MemTotalBytes)
		out["memory_percent"] = percent(latest.MemUsedBytes, latest.MemTotalBytes)
		out["load_1m"] = math.Round(latest.Load1*100) / 100
		if latest.HasCPU {
			out["cpu_percent"] = oneDecimal(latest.CPUPercent)
		}
	}
	if snap.HasDisk {
		out["disk_used_bytes"] = snap.Disk.UsedBytes
		out["disk_total_bytes"] = snap.Disk.TotalBytes
		out["disk_used_gb"] = gigabytes(snap.Disk.UsedBytes)
		out["disk_total_gb"] = gigabytes(snap.Disk.TotalBytes)
		out["disk_percent"] = percent(snap.Disk.UsedBytes, snap.Disk.TotalBytes)
	}
	if len(snap.History) > 0 {
		out["cpu_last_hour"] = lastHour(snap.History, line{"cpu", func(m minute) *float64 { return m.cpu }})
		out["memory_last_hour"] = lastHour(snap.History, line{"memory", func(m minute) *float64 { return m.memory }})
		out["network_last_hour"] = lastHour(snap.History, line{"rx", func(m minute) *float64 { return m.rx }}, line{"tx", func(m minute) *float64 { return m.tx }})
	}
	return out, nil
}

type minute struct {
	key         string
	cpu, memory *float64
	rx, tx      *float64
}

type line struct {
	key  string
	pick func(minute) *float64
}

type mean struct {
	sum float64
	n   int
}

func (m *mean) add(v float64) { m.sum += v; m.n++ }

func (m mean) value() *float64 {
	if m.n == 0 {
		return nil
	}
	v := oneDecimal(m.sum / float64(m.n))
	return &v
}

func minutes(history []hostmetrics.Sample) []minute {
	type bucket struct{ cpu, memory, rx, tx mean }
	var keys []string
	buckets := map[string]*bucket{}
	for _, sample := range history {
		key := sample.At.UTC().Truncate(time.Minute).Format("15:04")
		b, ok := buckets[key]
		if !ok {
			b = &bucket{}
			buckets[key] = b
			keys = append(keys, key)
		}
		if sample.MemTotalBytes > 0 {
			b.memory.add(float64(sample.MemUsedBytes) / float64(sample.MemTotalBytes) * 100)
		}
		if sample.HasCPU {
			b.cpu.add(sample.CPUPercent)
		}
		if sample.HasNet {
			b.rx.add(sample.NetRxPerSec)
			b.tx.add(sample.NetTxPerSec)
		}
	}
	out := make([]minute, 0, len(keys))
	for _, key := range keys {
		b := buckets[key]
		out = append(out, minute{key: key, cpu: b.cpu.value(), memory: b.memory.value(), rx: b.rx.value(), tx: b.tx.value()})
	}
	return out
}

func lastHour(history []hostmetrics.Sample, lines ...line) map[string]any {
	buckets := minutes(history)
	x := make([]map[string]any, 0, len(buckets))
	for _, b := range buckets {
		x = append(x, map[string]any{"key": b.key, "label": b.key})
	}
	series := make([]map[string]any, 0, len(lines))
	for _, l := range lines {
		values := make([]*float64, 0, len(buckets))
		for _, b := range buckets {
			values = append(values, l.pick(b))
		}
		series = append(series, map[string]any{"key": l.key, "label": l.key, "values": values})
	}
	return map[string]any{"x": x, "series": series}
}
