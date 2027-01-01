import {
  createContext,
  type ReactNode,
  type Ref,
  useCallback,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
} from 'react'
import { ApiError, errorText, NetworkError } from '../api'
import { useReconnectClear } from '../connection'
import { format, useT } from '../i18n'
import { useMounted } from '../mounted'
import { sameSession } from '../session'
import { SECTION_LABEL } from '../shell/nav'
import { Button } from '../ui/Button'
import { Disclosure } from '../ui/Disclosure'
import { EmptyState, type EmptyStateProps } from '../ui/EmptyState'
import { Heading } from '../ui/Heading'
import { Icon } from '../ui/Icon'
import { InfoTip } from '../ui/InfoTip'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import { Panel } from '../ui/Panel'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import './Settings.css'
import { placeholders } from '../byPlace'
import type { Key } from '../i18n'
import { Link, routePath } from '../router'
import { Tabs } from '../ui/Tabs'
import {
  type Area,
  AreaContext,
  destinationLabel,
  SettingsNoticeContext,
  SUBTAB_LABELS,
  subTabsOf,
  type Tab,
  TwinContext,
  twins,
} from './areas'

export const EgressContext = createContext<{ networkWorkspace: number | null } | null>(null)

export function EgressMessage({ code, fallback }: { code?: string; fallback: string }) {
  const context = useContext(EgressContext)
  const t = useT()
  if (code !== 'egress_refused') return <>{fallback}</>
  return (
    <>
      {t('errors.egress_refused')}{' '}
      {context?.networkWorkspace != null ? (
        <Link href={routePath({ workspace: context.networkWorkspace, section: 'server', item: 'network' })}>
          {t('errors.egress_network')}
        </Link>
      ) : (
        t('errors.egress_contact')
      )}
    </>
  )
}

export function useAction(labels?: ReadonlyMap<string, string>) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [code, setCode] = useState<string | undefined>(undefined)
  const [network, setNetwork] = useState(false)
  useReconnectClear(network, () => {
    setError(null)
    setNetwork(false)
  })
  const named = useRef(labels)
  named.current = labels
  const mounted = useMounted()
  const run = useCallback(
    async (change: () => Promise<unknown>): Promise<boolean> => {
      setBusy(true)
      setError(null)
      setCode(undefined)
      setNetwork(false)
      const same = sameSession()
      try {
        await change()
        return mounted.current && same()
      } catch (e) {
        if (mounted.current && same()) {
          setError(errorText(e, named.current))
          setCode(e instanceof ApiError ? e.code : undefined)
          setNetwork(e instanceof NetworkError)
        }
        return false
      } finally {
        if (mounted.current) setBusy(false)
      }
    },
    [mounted],
  )
  return { busy, error, code, run }
}

export function Alert({ error, code }: { error: string | null | undefined; code?: string }) {
  if (!error) return null
  return (
    <Notice tone="danger">
      <EgressMessage code={code} fallback={error} />
    </Notice>
  )
}

export function FormError({ error, code }: { error: string | null | undefined; code?: string }) {
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (error) box.current?.focus()
  }, [error])
  if (!error) return null
  return (
    <div ref={box} tabIndex={-1} className="settings-form-error">
      <Notice tone="danger">
        <EgressMessage code={code} fallback={error} />
      </Notice>
    </div>
  )
}

function SubNav({ area, tab, workspace }: { area: Area; tab: Tab; workspace: number }) {
  const t = useT()
  const row = useRef<HTMLDivElement>(null)
  useEffect(() => {
    row.current
      ?.querySelector(`[aria-current="page"][href$="/${tab}"]`)
      ?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [tab])
  const members = subTabsOf(area, tab)
  const head = members.find((x) => x.parent === undefined)
  if (!head) return null
  return (
    <div ref={row} className="settings-subnav">
      <Tabs
        label={t(destinationLabel(head))}
        value={tab}
        items={members.map((x) => ({
          id: x.tab,
          label: t(SUBTAB_LABELS[x.tab] ?? x.label),
          href: routePath({ workspace, section: x.area, item: x.tab }),
        }))}
      />
    </div>
  )
}

const manageLabel: Partial<Record<Tab, Key>> = {
  search: 'settings.scope.manageSearch',
  storage: 'settings.scope.viewStorage',
  'agent-activity': 'settings.agentActivity.mine.workspace',
}

export function SettingsTab({
  title,
  titleAction,
  help,
  actions,
  children,
}: {
  title: string
  titleAction?: ReactNode
  help?: ReactNode
  actions?: ReactNode
  children: ReactNode
}) {
  const t = useT()
  const area = useContext(AreaContext)
  const context = useContext(TwinContext)
  const twin = context && twins[context.tab]
  const isAdminPage = area === 'admin'
  const head = context && subTabsOf(area, context.tab).find((x) => x.parent === undefined)
  if (head && head.tab === context?.tab) title = t(destinationLabel(head))
  if (twin) {
    title = t(isAdminPage ? twin.workspace : twin.mine)
    help = t(isAdminPage ? twin.workspaceHelp : twin.mineHelp)
  }
  const notice = useContext(SettingsNoticeContext)
  return (
    <Page layout="collection" className="settings-page">
      <PageHeader
        path={<span className="settings-path">{t(SECTION_LABEL[area])}</span>}
        title={title}
        titleAction={titleAction}
        help={help}
        actions={actions}
      />
      {context && <SubNav area={area} tab={context.tab} workspace={context.workspace} />}
      {notice && <Notice tone="info">{notice}</Notice>}
      {twin && context && (
        <p className="settings-muted">
          {isAdminPage || context.admin ? (
            <Link
              href={routePath({
                workspace: context.workspace,
                section: isAdminPage ? 'settings' : 'admin',
                item: context.tab,
              })}
            >
              {t(isAdminPage ? 'settings.scope.personal' : (manageLabel[context.tab] ?? 'settings.scope.manage'))}
            </Link>
          ) : (
            t('settings.scope.managed')
          )}
        </p>
      )}
      {children}
    </Page>
  )
}

export function Section({
  title,
  titleAction,
  help,
  actions,
  label,
  level = 2,
  headingRef,
  children,
}: {
  title?: ReactNode
  titleAction?: ReactNode
  help?: ReactNode
  actions?: ReactNode
  label?: string
  level?: 2 | 3
  headingRef?: Ref<HTMLHeadingElement>
  children?: ReactNode
}) {
  const id = useId()
  const heading = title && (
    <Heading
      level={level}
      size={level === 2 ? 'section' : 'subsection'}
      id={`${id}-title`}
      ref={headingRef}
      tabIndex={headingRef ? -1 : undefined}
    >
      {title}
    </Heading>
  )
  return (
    <section
      className="settings-section"
      data-level={level}
      aria-labelledby={title ? `${id}-title` : undefined}
      aria-label={title ? undefined : label}
    >
      {(title || actions) && (
        <header className="settings-section-head">
          <div className="settings-section-titles">
            {titleAction ? (
              <div className="settings-title-row">
                {heading}
                {titleAction}
              </div>
            ) : (
              heading
            )}
            {help && <p className="settings-section-help">{help}</p>}
          </div>
          {actions && <div className="settings-section-actions">{actions}</div>}
        </header>
      )}
      {!title && !actions && help && <p className="settings-section-help">{help}</p>}
      {children}
    </section>
  )
}

export function AboutTip({ name, size, children }: { name: string; size?: 'md' | 'sm'; children: ReactNode }) {
  const t = useT()
  return (
    <InfoTip size={size} label={t('common.aboutNamed', { name })}>
      {children}
    </InfoTip>
  )
}

export function Fold({
  summary,
  open,
  className,
  children,
}: {
  summary: ReactNode
  open?: boolean
  className?: string
  children: ReactNode
}) {
  return (
    <details className={className ? `settings-fold ${className}` : 'settings-fold'} open={open}>
      <summary>
        <span>{summary}</span>
        <Icon name="chevron-down" size={14} />
      </summary>
      <div className="settings-fold-body">{children}</div>
    </details>
  )
}

export function MoreAbout({ children, label }: { children: ReactNode; label: string }) {
  return (
    <Disclosure look="text" summary={label}>
      <div className="settings-more-body">{children}</div>
    </Disclosure>
  )
}

export function Empty(props: EmptyStateProps) {
  return (
    <Panel>
      <EmptyState {...props} />
    </Panel>
  )
}

export function FilterRow({ children }: { children: ReactNode }) {
  return <div className="settings-filter-row">{children}</div>
}

export function Loading({ lines = 3 }: { lines?: number }) {
  const t = useT()
  return (
    <div className="settings-loading" role="status" aria-busy="true">
      <VisuallyHidden>{t('app.loading')}</VisuallyHidden>
      {placeholders(lines).map(({ key, place: i }) => (
        <Skeleton key={key} width={i === lines - 1 ? '60%' : '100%'} />
      ))}
    </div>
  )
}

export function day(time: string): string {
  const d = new Date(time)
  return Number.isNaN(d.getTime()) ? time : format().date(d)
}

export function CopyButton({
  text,
  name,
  size = 'md',
  onCopied,
}: {
  text: string
  name?: string
  size?: 'md' | 'sm'
  onCopied?: () => void
}) {
  const t = useT()
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const timer = setTimeout(() => setCopied(false), 2000)
    return () => clearTimeout(timer)
  }, [copied])
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text)
      setCopied(true)
      onCopied?.()
    } catch {}
  }
  return (
    <Button
      size={size}
      icon={copied ? 'check' : 'copy'}
      aria-label={name ? t('common.copyNamed', { name }) : undefined}
      onClick={copy}
    >
      {copied ? t('common.copied') : t('common.copy')}
    </Button>
  )
}

export function CopyField({ value, label, name }: { value: string; label: string; name?: string }) {
  return (
    <div className="settings-copy">
      <Input readOnly value={value} aria-label={label} onFocus={(e) => e.target.select()} spellCheck={false} />
      <CopyButton text={value} name={name} />
    </div>
  )
}

export function Facts({ items }: { items: { term: ReactNode; value: ReactNode; key?: string }[] }) {
  return (
    <dl className="settings-facts">
      {items.map((x, i) => (
        <div key={x.key ?? i} className="settings-fact">
          <dt>{x.term}</dt>
          <dd>{x.value}</dd>
        </div>
      ))}
    </dl>
  )
}

export function FormActions({ children }: { children: ReactNode }) {
  return <div className="settings-actions">{children}</div>
}

export function useRefocus(data: unknown) {
  const heading = useRef<HTMLHeadingElement>(null)
  const [pending, setPending] = useState<{ shown: unknown } | null>(null)
  useEffect(() => {
    if (!pending || Object.is(pending.shown, data)) return
    setPending(null)
    heading.current?.focus()
  }, [pending, data])
  return { heading, after: () => setPending({ shown: data }) }
}
