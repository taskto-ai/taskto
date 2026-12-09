import { useState } from 'react'
import { api, BROWSER, type BrowserStatus, codeText, errorText } from '../api'
import { useT } from '../i18n'
import type { Loaded } from '../load'
import { Button } from '../ui/Button'
import { ConfirmDialog } from '../ui/ConfirmDialog'
import { Heading } from '../ui/Heading'
import { IconButton } from '../ui/IconButton'
import { Notice } from '../ui/Notice'
import { BrowserLocation } from './BrowserLocation'
import { BrowserRoute } from './BrowserRoute'
import './Browser.css'
import { useComputers, whereOf } from './computers'
import { LiveView } from './LiveView'
import type { RFBConstructor } from './novnc'
import { useNodeList } from './useNodeList'

const CHROME_WHY = [
  'not_absolute',
  'not_a_program',
  'writable',
  'foreign_owner',
  'in_working_directory',
  'unreadable',
] as const

type ChromeWhy = (typeof CHROME_WHY)[number]

const chromeWhyOf = (detail: string | undefined): ChromeWhy | undefined => CHROME_WHY.find((why) => why === detail)

export function BrowserPanel({
  status,
  interactive,
  onInteractive,
  onClose,
  load,
  workspace,
  locating: lifted,
  onLocating,
}: {
  locating?: boolean
  onLocating?: (on: boolean) => void
  workspace?: number
  status: Loaded<BrowserStatus>
  interactive: boolean
  onInteractive: (on: boolean) => void
  onClose: () => void
  load?: () => Promise<RFBConstructor>
}) {
  const t = useT()
  const [busy, setBusy] = useState(false)
  const [own, setOwn] = useState(false)
  const locating = lifted ?? own
  const setLocating = onLocating ?? setOwn
  const [error, setError] = useState<string | null>(null)
  const [confirmStop, setConfirmStop] = useState(false)
  const st = status.data
  const computers = useComputers()
  const nodes = useNodeList(computers && Boolean(st?.location || st?.route))
  const where = whereOf(status, computers)
  const personal = st?.browsers?.personal
  const onServer = where?.kind === 'server'
  const onComputer = where?.kind === 'computer'
  const pinnedToComputer = computers && st?.location?.kind === 'computer'
  const personalReason = onComputer ? personal?.reason : undefined
  const chromeWhy = personalReason === 'no_chrome' ? chromeWhyOf(personal?.detail) : undefined
  const noChromeHere =
    personalReason === 'no_chrome' && (st?.enabled === true || st?.reason_code === 'browser_not_installed')
  const mayAct = !busy && !locating
  const act = async (what: 'start' | 'stop') => {
    setBusy(true)
    setError(null)
    try {
      await api(`${BROWSER}/${what}`, {
        method: 'POST',
        body: { browser: 'personal' },
      })
      if (what === 'stop') onInteractive(false)
      status.reload()
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="ui-browser" aria-label={t('browser.yours')}>
      <div className="ui-browser-head">
        <Heading level={3} size="subsection" className="ui-browser-title">
          {t('browser.yours')}
        </Heading>
        {personal?.running && onServer && (
          <Button size="sm" variant="ghost" disabled={locating} onClick={() => onInteractive(!interactive)}>
            {interactive ? t('browser.giveBack') : t('browser.takeOver')}
          </Button>
        )}
        {personal?.running && (onServer || onComputer) && (
          <Button size="sm" variant="ghost" disabled={!mayAct} onClick={() => setConfirmStop(true)}>
            {t('browser.stop')}
          </Button>
        )}
        <IconButton icon="close" size="sm" label={t('browser.close')} onClick={onClose} />
      </div>
      <ConfirmDialog
        open={confirmStop}
        title={t('browser.stopTitle')}
        confirmLabel={t('browser.stop')}
        tone="danger"
        busy={busy}
        onCancel={() => setConfirmStop(false)}
        onConfirm={() => {
          setConfirmStop(false)
          void act('stop')
        }}
      >
        {t('browser.stopDescription')}
      </ConfirmDialog>
      {(error ?? status.error) && <Notice tone="danger">{error ?? status.error}</Notice>}
      {computers && st?.location && (
        <BrowserLocation
          status={st}
          nodes={nodes}
          workspace={workspace}
          onBusy={setLocating}
          onRefresh={status.reload}
          locked={locating}
          onChanged={() => {
            onInteractive(false)
            status.reload()
          }}
        />
      )}
      {computers && st?.route && !status.error && (!pinnedToComputer || st.route.state !== 'direct') && (
        <BrowserRoute
          route={st.route}
          nodes={nodes}
          offOnly={pinnedToComputer}
          onBusy={setLocating}
          onRefresh={status.reload}
          locked={locating || status.loading === true}
          onChanged={() => {
            onInteractive(false)
            status.reload()
          }}
        />
      )}
      {computers && nodes.error && (st?.location || st?.route) && (
        <Notice
          tone="danger"
          action={
            <Button size="sm" variant="ghost" onClick={nodes.reload}>
              {t('browser.route.retry')}
            </Button>
          }
        >
          {t('browser.route.computersFailed')}
        </Notice>
      )}
      {computers && where === null && !status.error && (
        <p className="ui-browser-note">{t('browser.location.checking')}</p>
      )}
      {st && !st.enabled && !noChromeHere && (computers ? where !== null : true) && (
        <p className="ui-browser-note">
          {st.reason &&
            codeText(st.reason_code, undefined, computers ? t('browser.location.statusUnknown') : st.reason)}
        </p>
      )}
      {st?.enabled && onComputer && personalReason === 'no_display' && (
        <p className="ui-browser-note">{codeText('browser_no_display', undefined, '')}</p>
      )}
      {onComputer && noChromeHere && (
        <p className="ui-browser-note">
          {chromeWhy === undefined ? t('browser.location.noChrome') : t(`browser.location.noChromeWhy.${chromeWhy}`)}
        </p>
      )}
      {st?.enabled && !personal?.available && !personalReason && where !== null && (
        <p className="ui-browser-note">{t('browser.notInstalled')}</p>
      )}
      {computers && (where?.kind === 'computer' || (where === null && status.error)) && (
        <div className="ui-browser-actions">
          <Button size="sm" variant="ghost" onClick={status.reload}>
            {t('browser.location.refresh')}
          </Button>
        </div>
      )}
      {st?.enabled && personal?.available && !personal.running && where !== null && (
        <div className="ui-browser-start">
          <p className="ui-browser-note">{t('browser.notRunning')}</p>
          <Button size="sm" disabled={!mayAct} onClick={() => act('start')}>
            {t('browser.start')}
          </Button>
        </div>
      )}
      {personal?.running && onComputer && (
        <p className="ui-browser-note">
          {t('browser.location.running', {
            name: where.name ?? t('browser.location.unknownComputer'),
          })}
        </p>
      )}
      {personal?.running && onServer && (
        <>
          {interactive && <Notice tone="neutral">{t('browser.youHaveIt')}</Notice>}
          <LiveView interactive={interactive} load={load} onClosed={status.reload} />
        </>
      )}
    </section>
  )
}
