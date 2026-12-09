import type { DataSourceContract } from '../api'
import { has, type Key, useT } from '../i18n'
import './Integrations.css'

type Translate = ReturnType<typeof useT>

export function kindName(t: Translate, kind: string): string {
  const key = `apps.dataSources.kinds.${kind}.name`
  return has(key) ? t(key as Key) : kind
}

function outputName(t: Translate, kind: string, output: string): string {
  const key = `apps.dataSources.kinds.${kind}.outputs.${output}`
  return has(key) ? t(key as Key) : output
}

const hostGroups: Record<string, string[]> = {
  cpu: ['cpu_percent', 'load_1m', 'cpu_last_hour'],
  memory: [
    'memory_used_bytes',
    'memory_total_bytes',
    'memory_percent',
    'memory_used_gb',
    'memory_total_gb',
    'memory_last_hour',
  ],
  disk: ['disk_used_bytes', 'disk_total_bytes', 'disk_percent', 'disk_used_gb', 'disk_total_gb'],
  network: ['network_last_hour'],
}

export function DataSourceSummary({ contract }: { contract: DataSourceContract }) {
  const t = useT()
  const scopeKey = `apps.dataSources.scope.${contract.scope}`
  const groups = contract.kind === 'host_metrics' ? Object.entries(hostGroups) : []
  const grouped = new Set(groups.flatMap(([, outputs]) => outputs))
  return (
    <div className="apps-contract">
      <p>{t('apps.dataSources.readsKind', { what: kindName(t, contract.kind) })}</p>
      <ul className="apps-contract-list">
        {groups.map(([group, outputs]) => {
          const selected = contract.read.filter((output) => outputs.includes(output))
          if (!selected.length) return null
          return (
            <li key={group}>
              {t(`apps.dataSources.groups.${group}` as Key)}
              <ul className="apps-contract-list">
                {selected.map((output) => (
                  <li key={output}>{outputName(t, contract.kind, output)}</li>
                ))}
              </ul>
            </li>
          )
        })}
        {contract.read
          .filter((output) => !grouped.has(output))
          .map((output) => (
            <li key={output}>{outputName(t, contract.kind, output)}</li>
          ))}
      </ul>
      <p className="apps-contract-note">{has(scopeKey) ? t(scopeKey as Key) : contract.scope}</p>
    </div>
  )
}
