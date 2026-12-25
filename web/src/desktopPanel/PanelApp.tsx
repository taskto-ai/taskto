import { useCallback, useEffect, useRef, useState } from 'react'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import { Tabs, tabPanelProps } from '../ui/Tabs'
import { Folders, SignIns, Terminal } from './Access'
import type { Bridge, Overview, Service } from './bridge'
import { Checks, Log } from './Checks'
import { Connection, stateOf, Work } from './Connection'
import { usePanelT } from './i18n'
import { ActionError, Loaded, useAct, useReply } from './parts'
import { Settings } from './Settings'
import './DesktopPanel.css'

const POLL = 1500
const TABS = ['status', 'access', 'checks'] as const
type Tab = (typeof TABS)[number]

function useOverview(bridge: Bridge) {
  const [view, setView] = useState<Overview | null>(null)
  const [error, setError] = useState<unknown>(null)
  const latest = useRef(0)
  const refresh = useCallback(async () => {
    latest.current += 1
    const mine = latest.current
    try {
      const next = await bridge.overview()
      if (mine !== latest.current) return
      setView(next)
      setError(null)
    } catch (e) {
      if (mine === latest.current) setError(e ?? new Error())
    }
  }, [bridge])
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined
    let ended = false
    const poll = async () => {
      await refresh()
      if (!ended) timer = setTimeout(poll, POLL)
    }
    poll()
    return () => {
      ended = true
      latest.current += 1
      clearTimeout(timer)
    }
  }, [refresh])
  return { view, error, refresh }
}

function useTray(bridge: Bridge, view: Overview | null) {
  const [tray, setTray] = useState<boolean | null>(null)
  useEffect(() => {
    if (!view) return
    let current = true
    const tell = (found: boolean | null) => current && setTray(found)
    bridge.hasTray().then(tell, () => tell(null))
    return () => {
      current = false
    }
  }, [bridge, view])
  return tray
}

function Quit({ bridge, tray }: { bridge: Bridge; tray: boolean }) {
  const t = usePanelT()
  const act = useAct()
  return (
    <footer className="desktop-panel-quit">
      <ActionError error={act.error} />
      {!tray && <p className="desktop-panel-text">{t('panel.quit.noTray')}</p>}
      <Button loading={act.busy} onClick={() => act.run(bridge.quit)}>
        {t('panel.quit.quit')}
      </Button>
    </footer>
  )
}

function Offer({
  bridge,
  view,
  service,
  onPaired,
  refresh,
}: {
  bridge: Bridge
  view: Overview
  service: Service
  onPaired: (phrase: string) => void
  refresh: () => Promise<void>
}) {
  const t = usePanelT()
  const accepting = useAct()
  const dismissing = useAct()
  const shown = view.pending !== ''
  if (!shown && accepting.error === null) return null
  const offer = view.offer
  const accept = async () => {
    await accepting.run(async () => onPaired(await bridge.acceptPairing(offer)))
    await refresh()
  }
  const dismiss = async () => {
    await dismissing.run(() => bridge.dismissPairing(offer))
    await refresh()
  }
  const server = <strong key="server">{view.pending}</strong>
  const open = !view.paired && service === 'none'
  return (
    <>
      <ActionError error={accepting.error} onClose={accepting.clear} />
      <ActionError error={dismissing.error} />
      {shown && (
        <Notice
          tone="warning"
          title={t(view.paired ? 'panel.offer.pairedTitle' : 'panel.offer.title')}
          action={
            <span className="desktop-panel-actions">
              {open && (
                <Button variant="primary" loading={accepting.busy} onClick={accept}>
                  {t('panel.offer.accept')}
                </Button>
              )}
              <Button loading={dismissing.busy} disabled={accepting.busy} onClick={dismiss}>
                {t('panel.offer.dismiss')}
              </Button>
            </span>
          }
        >
          <p className="desktop-panel-text">
            {open
              ? t.rich('panel.offer.from', { server })
              : view.paired
                ? t.rich('panel.offer.paired', { server, current: <strong key="current">{view.server}</strong> })
                : t.rich('panel.offer.readOnly', { server })}
          </p>
          {open && <p className="desktop-panel-text">{t('panel.offer.warning')}</p>}
        </Notice>
      )}
    </>
  )
}

function Phrase({ phrase, onClose }: { phrase: string; onClose: () => void }) {
  const t = usePanelT()
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (phrase) box.current?.focus()
  }, [phrase])
  return (
    <div ref={box} tabIndex={-1} className="desktop-panel-focus">
      <Notice
        tone="info"
        title={t('panel.phrase.title')}
        action={
          <Button size="sm" onClick={onClose}>
            {t('ui.dismiss')}
          </Button>
        }
      >
        {t('panel.phrase.text')}
        <strong className="desktop-panel-phrase">{phrase}</strong>
      </Notice>
    </div>
  )
}

function ServiceNotice({
  bridge,
  service,
  moved,
  onMoved,
}: {
  bridge: Bridge
  service: Service
  moved: boolean
  onMoved: () => Promise<void>
}) {
  const t = usePanelT()
  const act = useAct()
  const [dialog, confirm] = useConfirm()
  const move = async () => {
    const yes = await confirm({
      title: t('panel.service.confirmTitle'),
      body: (
        <div className="desktop-panel-notices">
          <p className="desktop-panel-text">{t('panel.service.confirmText')}</p>
          <p className="desktop-panel-text">{t('panel.service.confirmRunning')}</p>
        </div>
      ),
      confirmLabel: t('panel.service.move'),
    })
    if (yes && (await act.run(bridge.moveFromService))) await onMoved()
  }
  return (
    <>
      {dialog}
      <ActionError error={act.error} />
      {service === 'user' && (
        <Notice
          title={t('panel.service.title')}
          action={
            <Button variant="primary" loading={act.busy} onClick={move}>
              {t('panel.service.move')}
            </Button>
          }
        >
          {t('panel.service.text')}
        </Notice>
      )}
      {service === 'protected' && (
        <Notice title={t('panel.service.protectedTitle')}>{t('panel.service.protectedText')}</Notice>
      )}
      {service === 'none' && moved && <Notice tone="success">{t('panel.service.moved')}</Notice>}
    </>
  )
}

export function PanelApp({ bridge }: { bridge: Bridge }) {
  const t = usePanelT()
  const { view, error, refresh } = useOverview(bridge)
  const tray = useTray(bridge, view)
  const found = useReply(bridge.service)
  const service = found.data ?? 'none'
  const opening = useAct()
  const [tab, setTab] = useState<Tab>('status')
  const [visited, setVisited] = useState<ReadonlySet<Tab>>(new Set<Tab>(['status']))
  const [phrase, setPhrase] = useState('')
  const [moved, setMoved] = useState(false)
  const title = useRef<HTMLHeadingElement>(null)
  const connected = view?.tunnel === 'connected'
  useEffect(() => {
    if (connected) setPhrase('')
  }, [connected])
  const heading = t('panel.title')
  useEffect(() => {
    document.title = heading
  }, [heading])

  const choose = (id: string) => {
    const next = TABS.find((known) => known === id)
    if (!next) return
    setTab(next)
    setVisited((seen) => new Set([...seen, next]))
  }
  const readOnly = service === 'protected'
  const state = view && stateOf(view, service)
  const settling = view !== null && (view.pending !== '' || !view.paired || service === 'user')
  const panel = (id: Tab) => ({ ...tabPanelProps('panel', id), className: 'desktop-panel-body', hidden: tab !== id })

  return (
    <Page layout="form">
      <PageHeader
        title={heading}
        titleRef={title}
        titleAction={
          <span role="status" aria-live="polite">
            {state && (
              <Badge tone={state.tone} dot>
                {t(`panel.state.${state.word}`)}
              </Badge>
            )}
          </span>
        }
        actions={
          <Button
            variant={settling ? 'secondary' : 'primary'}
            loading={opening.busy}
            disabled={!view?.server}
            onClick={() => opening.run(bridge.openTaskto)}
          >
            {t('panel.open')}
          </Button>
        }
      />
      <div className="desktop-panel-notices">
        <ActionError error={opening.error} />
        {view !== null && error !== null && (
          <Notice tone="danger" title={t('panel.unreachable.title')}>
            {t('panel.unreachable.text')}
          </Notice>
        )}
        {found.error !== null && (
          <Notice
            tone="warning"
            title={t('panel.service.failedTitle')}
            action={
              <Button size="sm" loading={found.loading} onClick={found.reload}>
                {t('panel.tryAgain')}
              </Button>
            }
          >
            {t('panel.loadFailed')}
          </Notice>
        )}
        {phrase && <Phrase phrase={phrase} onClose={() => setPhrase('')} />}
        {view && <Offer bridge={bridge} view={view} service={service} onPaired={setPhrase} refresh={refresh} />}
        <ServiceNotice
          bridge={bridge}
          service={service}
          moved={moved}
          onMoved={async () => {
            setMoved(true)
            await Promise.all([found.reload(), refresh()])
            title.current?.focus()
          }}
        />
      </div>
      <Loaded reply={{ data: view, error: view ? null : error, loading: false, reload: refresh }} rows={4}>
        {(now) => (
          <>
            <Tabs
              id="panel"
              label={t('panel.sections')}
              value={tab}
              onChange={choose}
              items={TABS.map((id) => ({ id, label: t(`panel.tabs.${id}`) }))}
            />
            <div {...panel('status')}>
              <Connection bridge={bridge} view={now} service={service} onPaired={setPhrase} refresh={refresh} />
              {service === 'none' && now.paired && <Work bridge={bridge} view={now} refresh={refresh} />}
            </div>
            <div {...panel('access')}>
              {visited.has('access') && (
                <>
                  <Folders bridge={bridge} readOnly={readOnly} />
                  <SignIns bridge={bridge} />
                  <Terminal bridge={bridge} readOnly={readOnly} />
                  <Settings bridge={bridge} view={now} readOnly={readOnly} refresh={refresh} />
                </>
              )}
            </div>
            <div {...panel('checks')}>
              <Checks bridge={bridge} />
              <Log lines={now.log} visible={tab === 'checks'} />
            </div>
          </>
        )}
      </Loaded>
      {tray !== null && <Quit bridge={bridge} tray={tray} />}
    </Page>
  )
}
