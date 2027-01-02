import { A2uiSurface, type ReactCatalogComponent } from '@a2ui/react/v0_9'
import { MessageProcessor, STRICT_VALIDATION, type SurfaceModel } from '@a2ui/web_core/v0_9'
import { setMarkdownRenderer } from '@a2ui/web_core/v0_9/basic_catalog'
import { useEffect, useEffectEvent, useId, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ApiError, type AppEffect, type DefinitionNeeds, DisplayError, errorText } from '../api'
import { t as translate, useT } from '../i18n'
import { applyUpdate, useUpdatePrompt } from '../pwa/update'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { EffectPreview } from './AppEffects'
import { keepCalculated, markCalculated } from './CalculatedField'
import { appsCatalog, unsupportedBy } from './catalog'
import { confirmedBy } from './confirmList'
import { escapeText } from './escapeText'
import { fieldLabels, keepLabelsLinked, markInvalid } from './labels'
import { useOpenModal } from './openModal'
import { AppFilesContext } from './PhotoInput'
import { pollSources, SOURCES_KEY, sourceSlots } from './sourcesPolling'
import { SubmitCaptures, SubmitCapturesContext } from './submit'
import { TextDictation, workspaceOf } from './TextDictation'
import { recordsChanged, wroteRecords } from './wrote'
import './AppLoading.css'
import './AppView.css'
import { sameLogin, steps } from '../session'
import type { ActionPayload, AppTransport } from './transport'

const RELOADING_CODES = ['app_record_conflict', 'offline_record_changed', 'app_changed']

setMarkdownRenderer(async (text) => escapeText(text))

export function AppView({
  surfaceId,
  label,
  transport,
  release,
  reloadKey = 0,
  onAction,
  frame = 'panel',
  onAgentConsentRequired,
}: {
  surfaceId: string
  label: string
  transport: AppTransport
  release?: DefinitionNeeds
  reloadKey?: number
  onAction?: () => void
  frame?: 'panel' | 'bare'
  onAgentConsentRequired?: () => Promise<boolean>
}) {
  const t = useT()
  const [error, setError] = useState<string | null>(null)
  const [saved, setSaved] = useState<{ text: string; n: number } | null>(null)
  const [refusal, setRefusal] = useState<{ n: number; label?: string }>({ n: 0 })
  const errorBox = useRef<HTMLDivElement>(null)
  const savedBox = useRef<HTMLDivElement>(null)
  const savedCount = useRef(0)
  const errorId = useId()
  const refuse = (text: string, label?: string, focus = true) => {
    setSaved(null)
    setError(text)
    setRefusal((r) => ({ n: focus ? r.n + 1 : r.n, label }))
  }
  const [simulated, setSimulated] = useState<AppEffect[] | null>(null)
  const onAgentConsentRequiredRef = useRef(onAgentConsentRequired)
  onAgentConsentRequiredRef.current = onAgentConsentRequired
  const onActionRef = useRef(onAction)
  onActionRef.current = onAction
  const [confirmDialog, confirm, dismissConfirm] = useConfirm()
  const confirmRef = useRef(confirm)
  confirmRef.current = confirm
  const dismissConfirmRef = useRef(dismissConfirm)
  dismissConfirmRef.current = dismissConfirm
  const [surface, setSurface] = useState<SurfaceModel<ReactCatalogComponent> | null>(null)
  const transportRef = useRef(transport)
  transportRef.current = transport
  const unsupported = release ? unsupportedBy(release) : []
  const blocked = unsupported.length > 0
  const [section, setSection] = useState<HTMLElement | null>(null)
  const sectionRef = useRef<HTMLElement | null>(null)
  sectionRef.current = section
  const modal = useOpenModal(section)
  const [cutShort, setCutShort] = useState(false)
  const captures = useRef(new SubmitCaptures())
  const dictation = transport.files?.uploads ? workspaceOf(transport.files.base) : null
  const [busy, setBusy] = useState(false)
  useEffect(() => captures.current.subscribe(() => setBusy(captures.current.busy)), [])
  useEffect(() => {
    if (!busy || !section) return
    const off = [...section.querySelectorAll<HTMLButtonElement>('button:not(:disabled)')].filter(
      (b) => !b.closest('[data-submit-free]'),
    )
    for (const b of off) b.disabled = true
    return () => {
      for (const b of off) b.disabled = false
    }
  }, [busy, section])

  useEffect(() => (section ? keepLabelsLinked(section) : undefined), [section])

  const refusedAt = refusal.n
  useEffect(() => {
    if (refusedAt > 0) errorBox.current?.focus()
  }, [refusedAt])

  useLayoutEffect(() => {
    if (!section || !error || !refusal.label) return
    return markInvalid(section, refusal.label, errorId)
  }, [section, error, refusal, errorId])

  useEffect(() => {
    if (saved) savedBox.current?.scrollIntoView?.({ block: 'nearest' })
  }, [saved])

  const startSurface = (surfaceId: string) => {
    let live = true
    let asked = 0
    let applied = 0
    let confirmed: string[] = []
    let watched: SurfaceModel<ReactCatalogComponent> | undefined
    let stopCalculating = () => {}
    const watch = (surface: SurfaceModel<ReactCatalogComponent> | undefined) => {
      if (surface === watched) return
      watched = surface
      setCutShort(false)
      stopCalculating()
      stopCalculating = surface ? keepCalculated(surface.dataModel) : () => {}
      surface?.onError.subscribe((e) => {
        if (e.code !== 'MAX_NODES_EXCEEDED') return
        queueMicrotask(() => live && surface === watched && setCutShort(true))
      })
    }
    const ask = () => ++asked
    const apply = (answer: unknown[], at: number) => {
      const messages = markCalculated(answer, processor.model.surfacesMap.get(surfaceId)?.dataModel.get('/_fields'))
      const current = processor.model.surfacesMap.get(surfaceId)?.dataModel.get(SOURCES_KEY)
      const kept = at < applied && current !== undefined ? structuredClone(current) : undefined
      const redrawn =
        Array.isArray(messages) &&
        messages.some((m) => (m as { createSurface?: unknown } | null)?.createSurface !== undefined) &&
        processor.model.surfacesMap.has(surfaceId)
      if (redrawn) processor.processMessages([{ version: 'v0.9', deleteSurface: { surfaceId } }])
      const errors = processor.processMessagesWithErrors(messages)
      if (errors.length > 0)
        throw new DisplayError(translate('apps.invalidScreen', { error: JSON.stringify(errors[0]) }))
      confirmed = confirmedBy(messages) ?? confirmed
      if (kept !== undefined) {
        processor.processMessages([{ version: 'v0.9', updateDataModel: { surfaceId, path: SOURCES_KEY, value: kept } }])
      }
      applied = Math.max(applied, at)
      if (!live) return
      watch(processor.model.surfacesMap.get(surfaceId))
      setSurface(processor.model.surfacesMap.get(surfaceId) ?? null)
    }
    const withRevision = (action: ActionPayload): ActionPayload => {
      const id = Number((action.context as { id?: unknown } | undefined)?.id)
      if (!Number.isInteger(id) || id < 1) return action
      const items: unknown = processor.model.surfacesMap.get(surfaceId)?.dataModel.get('/items')
      const item = Array.isArray(items) ? items.find((i) => (i as { id?: unknown })?.id === id) : undefined
      const revision = (item as { _revision?: unknown } | undefined)?._revision
      return typeof revision === 'number' ? { ...action, expectedRevision: revision } : action
    }
    const asksBefore = (action: ActionPayload) =>
      transportRef.current.asksBefore?.(action.name) === true || confirmed.includes(action.name)
    const askFirst = async (action: ActionPayload) => {
      if (!asksBefore(action)) return true
      const same = sameLogin()
      if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
      const yes = await confirmRef.current({
        title: translate('apps.screen.deleteQuestion'),
        body: translate('apps.explorer.deleteBody'),
        confirmLabel: translate('apps.explorer.deleteConfirm'),
        tone: 'danger',
      })
      const go = yes && same()
      if (!go) setTimeout(() => sectionRef.current?.focus(), 0)
      return go
    }
    const processor = new MessageProcessor<ReactCatalogComponent>(
      [appsCatalog],
      async (action) => {
        const asked = confirmed
        if (!(await askFirst(action))) return
        return run(action, asked)
      },
      { validationConfig: STRICT_VALIDATION },
    )
    const run = (action: ActionPayload, asked: string[]) =>
      captures.current.once(action, async () => {
        const s = steps()
        const login = sameLogin()
        const asking = asksBefore(action)
        try {
          if (!live || !s.ok()) return
          const prepared = await captures.current.apply(action)
          if (!s.ok()) return
          if (prepared.block) {
            refuse(prepared.block)
            return
          }
          const pressed = withRevision({ ...action, context: prepared.context ?? action.context })
          const at = ask()
          const before = structuredClone(processor.model.surfacesMap.get(surfaceId)?.dataModel.get('/items'))
          const transport = transportRef.current
          const answer = await transport.act(pressed, asked).catch(async (e: unknown) => {
            const allow = onAgentConsentRequiredRef.current
            if (!(e instanceof ApiError) || e.code !== 'app_agent_no_consent' || !allow) throw e
            if (!live || !s.ok() || !(await allow()) || !live || !s.ok()) return null
            return transport.act(pressed, asked)
          })
          if (answer === null) return
          if (!s.ok()) return
          apply(answer, at)
          setError(null)
          const after = processor.model.surfacesMap.get(surfaceId)?.dataModel.get('/items')
          const wrote =
            login() &&
            wroteRecords(answer) &&
            recordsChanged(before, after, (pressed.context as { id?: unknown } | undefined)?.id)
          setSaved(
            wrote
              ? {
                  text: translate(
                    transportRef.current.simulate
                      ? asking
                        ? 'apps.screen.deletedPreview'
                        : 'apps.screen.savedPreview'
                      : asking
                        ? 'apps.screen.deleted'
                        : 'apps.screen.saved',
                  ),
                  n: ++savedCount.current,
                }
              : null,
          )
          setSimulated(transportRef.current.simulate ? await transportRef.current.simulate(pressed) : null)
          onActionRef.current?.()
        } catch (e) {
          if (!s.ok()) return
          setSimulated(null)
          if (e instanceof ApiError && RELOADING_CODES.includes(e.code ?? '')) {
            dismissConfirmRef.current()
            try {
              const at = ask()
              apply(await transportRef.current.load(), at)
            } catch {}
          }
          const open = processor.model.surfacesMap.get(surfaceId)
          const labels = open
            ? fieldLabels(open.componentsModel.entries, (path) => open.dataModel.get(path))
            : undefined
          const named = e instanceof ApiError ? e.params?.field : undefined
          refuse(errorText(e, labels), typeof named === 'string' ? labels?.get(named) : undefined, login())
        }
      })
    let stopPolling = () => {}
    const startPolling = () => {
      const sources = transportRef.current.sources
      const slots = sourceSlots(processor.model.surfacesMap.get(surfaceId)?.dataModel.get(SOURCES_KEY))
      if (!live || !sources || slots.length === 0) return
      const unavailable = Object.fromEntries(slots.map((slot) => [slot, { _unavailable: true }]))
      let polledAt = 0
      stopPolling = pollSources({
        load: () => {
          polledAt = ask()
          return sources()
        },
        apply: (messages) => live && polledAt >= applied && apply(messages, polledAt),
        refused: () =>
          live &&
          apply([{ version: 'v0.9', updateDataModel: { surfaceId, path: SOURCES_KEY, value: unavailable } }], polledAt),
      })
    }
    const opened = ask()
    transportRef.current
      .load()
      .then((messages) => {
        apply(messages, opened)
        startPolling()
      })
      .catch((e: unknown) => live && setError(errorText(e)))
    return () => {
      live = false
      stopCalculating()
      dismissConfirmRef.current()
      stopPolling()
    }
  }

  const errorNotice = error && (
    <div ref={errorBox} id={errorId} className="ui-app-error" tabIndex={-1}>
      <Notice tone="danger">{error}</Notice>
    </div>
  )
  const savedNotice = saved && (
    <Notice key={saved.n} tone="success" live={false}>
      {saved.text}
    </Notice>
  )

  if (blocked) return <UpdateRequired label={label} unsupported={unsupported} frame={frame} />

  return (
    <>
      {confirmDialog}
      <section
        className="ui-app"
        data-frame={frame}
        aria-label={label}
        aria-busy={busy || undefined}
        tabIndex={-1}
        ref={setSection}
      >
        <SurfaceSession key={reloadKey} surfaceId={surfaceId} start={startSurface} />
        {modal &&
          createPortal(
            <>
              {errorNotice}
              <div ref={savedBox} aria-live="polite">
                {savedNotice}
              </div>
            </>,
            modal,
          )}
        {!modal && errorNotice}
        <div ref={modal ? undefined : savedBox} aria-live="polite">
          {!modal && savedNotice}
        </div>
        {cutShort && <Notice tone="warning">{t('apps.cutShort')}</Notice>}
        <AppFilesContext.Provider value={transport.files ?? null}>
          <SubmitCapturesContext.Provider value={captures.current}>
            {surface ? <A2uiSurface surface={surface} /> : !error && <AppLoading />}
          </SubmitCapturesContext.Provider>
        </AppFilesContext.Provider>
        {dictation !== null && surface && <TextDictation root={section} workspace={dictation} />}
        {simulated && <EffectPreview effects={simulated} />}
      </section>
    </>
  )
}

function SurfaceSession({ surfaceId, start }: { surfaceId: string; start: (surfaceId: string) => () => void }) {
  const run = useEffectEvent(start)
  useEffect(() => run(surfaceId), [surfaceId])
  return null
}

function UpdateRequired({
  label,
  unsupported,
  frame,
}: {
  label: string
  unsupported: string[]
  frame: 'panel' | 'bare'
}) {
  const t = useT()
  const waiting = useUpdatePrompt()
  return (
    <section className="ui-app" data-frame={frame} aria-label={label}>
      <Notice
        tone="warning"
        title={t('apps.updateRequired.title')}
        action={
          <Button
            variant="primary"
            loading={waiting === 'applying'}
            onClick={() => (waiting ? applyUpdate() : window.location.reload())}
          >
            {t('apps.updateRequired.update')}
          </Button>
        }
      >
        <p>{t('apps.updateRequired.message')}</p>
        <p className="ui-app-needs">{t('apps.updateRequired.needs', { needs: unsupported.join(', ') })}</p>
      </Notice>
    </section>
  )
}

function AppLoading() {
  const t = useT()
  return (
    <div className="ui-app-loading" role="status">
      <VisuallyHidden>{t('app.loading')}</VisuallyHidden>
      <Skeleton width="40%" />
      <Skeleton shape="block" height="var(--control-md)" />
      <Skeleton shape="block" height="var(--control-md)" />
      <Skeleton shape="block" width="30%" height="var(--control-md)" />
    </div>
  )
}
