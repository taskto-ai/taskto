import type { CapacityFigure, CapacityHost, CapacityReport } from '../api'

const STALE_AFTER_MS = 60 * 60 * 1000

export function hostStaleAt(host: CapacityHost): number | null {
  if (host.report.state !== 'current' || !host.report.collected_at) return null
  const collected = Date.parse(host.report.collected_at)
  return Number.isNaN(collected) ? null : collected + STALE_AFTER_MS
}

function aged(figure: CapacityFigure): CapacityFigure {
  return figure.state === 'measured' ? { ...figure, state: 'stale' } : figure
}

export function settleHost(report: CapacityReport, now: number): CapacityReport {
  const staleAt = hostStaleAt(report.host)
  if (staleAt === null || now <= staleAt) return report
  const h = report.host
  return {
    ...report,
    host: {
      ...h,
      report: { ...h.report, state: 'stale' },
      update_archives: aged(h.update_archives),
      unfinished_archives: aged(h.unfinished_archives),
      archive_filesystem: {
        total: aged(h.archive_filesystem.total),
        available: aged(h.archive_filesystem.available),
        low_space: false,
      },
      images: aged(h.images),
    },
  }
}
