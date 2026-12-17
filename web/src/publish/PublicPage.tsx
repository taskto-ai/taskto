import { type FormEvent, useCallback, useEffect, useRef, useState } from 'react'
import { type PublicPage as Page, readPublicPage, unlockPublicPage } from '../api'
import { useFormat, useT } from '../i18n'
import { inline, Markdown, MarkdownImages } from '../markdown'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { PageHeader } from '../ui/PageHeader'
import { Skeleton } from '../ui/Skeleton'
import { ChatSnapshot } from './ChatSnapshot'
import { splitLeadingHeading } from './leadingHeading'
import { type FormOutcome, PublicForm } from './PublicForm'
import '../knowledge/prose.css'
import './publish.css'
import { Snapshot } from './Snapshot'

type View =
  | { state: 'loading' }
  | { state: 'page'; page: Page }
  | { state: 'gone' }
  | { state: 'login' }
  | { state: 'password'; wrong?: boolean }
  | { state: 'busy' }
  | { state: 'error' }

async function read(token: string, signal: AbortSignal): Promise<View> {
  try {
    const res = await readPublicPage(token, signal)
    if (res.status === 401) {
      const data = await res.json()
      return data.code === 'publication_password_required' ? { state: 'password' } : { state: 'login' }
    }
    if (res.status === 404) return { state: 'gone' }
    if (res.status === 429) return { state: 'busy' }
    if (!res.ok) return { state: 'error' }
    return { state: 'page', page: (await res.json()) as Page }
  } catch {
    return { state: 'error' }
  }
}

export function PublicPageScreen({ token }: { token: string }) {
  const t = useT()
  const f = useFormat()
  const [password, setPassword] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [view, setView] = useState<View>({ state: 'loading' })
  const running = useRef<AbortController | null>(null)
  const draft = useRef<Record<string, unknown>>({})
  const [changed, setChanged] = useState(false)
  const load = useCallback(() => {
    running.current?.abort()
    const abort = new AbortController()
    running.current = abort
    setView({ state: 'loading' })
    read(token, abort.signal).then((next) => {
      if (!abort.signal.aborted) setView(next)
    })
  }, [token])
  useEffect(() => {
    draft.current = {}
    setChanged(false)
    load()
    return () => running.current?.abort()
  }, [load])
  const outcome = (o: FormOutcome) => {
    draft.current = 'values' in o ? o.values : {}
    setChanged(o.kind === 'changed')
    if (o.kind === 'gone') setView({ state: 'gone' })
    else if (o.kind === 'changed') load()
    else if (o.kind === 'challenge')
      setView({ state: o.code === 'publication_password_required' ? 'password' : 'login' })
  }
  useEffect(() => {
    const restored = (e: PageTransitionEvent) => {
      if (e.persisted) load()
    }
    window.addEventListener('pageshow', restored)
    return () => window.removeEventListener('pageshow', restored)
  }, [load])
  const unlock = async (e: FormEvent) => {
    e.preventDefault()
    if (submitting) return
    setSubmitting(true)
    try {
      const res = await unlockPublicPage(token, password)
      setPassword('')
      if (res.ok) load()
      else if (res.status === 401) setView({ state: 'password', wrong: true })
      else if (res.status === 429) setView({ state: 'busy' })
      else if (res.status === 404) setView({ state: 'gone' })
      else setView({ state: 'error' })
    } catch {
      setView({ state: 'error' })
    } finally {
      setSubmitting(false)
    }
  }
  const chat = view.state === 'page' && view.page.kind === 'conversation'
  const title = chat
    ? t('publish.chat.heading')
    : view.state === 'page'
      ? view.page.title
      : t('publish.public.unavailable')
  const lead = view.state === 'page' && !chat && !view.page.form ? splitLeadingHeading(view.page.content) : null
  useEffect(() => {
    document.title = title
  }, [title])

  return (
    <main className="pub">
      {view.state === 'loading' && (
        <div className="pub-page" role="status" aria-label={t('publish.public.loading')}>
          <Skeleton width="55%" height="var(--space-8)" />
          {['100%', '92%', '96%', '70%'].map((width) => (
            <Skeleton key={width} width={width} />
          ))}
        </div>
      )}
      {view.state === 'page' && (
        <MarkdownImages.Provider
          value={
            new Map(
              view.page.files
                ?.filter((file) => file.type.startsWith('image/'))
                .map((file) => [file.name, `data:${file.type};base64,${file.data}`]),
            )
          }
        >
          <article className="pub-page">
            <PageHeader
              title={lead ? inline(lead.title) : title}
              help={view.page.form ? undefined : t('publish.public.updated', { date: f.date(view.page.updated_at) })}
            />
            {chat ? (
              <ChatSnapshot messages={view.page.messages ?? []} />
            ) : view.page.form ? (
              <PublicForm
                key={view.page.form.revision}
                token={token}
                title={view.page.title}
                form={view.page.form}
                initial={draft.current}
                changed={changed}
                onOutcome={outcome}
              />
            ) : view.page.format ? (
              <Snapshot page={view.page} />
            ) : (
              <Markdown
                text={lead ? lead.rest : view.page.content}
                look="document"
                headingShift={lead ? 1 - lead.level : 1}
                headingFloor={2}
              />
            )}
          </article>
        </MarkdownImages.Provider>
      )}
      {view.state === 'password' && (
        <EmptyState level={1} title={t('publish.public.protectedTitle')}>
          <form className="pub-unlock" onSubmit={unlock}>
            <Field
              label={t('publish.public.passwordLabel')}
              error={view.wrong ? t('publish.wrongPassword') : undefined}
            >
              <Input
                type="password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                required
                maxLength={128}
                autoComplete="off"
              />
            </Field>
            <Button type="submit" disabled={submitting}>
              {t('publish.unlock')}
            </Button>
          </form>
        </EmptyState>
      )}
      {view.state === 'login' && (
        <EmptyState
          level={1}
          title={t('publish.public.loginTitle')}
          actions={
            <>
              <a href="/" target="_blank" rel="noreferrer">
                {t('publish.public.signIn')}
              </a>{' '}
              <Button onClick={load}>{t('app.tryAgain')}</Button>
            </>
          }
        >
          {t('publish.public.loginHelp')}
        </EmptyState>
      )}
      {view.state === 'gone' && (
        <EmptyState level={1} title={t('publish.public.unavailable')}>
          {t('errors.publication_not_found')}
        </EmptyState>
      )}
      {(view.state === 'busy' || view.state === 'error') && (
        <EmptyState
          level={1}
          title={t('publish.public.failed')}
          actions={<Button onClick={load}>{t('app.tryAgain')}</Button>}
        >
          {view.state === 'busy' ? t('errors.publication_rate_limited') : t('publish.public.failedHelp')}
        </EmptyState>
      )}
      <footer className="pub-footer">{t('publish.public.footer')}</footer>
    </main>
  )
}
