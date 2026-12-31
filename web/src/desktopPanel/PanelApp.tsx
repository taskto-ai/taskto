import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useMounted } from '../mounted'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { useConfirm } from '../ui/ConfirmDialog'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import { PaperPlane } from '../ui/PaperPlane'
import { Tabs, tabPanelProps } from '../ui/Tabs'
import { Folders, SignIns, Terminal } from './Access'
import { type Bridge, isServiceWord, type Overview, watchingTheService } from './bridge'
import { Checks, Log } from './Checks'
import { type Connecting, Connection, type ServiceView, stateOf, Work } from './Connection'
import { FirstPage } from './FirstPage'
import { usePanelT } from './i18n'
import { LocalAgents } from './LocalAgents'
import { LocalModels } from './LocalModels'
import { ActionError, Loaded, useAct, useReply } from './parts'
import { Settings } from './Settings'
import { SudoRules } from './SudoRules'
import { Updates } from './Updates'
import { answerable, OfferAnswer, Whose } from './Whose'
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

function useShownAgain(...reads: (() => Promise<void>)[]) {
  const latest = useRef(reads)
  latest.current = reads
  useEffect(() => {
    const shown = () => {
      if (document.visibilityState === 'visible') for (const read of latest.current) read()
    }
    document.addEventListener('visibilitychange', shown)
    return () => document.removeEventListener('visibilitychange', shown)
  }, [])
}

function useTray(bridge: Bridge, view: Overview | null) {
  const [tray, setTray] = useState<boolean | null>(null)
  const asking = useRef(false)
  const mounted = useMounted()
  useEffect(() => {
    if (!view || asking.current) return
    asking.current = true
    const tell = (found: boolean | null) => {
      asking.current = false
      if (mounted.current) setTray(found)
    }
    bridge.hasTray().then(tell, () => tell(null))
  }, [bridge, view, mounted])
  return tray
}

function Quit({
  bridge,
  tray,
  service,
  children,
}: {
  bridge: Bridge
  tray: boolean | null
  service: ServiceView
  children?: ReactNode
}) {
  const t = usePanelT()
  const act = useAct()
  return (
    <footer className="desktop-panel-quit">
      <ActionError error={act.error} />
      {tray === false && (
        <p className="desktop-panel-text">{t(service === 'none' ? 'panel.quit.noTray' : 'panel.quit.noTrayService')}</p>
      )}
      <span className="desktop-panel-actions">
        <Button loading={act.busy} onClick={() => act.run(bridge.quit)}>
          {t('panel.quit.quit')}
        </Button>
        {children}
      </span>
    </footer>
  )
}

function useHeldOffer(view: Overview, connecting: boolean) {
  const [first, setFirst] = useState<{ offer: number; server: string } | null>(null)
  const [reviewed, setReviewed] = useState<number | null>(null)
  const pending = view.pending !== ''
  if (pending && first === null) setFirst({ offer: view.offer, server: view.pending })
  if (!pending && first !== null && !connecting) {
    setFirst(null)
    setReviewed(null)
  }
  const replaced = pending && first !== null && first.offer !== view.offer
  return {
    first,
    replaced,
    reviewed: !replaced || reviewed === view.offer,
    review: (done: boolean) => setReviewed(done ? view.offer : null),
  }
}

function Offer({
  bridge,
  view,
  service,
  connecting,
  onConnecting,
  onPaired,
  refresh,
}: {
  bridge: Bridge
  view: Overview
  service: ServiceView
  connecting: Connecting | null
  onConnecting: (connecting: Connecting | null) => void
  onPaired: (phrase: string) => void
  refresh: () => Promise<void>
}) {
  const t = usePanelT()
  const accepting = useAct()
  const dismissing = useAct()
  const asking = useAct()
  const { first, replaced, reviewed, review } = useHeldOffer(view, connecting !== null)
  const box = useRef<HTMLDivElement>(null)
  const { offer, pending } = view
  useEffect(() => {
    const at = document.activeElement
    if (replaced && offer && (at === document.body || box.current?.contains(at))) box.current?.focus()
  }, [replaced, offer])
  if (connecting !== null)
    return (
      <Notice icon={connecting.link ? <PaperPlane compact /> : undefined}>
        {t.rich('panel.offer.connecting', { server: <strong key="server">{connecting.server}</strong> })}
      </Notice>
    )
  const accept = async () => {
    onConnecting({ server: pending, link: true })
    await accepting.run(async () => onPaired(await bridge.acceptPairing(offer)))
    await refresh()
    onConnecting(null)
  }
  const dismiss = async () => {
    await dismissing.run(() => bridge.dismissPairing(offer))
    await refresh()
  }
  const ask = async () => {
    await asking.run(() => bridge.askWhose(offer))
    await refresh()
  }
  const server = <strong key="server">{pending}</strong>
  const open = !view.paired && service === 'none'
  const changed = open && replaced
  const about = () => {
    if (view.paired)
      return t.rich('panel.offer.paired', { server, current: <strong key="current">{view.server}</strong> })
    if (!open)
      return t.rich(service === 'user' || service === 'protected' ? 'panel.offer.readOnly' : 'panel.offer.unsure', {
        server,
      })
    if (!changed) return t.rich('panel.offer.from', { server })
    if (first?.server === pending) return t.rich('panel.offer.changedAgain', { server })
    return t.rich('panel.offer.changed', { server, before: <strong key="before">{first?.server}</strong> })
  }
  const title = view.paired ? 'panel.offer.pairedTitle' : changed ? 'panel.offer.changedTitle' : 'panel.offer.title'
  return (
    <>
      <ActionError error={accepting.error} onClose={accepting.clear} />
      <ActionError error={dismissing.error} />
      <ActionError error={asking.error} />
      {pending !== '' && (
        <div ref={box} tabIndex={-1} className="desktop-panel-focus">
          <Notice
            tone={changed ? 'danger' : 'warning'}
            title={t(title)}
            action={
              <span className="desktop-panel-actions">
                {open && (
                  <OfferAnswer view={view} ready={reviewed} asking={asking.busy} onAccept={accept} onAsk={ask} />
                )}
                <Button key={`dismiss ${offer}`} loading={dismissing.busy} onClick={dismiss}>
                  {t('panel.offer.dismiss')}
                </Button>
              </span>
            }
          >
            <p className="desktop-panel-text">{about()}</p>
            {open && <Whose view={view} />}
            {open && answerable(view) && <p className="desktop-panel-text">{t('panel.offer.warning')}</p>}
            {changed && answerable(view) && (
              <Checkbox
                key={offer}
                className="desktop-panel-review"
                label={t('panel.offer.review', { server: pending })}
                checked={reviewed}
                onChange={(e) => review(e.target.checked)}
              />
            )}
          </Notice>
        </div>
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
  unfinished,
  moved,
  onMoved,
  onRefused,
}: {
  bridge: Bridge
  service: ServiceView
  unfinished: boolean
  moved: boolean
  onMoved: () => Promise<void>
  onRefused: () => Promise<unknown>
}) {
  const t = usePanelT()
  const act = useAct()
  const [dialog, confirm] = useConfirm()
  const label = t(unfinished ? 'panel.service.finish' : 'panel.service.move')
  const move = async () => {
    const yes = await confirm({
      title: t('panel.service.confirmTitle'),
      body: (
        <div className="desktop-panel-notices">
          <p className="desktop-panel-text">{t('panel.service.confirmText')}</p>
          <p className="desktop-panel-text">{t('panel.service.confirmRunning')}</p>
        </div>
      ),
      confirmLabel: label,
    })
    if (!yes) return
    await ((await act.run(bridge.moveFromService)) ? onMoved() : onRefused())
  }
  return (
    <>
      {dialog}
      <ActionError error={act.error} />
      {service === 'user' && (
        <Notice
          tone={unfinished ? 'warning' : 'info'}
          title={t(unfinished ? 'panel.service.unfinishedTitle' : 'panel.service.title')}
          action={
            <Button variant="primary" loading={act.busy} onClick={move}>
              {label}
            </Button>
          }
        >
          {t(unfinished ? 'panel.service.unfinishedText' : 'panel.service.text')}
        </Notice>
      )}
      {service === 'protected' && (
        <Notice title={t('panel.service.protectedTitle')}>{t('panel.service.protectedText')}</Notice>
      )}
      {service === 'none' && moved && <Notice tone="success">{t('panel.service.moved')}</Notice>}
    </>
  )
}

function explainedBy(service: ServiceView, unfinished: boolean) {
  if (service === 'user') return unfinished ? 'service_stopped' : 'service_user'
  return service === 'protected' ? 'service_protected' : ''
}

export function PanelApp({ bridge: app }: { bridge: Bridge }) {
  const t = usePanelT()
  const found = useReply(app.service)
  const readService = found.reload
  const bridge = useMemo(() => watchingTheService(app, readService), [app, readService])
  const { view, error, refresh } = useOverview(bridge)
  const tray = useTray(bridge, view)
  const service: ServiceView = found.error !== null ? 'unknown' : (found.data?.state ?? 'loading')
  const unfinished = service === 'user' && found.data?.active === false
  const [connecting, setConnecting] = useState<Connecting | null>(null)
  const opening = useAct()
  const [tab, setTab] = useState<Tab>('status')
  const [visited, setVisited] = useState<ReadonlySet<Tab>>(new Set<Tab>(['status']))
  const [phrase, setPhrase] = useState('')
  const [moved, setMoved] = useState(false)
  const [entering, setEntering] = useState(false)
  const [skipped, setSkipped] = useState(false)
  const title = useRef<HTMLHeadingElement>(null)
  const problem = view?.problem ?? ''
  const about = isServiceWord(problem) ? problem : ''
  const lastAbout = useRef('')
  useEffect(() => {
    if (about === lastAbout.current) return
    lastAbout.current = about
    readService()
  }, [about, readService])
  const rules = useReply(bridge.sudoRules)
  const readRules = rules.reload
  const cause = view && `${view.client} ${view.refuses}`
  const lastCause = useRef(cause)
  useEffect(() => {
    if (cause === lastCause.current) return
    const first = lastCause.current === null
    lastCause.current = cause
    if (!first) readRules()
  }, [cause, readRules])
  useShownAgain(refresh, readService, readRules)
  const refreshAll = async () => {
    await Promise.all([refresh(), readRules()])
  }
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
  const foldersAsked = view?.folders ?? 0
  const [foldersShown, setFoldersShown] = useState(0)
  if (foldersAsked > foldersShown) {
    setFoldersShown(foldersAsked)
    setSkipped(true)
    choose('access')
  }
  const readOnly = service !== 'none' && service !== 'user'
  const state = view && stateOf(view, service)
  const settling = view !== null && (view.pending !== '' || !view.paired || service === 'user')
  const askAddress = view !== null && !view.paired && view.pending === '' && !skipped
  if (askAddress && (view.server === '' || entering))
    return (
      <FirstPage bridge={bridge} onEntering={setEntering} refresh={refresh}>
        <Quit bridge={bridge} tray={tray} service={service}>
          <Button variant="ghost" onClick={() => setSkipped(true)}>
            {t('panel.title')}
          </Button>
        </Quit>
      </FirstPage>
    )
  const panel = (id: Tab) => ({ ...tabPanelProps('panel', id), className: 'desktop-panel-body', hidden: tab !== id })

  return (
    <Page layout="form">
      <PageHeader
        title={heading}
        titleRef={title}
        titleAction={
          <span className="desktop-panel-state" role="status" aria-live="polite">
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
        {view && (
          <Offer
            bridge={bridge}
            view={view}
            service={service}
            connecting={connecting}
            onConnecting={setConnecting}
            onPaired={setPhrase}
            refresh={refreshAll}
          />
        )}
        <ServiceNotice
          bridge={bridge}
          service={service}
          unfinished={unfinished}
          moved={moved}
          onMoved={async () => {
            setMoved(true)
            await Promise.all([found.reload(), refresh()])
            title.current?.focus()
          }}
          onRefused={() => Promise.all([found.reload(), refresh()])}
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
              <SudoRules bridge={bridge} view={now} service={service} reply={rules} refresh={refresh} />
              <Connection
                bridge={bridge}
                view={now}
                service={service}
                explained={explainedBy(service, unfinished)}
                connecting={connecting}
                onConnecting={setConnecting}
                onPaired={setPhrase}
                refresh={refreshAll}
              />
              {service !== 'user' && service !== 'protected' && now.paired && (
                <Work bridge={bridge} view={now} refresh={refresh} />
              )}
              <Updates bridge={bridge} update={now.update} refresh={refresh} />
            </div>
            <div {...panel('access')}>
              {visited.has('access') && (
                <>
                  <LocalAgents key={now.server} bridge={bridge} />
                  <Folders bridge={bridge} readOnly={readOnly} asked={foldersShown} />
                  <SignIns bridge={bridge} />
                  <LocalModels key={String(now.paired)} bridge={bridge} readOnly={readOnly} paired={now.paired} />
                  <Terminal bridge={bridge} readOnly={readOnly} />
                  <Settings bridge={bridge} view={now} readOnly={readOnly} refresh={refresh} />
                </>
              )}
            </div>
            <div {...panel('checks')}>
              <Checks bridge={bridge} service={service} />
              <Log lines={now.log} visible={tab === 'checks'} />
            </div>
          </>
        )}
      </Loaded>
      <Quit bridge={bridge} tray={tray} service={service} />
    </Page>
  )
}
