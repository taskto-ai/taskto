import type { Routine } from '../api'
import { useT } from '../i18n'
import type { CodingCli } from './coding'

const READS = { claude: 'routines.coding.readsClaude', codex: 'routines.coding.readsCodex' } as const

export function CodingRules({ cli, precheck }: { cli: CodingCli; precheck: Routine['precheck'] }) {
  const t = useT()
  return (
    <dl className="ui-routine-rules">
      {precheck && (
        <>
          <dt>{t('routines.coding.checkTitle')}</dt>
          <dd>{t('routines.coding.checkRuns')}</dd>
        </>
      )}
      <dt>{t('routines.coding.mayTitle')}</dt>
      <dd>{t('routines.coding.may')}</dd>
      <dd>{t(READS[cli])}</dd>
      <dt>{t('routines.coding.asksTitle')}</dt>
      <dd>{t('routines.coding.asks')}</dd>
      <dt>{t('routines.coding.neverTitle')}</dt>
      <dd>{t('routines.coding.never')}</dd>
    </dl>
  )
}
