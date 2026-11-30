import type { DataSourceContract } from '../api'
import { has, type Key, useFormat, useT } from '../i18n'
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

export function DataSourceSummary({ contract }: { contract: DataSourceContract }) {
  const t = useT()
  const f = useFormat()
  const scopeKey = `apps.dataSources.scope.${contract.scope}`
  return (
    <div className="apps-contract">
      <p>
        {t('apps.dataSources.reads', {
          what: kindName(t, contract.kind),
          values: f.list(contract.read.map((o) => outputName(t, contract.kind, o))),
        })}
      </p>
      <p className="apps-contract-note">{has(scopeKey) ? t(scopeKey as Key) : contract.scope}</p>
    </div>
  )
}
