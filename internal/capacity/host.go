package capacity

import (
	"context"

	"taskto.ai/taskto/internal/hostreport"
)

func notMeasured() Figure { return Figure{State: StateNotMeasured} }

func (s *Service) hostFigures(ctx context.Context) Host {
	now := s.now().UTC()
	result := hostreport.Result{State: hostreport.StateMissing}
	if s.host != nil {
		result = s.host.Read(ctx, now)
	}
	out := Host{
		Report:             HostReport{State: result.State},
		UpdateArchives:     notMeasured(),
		UnfinishedArchives: notMeasured(),
		ArchiveFilesystem:  ArchiveFilesystem{Total: notMeasured(), Available: notMeasured()},
		Images:             notMeasured(),
		BackupHost:         notMeasured(),
		RestoreDrill:       s.restoreDrill(ctx),
	}
	switch result.State {
	case hostreport.StateCurrent, hostreport.StateStale:
		if result.Report == nil {
			return unavailableHost(out, hostreport.StateInvalid)
		}
		return fillHost(out, result)
	case hostreport.StateMissing:
		return out
	case hostreport.StateInvalid:
		return unavailableHost(out, hostreport.StateInvalid)
	}
	return unavailableHost(out, hostreport.StateUnavailable)
}

func unavailableHost(out Host, state hostreport.State) Host {
	out.Report = HostReport{State: state}
	out.UpdateArchives, out.UnfinishedArchives, out.Images = unavailable(), unavailable(), unavailable()
	out.ArchiveFilesystem.Total, out.ArchiveFilesystem.Available = unavailable(), unavailable()
	return out
}

func fillHost(out Host, result hostreport.Result) Host {
	r := result.Report
	at := r.Collected.UTC()
	out.Report.CollectedAt = &at
	state := StateMeasured
	if result.State == hostreport.StateStale {
		state = StateStale
	}
	figure := func(bytes, count *int64) Figure {
		return Figure{State: state, Bytes: bytes, Count: count, MeasuredAt: &at}
	}
	out.UpdateArchives, out.UnfinishedArchives = unavailable(), unavailable()
	if a := r.Archives; a != nil {
		out.UpdateArchives = figure(&a.Bytes, &a.Count)
		out.UnfinishedArchives = figure(&a.PartialBytes, &a.PartialCount)
	}
	out.ArchiveFilesystem.Total, out.ArchiveFilesystem.Available = unavailable(), unavailable()
	if f := r.ArchiveFilesystem; f != nil {
		out.ArchiveFilesystem.Total = figure(&f.TotalBytes, nil)
		out.ArchiveFilesystem.Available = figure(&f.AvailableBytes, nil)
		out.ArchiveFilesystem.LowSpace = state == StateMeasured &&
			atOrBelowPercent(f.AvailableBytes, f.TotalBytes, WarningPercent)
	}
	out.Images = unavailable()
	if r.DockerImagesBytes != nil {
		out.Images = figure(r.DockerImagesBytes, nil)
	}
	return out
}
