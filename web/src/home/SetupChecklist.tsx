import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react'
import { api, type Checklist, type ChecklistStep, errorText, ws } from '../api'
import { templatesPath } from '../apps/route'
import { type Key, useFormat, useT } from '../i18n'
import { installGuide, useRunningVersion } from '../installGuide'
import { useLoad } from '../load'
import { routePath } from '../router'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button, ButtonLink } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Icon } from '../ui/Icon'
import { IconButton } from '../ui/IconButton'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { toast } from '../ui/Toast'
import { VisuallyHidden } from '../ui/VisuallyHidden'

function stepPath(workspace: number, step: ChecklistStep): string {
  switch (step) {
    case 'invite':
      return routePath({ workspace, section: 'admin', item: 'members' })
    case 'provider':
      return routePath({ workspace, section: 'admin', item: 'providers' })
    case 'space':
      return routePath({ workspace, section: 'admin', item: 'spaces' })
    case 'app':
      return templatesPath(workspace)
    case 'email':
      return routePath({ workspace, section: 'server', item: 'email' })
    case 'backups':
      return routePath({ workspace, section: 'server', item: 'status' })
  }
}

const checklistPath = (workspace: number) => `${ws(workspace)}/checklist`

let changes = 0
const listeners = new Set<() => void>()

function checklistChanged() {
  changes++
  for (const listener of listeners) listener()
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

let focusWhenShown = false

function useChecklist(workspace: number) {
  const load = useLoad(() => api<Checklist>(checklistPath(workspace)), [workspace])
  const seen = useSyncExternalStore(subscribe, () => changes)
  const loaded = useRef(seen)
  const { reload } = load
  useEffect(() => {
    if (loaded.current === seen) return
    loaded.current = seen
    reload()
  }, [seen, reload])
  return load
}

export function SetupChecklist({
  workspace,
  compact = false,
  onDismissed,
  onCompleted,
}: {
  workspace: number
  compact?: boolean
  onDismissed?: () => void
  onCompleted?: () => void
}) {
  const t = useT()
  const f = useFormat()
  const list = useChecklist(workspace)
  const version = useRunningVersion()
  const [error, setError] = useState<string | null>(null)
  const [finished, setFinished] = useState(false)
  const [open, setOpen] = useState(false)
  const title = useRef<HTMLHeadingElement>(null)
  const collapsed = compact && !open
  const wasCollapsed = useRef(collapsed)
  const focusWithin = useRef(false)
  if (collapsed && !wasCollapsed.current)
    focusWithin.current = !!title.current?.closest('section')?.contains(document.activeElement)
  useLayoutEffect(() => {
    wasCollapsed.current = collapsed
    if (collapsed && focusWithin.current) title.current?.focus()
    focusWithin.current = false
  }, [collapsed])
  const data = list.data
  const shown = !!data && !data.dismissed && hasOpenSteps(data)

  const wasShown = useRef(false)
  const completed = useRef(onCompleted)
  completed.current = onCompleted
  const complete = !!data && !data.dismissed && !hasOpenSteps(data)
  useEffect(() => {
    if (complete && wasShown.current) {
      setFinished(true)
      completed.current?.()
    }
    if (shown) setFinished(false)
    wasShown.current = shown
  }, [complete, shown])

  useEffect(() => {
    if (shown && focusWhenShown) {
      focusWhenShown = false
      title.current?.focus()
    }
  }, [shown])

  const status = (
    <VisuallyHidden>
      <span role="status">{finished ? t('checklist.completed') : ''}</span>
    </VisuallyHidden>
  )
  if (!data || !shown) return status

  const run = async (change: () => Promise<unknown>) => {
    const same = sameLogin()
    let ok = false
    try {
      await change()
      ok = true
    } catch (e) {
      if (same()) setError(errorText(e))
    }
    if (!same()) return false
    if (ok) setError(null)
    checklistChanged()
    return ok
  }
  const dismiss = async () => {
    const same = sameLogin()
    const ok = await run(() => api(`${checklistPath(workspace)}/dismissed`, { method: 'PUT' }))
    if (!ok || !same()) return
    toast(t('checklist.dismissed'))
    onDismissed?.()
  }
  const toggleSkip = (step: ChecklistStep, skipped: boolean) =>
    run(() => api(`${checklistPath(workspace)}/skipped/${step}`, { method: skipped ? 'DELETE' : 'PUT' }))

  const required = data.items.filter((i) => !i.optional)
  const handled = required.filter((i) => i.state !== 'todo').length
  const first = data.items.find((i) => i.state === 'todo' && !i.optional)?.id
  const problem = error ?? list.error
  return (
    <>
      <Panel as="section" padded className="ui-checklist" aria-labelledby="ui-checklist-title">
        <div className="ui-checklist-head">
          <div className="ui-checklist-titles">
            <Heading level={2} id="ui-checklist-title" ref={title} tabIndex={-1}>
              {t('checklist.title')}
            </Heading>
            {!collapsed && <p className="ui-home-help">{t('checklist.intro')}</p>}
          </div>
          <div className="ui-checklist-actions">
            {compact && (
              <Button size="sm" variant="ghost" aria-expanded={open} onClick={() => setOpen((o) => !o)}>
                {t(open ? 'checklist.hideSteps' : 'checklist.showSteps')}
              </Button>
            )}
            <IconButton icon="close" label={t('checklist.dismiss')} onClick={dismiss} />
          </div>
        </div>
        <div className="ui-checklist-progress">
          <span className="ui-checklist-meter" aria-hidden="true">
            <span
              className="ui-checklist-meter-fill"
              style={{ inlineSize: `${required.length ? (handled / required.length) * 100 : 100}%` }}
            />
          </span>
          <p role="status" className="ui-checklist-count">
            {t('checklist.progress', { done: f.number(handled), total: f.number(required.length) })}
          </p>
        </div>
        {problem && <Notice tone="danger">{problem}</Notice>}
        {!collapsed && (
          <Rows ordered label={t('checklist.title')}>
            {data.items.map((item) => {
              const name = t(`checklist.steps.${item.id}.title` as Key)
              return (
                <Row
                  key={item.id}
                  leading={<StepMark state={item.state} />}
                  title={name}
                  detail={
                    item.id === 'email' || item.id === 'backups'
                      ? t.rich(`checklist.steps.${item.id}.text`, { link: installGuide(version, item.id) })
                      : t(`checklist.steps.${item.id}.text` as Key)
                  }
                  status={
                    <>
                      <Badge tone={item.state === 'done' ? 'success' : 'neutral'} dot={item.state === 'done'}>
                        {t(`checklist.state.${item.state}` as Key)}
                      </Badge>
                      {item.optional && <Badge>{t('checklist.optional')}</Badge>}
                    </>
                  }
                  actions={
                    item.state !== 'done' && (
                      <>
                        <ButtonLink
                          size="sm"
                          variant={item.id === first ? 'primary' : 'secondary'}
                          href={stepPath(workspace, item.id)}
                        >
                          {t(`checklist.steps.${item.id}.action` as Key)}
                        </ButtonLink>
                        <Button
                          size="sm"
                          variant="ghost"
                          aria-label={t(item.state === 'skipped' ? 'checklist.unskipNamed' : 'checklist.skipNamed', {
                            name,
                          })}
                          onClick={() => toggleSkip(item.id, item.state === 'skipped')}
                        >
                          {t(item.state === 'skipped' ? 'checklist.unskip' : 'checklist.skip')}
                        </Button>
                      </>
                    )
                  }
                />
              )
            })}
          </Rows>
        )}
      </Panel>
      {status}
    </>
  )
}

function hasOpenSteps(data: Checklist) {
  return (
    !data.complete || data.items.some((item) => (item.id === 'email' || item.id === 'backups') && item.state === 'todo')
  )
}

function StepMark({ state }: { state: Checklist['items'][number]['state'] }) {
  return (
    <span className="ui-checklist-mark" data-state={state} aria-hidden="true">
      {state === 'done' && <Icon name="check" size={14} />}
    </span>
  )
}

export function ChecklistRestore({ workspace }: { workspace: number }) {
  const t = useT()
  const list = useChecklist(workspace)
  const [error, setError] = useState<string | null>(null)
  if (!list.data?.dismissed || !hasOpenSteps(list.data)) return null
  const show = async () => {
    const same = sameLogin()
    try {
      await api(`${checklistPath(workspace)}/dismissed`, { method: 'DELETE' })
      if (!same()) return
      setError(null)
      focusWhenShown = true
    } catch (e) {
      if (!same()) return
      setError(errorText(e))
    }
    checklistChanged()
  }
  return (
    <Panel as="section" padded className="ui-home-restore" aria-labelledby="ui-home-checklist">
      <div className="ui-home-restore-text">
        <Heading level={2} id="ui-home-checklist">
          {t('checklist.title')}
        </Heading>
        <p className="ui-home-help">{t('checklist.dismissedNote')}</p>
      </div>
      {error && <Notice tone="danger">{error}</Notice>}
      <Button size="sm" onClick={show}>
        {t('checklist.show')}
      </Button>
    </Panel>
  )
}
