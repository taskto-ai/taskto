import { useT } from '../i18n'
import { Link, routePath } from '../router'
import { Notice } from '../ui/Notice'

export function NoPrices({ workspace }: { workspace: number }) {
  const t = useT()
  return (
    <Notice tone="warning" title={t('settings.budgets.noPricesTitle')}>
      {t('settings.budgets.noPricesBody')}{' '}
      <Link href={routePath({ workspace, section: 'admin', item: 'prices' })}>{t('settings.budgets.goToPrices')}</Link>
    </Notice>
  )
}

export function NoPricesAfterRefusal({
  code,
  noTable,
  workspace,
}: {
  code: string | undefined
  noTable: boolean
  workspace: number
}) {
  if (code !== 'budget_no_prices' || noTable) return null
  return <NoPrices workspace={workspace} />
}
