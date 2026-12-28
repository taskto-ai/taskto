import { Button } from '../ui/Button'
import type { Overview } from './bridge'
import { usePanelT } from './i18n'
import { errorText } from './parts'

export function answerable(view: Overview) {
  return view.whose !== 'refused' && view.whose !== 'pairing_off'
}

export function Whose({ view }: { view: Overview }) {
  const t = usePanelT()
  const server = <strong key="server">{view.pending}</strong>
  const said = {
    unasked: () => t.rich('panel.whose.unasked', { server }),
    asking: () => t.rich('panel.whose.asking', { server }),
    valid: () => t.rich('panel.whose.valid', { account: <strong key="account">{view.account}</strong> }),
    refused: () => t('panel.whose.refused'),
    unsupported: () => t('panel.whose.unsupported'),
    pairing_off: () => t('panel.errors.pairing_off'),
    failed: () => t('panel.whose.failed', { reason: errorText(t, new Error(view.failure)) }),
  }
  return (
    <p className="desktop-panel-text desktop-panel-said" role="status">
      {view.whose !== '' && said[view.whose]()}
    </p>
  )
}

export function OfferAnswer({
  view,
  ready,
  asking,
  onAccept,
  onAsk,
}: {
  view: Overview
  ready: boolean
  asking: boolean
  onAccept: () => void
  onAsk: () => void
}) {
  const t = usePanelT()
  if (view.whose === 'valid' || view.whose === 'unsupported')
    return (
      <Button key={`connect ${view.offer}`} variant="primary" disabled={!ready} onClick={onAccept}>
        {t('panel.offer.accept')}
      </Button>
    )
  if (view.whose === 'unasked' || view.whose === 'failed')
    return (
      <Button key={`ask ${view.offer}`} variant="primary" disabled={!ready} loading={asking} onClick={onAsk}>
        {t(view.whose === 'failed' ? 'panel.tryAgain' : 'panel.whose.ask')}
      </Button>
    )
  return null
}
