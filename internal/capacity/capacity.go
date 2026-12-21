package capacity

import (
	"context"
	"log/slog"
	"math"
	"time"

	"taskto.ai/taskto/internal/hostmetrics"
	"taskto.ai/taskto/internal/hostreport"
	"taskto.ai/taskto/internal/quota"
)

type State string

const (
	StateMeasured    State = "measured"
	StateUnavailable State = "unavailable"
	StateNotMeasured State = "not_measured"
	StateStale       State = "stale"
)

const (
	WarningPercent = 10
	ScopeWorkspace = "workspace"
	readLimit      = 10 * time.Second
)

type Figure struct {
	State      State      `json:"state"`
	Bytes      *int64     `json:"bytes"`
	Count      *int64     `json:"count"`
	MeasuredAt *time.Time `json:"measured_at"`
}

type Filesystem struct {
	Total     Figure `json:"total"`
	Used      Figure `json:"used"`
	Free      Figure `json:"free"`
	Available Figure `json:"available"`
	LowSpace  bool   `json:"low_space"`
}

type Library struct {
	Scope       string `json:"scope"`
	Versioned   Figure `json:"versioned"`
	Unversioned Figure `json:"unversioned"`
	Photos      Figure `json:"photos"`
	Total       Figure `json:"total"`
}

type HostReport struct {
	State       hostreport.State `json:"state"`
	CollectedAt *time.Time       `json:"collected_at"`
}

type ArchiveFilesystem struct {
	Total     Figure `json:"total"`
	Available Figure `json:"available"`
	LowSpace  bool   `json:"low_space"`
}

type Host struct {
	Report             HostReport        `json:"report"`
	UpdateArchives     Figure            `json:"update_archives"`
	UnfinishedArchives Figure            `json:"unfinished_archives"`
	ArchiveFilesystem  ArchiveFilesystem `json:"archive_filesystem"`
	Images             Figure            `json:"images"`
	BackupHost         Figure            `json:"backup_host"`
	RestoreDrill       RestoreDrill      `json:"restore_drill"`
}

type Report struct {
	WarningPercent int        `json:"warning_percent"`
	Filesystem     Filesystem `json:"filesystem"`
	Library        Library    `json:"library"`
	Host           Host       `json:"host"`
}

type Disk interface {
	Disk(ctx context.Context) (hostmetrics.Disk, error)
}

type Workspace interface {
	WorkspaceTotals(ctx context.Context, workspaceID int64) quota.Totals
}

type HostSource interface {
	Read(ctx context.Context, now time.Time) hostreport.Result
}

type Service struct {
	disk  Disk
	quota Workspace
	host  HostSource
	drill DrillSource
	now   func() time.Time
}

func New(disk Disk, workspace Workspace, host HostSource, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{disk: disk, quota: workspace, host: host, now: now}
}

func (s *Service) Report(ctx context.Context, workspaceID int64) Report {
	return Report{
		WarningPercent: WarningPercent,
		Filesystem:     s.filesystem(ctx),
		Library:        s.library(ctx, workspaceID),
		Host:           s.hostFigures(ctx),
	}
}

func (s *Service) measured(bytes int64) Figure {
	at := s.now().UTC()
	return Figure{State: StateMeasured, Bytes: &bytes, MeasuredAt: &at}
}

func unavailable() Figure { return Figure{State: StateUnavailable} }

func (s *Service) filesystem(ctx context.Context) Filesystem {
	out := Filesystem{Total: unavailable(), Used: unavailable(), Free: unavailable(), Available: unavailable()}
	if s == nil || s.disk == nil {
		return out
	}
	read, cancel := context.WithTimeout(ctx, readLimit)
	defer cancel()
	d, err := s.disk.Disk(read)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("capacity: measuring the data filesystem", "err", err)
		}
		return out
	}
	total, used, free := signed(d.TotalBytes), signed(d.UsedBytes), signed(d.FreeBytes)
	if total <= 0 || used < 0 || free < 0 || used > total || free > total {
		slog.Warn("capacity: the data filesystem's figures disagree")
		return out
	}
	out.Total, out.Used, out.Free = s.measured(total), s.measured(used), s.measured(free)
	if avail := signed(d.AvailableBytes); d.HasAvailable && avail >= 0 && avail <= free {
		out.Available = s.measured(avail)
		out.LowSpace = atOrBelowPercent(d.AvailableBytes, d.TotalBytes, WarningPercent)
	}
	return out
}

func signed(n uint64) int64 {
	if n > math.MaxInt64 {
		return -1
	}
	return int64(n)
}

func atOrBelowPercent[T int64 | uint64](part, total, percent T) bool {
	return part <= total/100*percent+total%100*percent/100
}

func (s *Service) library(ctx context.Context, workspaceID int64) Library {
	out := Library{Scope: ScopeWorkspace, Versioned: unavailable(), Unversioned: unavailable(), Photos: unavailable(), Total: unavailable()}
	if s == nil || s.quota == nil {
		return out
	}
	t := s.quota.WorkspaceTotals(ctx, workspaceID)
	if ctx.Err() != nil {
		return out
	}
	for name, err := range map[string]error{"versioned": t.VersionedErr, "unversioned": t.UnversionedErr, "photos": t.AttachmentsErr} {
		if err != nil {
			slog.Warn("capacity: counting the workspace's storage", "category", name, "err", err)
		}
	}
	versioned := t.VersionedErr == nil && t.Versioned >= 0
	unversioned := t.UnversionedErr == nil && t.Unversioned >= 0
	photos := t.AttachmentsErr == nil && t.Attachments >= 0
	if versioned {
		out.Versioned = s.measured(t.Versioned)
	}
	if unversioned {
		out.Unversioned = s.measured(t.Unversioned)
	}
	if photos {
		out.Photos = s.measured(t.Attachments)
	}
	if versioned && unversioned && photos {
		if sum, ok := add(t.Versioned, t.Unversioned, t.Attachments); ok {
			out.Total = s.measured(sum)
		}
	}
	return out
}

func add(parts ...int64) (int64, bool) {
	var sum int64
	for _, n := range parts {
		if n < 0 || sum > 1<<62-n {
			return 0, false
		}
		sum += n
	}
	return sum, true
}
