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
import { ApiError, errorText } from '../api'
import { format, useT } from '../i18n'
import { useMounted } from '../mounted'
import { sameSession } from '../session'
import { SECTION_LABEL } from '../shell/nav'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import './Settings.css'
import { placeholders } from '../byPlace'
import type { Key } from '../i18n'
import { Link, routePath } from '../router'
import { AreaContext, SettingsNoticeContext, type Tab, TwinContext } from './areas'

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
  const named = useRef(labels)
  named.current = labels
  const mounted = useMounted()
  const run = useCallback(
    async (change: () => Promise<unknown>): Promise<boolean> => {
      setBusy(true)
      setError(null)
      setCode(undefined)
      const same = sameSession()
      try {
        await change()
        return mounted.current && same()
      } catch (e) {
        if (mounted.current && same()) {
          setError(errorText(e, named.current))
          setCode(e instanceof ApiError ? e.code : undefined)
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

const twins: Partial<Record<Tab, { mine: Key; workspace: Key; mineHelp: Key; workspaceHelp: Key }>> = {
  providers: {
    mine: 'settings.scope.yourProviders',
    workspace: 'settings.scope.workspaceProviders',
    mineHelp: 'settings.scope.providersMine',
    workspaceHelp: 'settings.scope.providersWorkspace',
  },
  'cli-accounts': {
    mine: 'settings.scope.yourCliAccounts',
    workspace: 'settings.scope.workspaceCliAccounts',
    mineHelp: 'settings.scope.cliMine',
    workspaceHelp: 'settings.scope.cliWorkspace',
  },
  skills: {
    mine: 'settings.scope.yourSkills',
    workspace: 'settings.scope.workspaceSkills',
    mineHelp: 'settings.scope.skillsMine',
    workspaceHelp: 'settings.scope.skillsWorkspace',
  },
  search: {
    mine: 'settings.scope.yourSearch',
    workspace: 'settings.scope.workspaceSearch',
    mineHelp: 'settings.scope.searchMine',
    workspaceHelp: 'settings.scope.searchWorkspace',
  },
  dictation: {
    mine: 'settings.scope.yourDictation',
    workspace: 'settings.scope.workspaceDictation',
    mineHelp: 'settings.scope.dictationMine',
    workspaceHelp: 'settings.scope.dictationWorkspace',
  },
  storage: {
    mine: 'settings.scope.yourStorage',
    workspace: 'settings.scope.workspaceStorage',
    mineHelp: 'settings.scope.storageMine',
    workspaceHelp: 'settings.scope.storageWorkspace',
  },
}

const manageLabel: Partial<Record<Tab, Key>> = {
  search: 'settings.scope.manageSearch',
  storage: 'settings.scope.viewStorage',
}

export function SettingsTab({
  title,
  help,
  actions,
  children,
}: {
  title: string
  help?: ReactNode
  actions?: ReactNode
  children: ReactNode
}) {
  const t = useT()
  const area = useContext(AreaContext)
  const context = useContext(TwinContext)
  const twin = context && twins[context.tab]
  const isAdminPage = area === 'admin'
  if (twin) {
    title = t(isAdminPage ? twin.workspace : twin.mine)
    const scopeHelp = t(isAdminPage ? twin.workspaceHelp : twin.mineHelp)
    help =
      context?.tab === 'cli-accounts' || context?.tab === 'dictation' ? (
        <>
          {scopeHelp} {help}
        </>
      ) : (
        scopeHelp
      )
  }
  const notice = useContext(SettingsNoticeContext)
  return (
    <Page width="reading" className="settings-page">
      <PageHeader
        path={<span className="settings-path">{t(SECTION_LABEL[area])}</span>}
        title={title}
        help={help}
        actions={actions}
      />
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
  help,
  actions,
  label,
  level = 2,
  headingRef,
  children,
}: {
  title?: ReactNode
  help?: ReactNode
  actions?: ReactNode
  label?: string
  level?: 2 | 3
  headingRef?: Ref<HTMLHeadingElement>
  children?: ReactNode
}) {
  const id = useId()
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
            {title && (
              <Heading
                level={level}
                size={level === 2 ? 'section' : 'subsection'}
                id={`${id}-title`}
                ref={headingRef}
                tabIndex={headingRef ? -1 : undefined}
              >
                {title}
              </Heading>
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
