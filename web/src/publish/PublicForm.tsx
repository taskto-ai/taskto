import { useEffect, useMemo, useRef, useState } from 'react'
import { ApiError, DisplayError, type PublicFormView, submitPublicForm } from '../api'
import { LazyAppView } from '../apps/LazyAppView'
import type { AppTransport } from '../apps/transport'
import { has, useT } from '../i18n'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import './publish.css'

type Answers = Record<string, unknown>

export type FormOutcome =
  | { kind: 'sent' }
  | { kind: 'gone' }
  | { kind: 'challenge'; code: string | undefined; values: Answers }
  | { kind: 'changed'; values: Answers }

const SURFACE = 'public-form'

function surface(catalogId: string, form: PublicFormView, draft: Answers): unknown[] {
  const fields = Object.fromEntries(
    form.fields.map((f) => [
      f.name,
      {
        required: f.required,
        editable: false,
        ...(f.calculation ? { calculation: f.calculation } : {}),
        ...(f.type === 'string' && f.max_length ? { max_length: f.max_length } : {}),
        ...(f.type === 'choice'
          ? { options: (f.options ?? []).map((o) => ({ value: o, label: f.option_labels?.[o] ?? o })) }
          : {}),
      },
    ]),
  )
  return [
    { version: 'v0.9', createSurface: { surfaceId: SURFACE, catalogId } },
    {
      version: 'v0.9',
      updateComponents: {
        surfaceId: SURFACE,
        components: [{ id: 'root', component: 'Column', children: [form.root] }, ...form.components],
      },
    },
    {
      version: 'v0.9',
      updateDataModel: { surfaceId: SURFACE, path: '/', value: { draft, _fields: fields, items: [] } },
    },
  ]
}

export function PublicForm({
  token,
  title,
  form,
  initial,
  changed,
  onOutcome,
}: {
  token: string
  title: string
  form: PublicFormView
  initial: Answers
  changed: boolean
  onOutcome: (outcome: FormOutcome) => void
}) {
  const t = useT()
  const trap = useRef<HTMLInputElement>(null)
  const sending = useRef(false)
  const alive = useRef(true)
  const running = useRef<AbortController | null>(null)
  const draft = useRef(initial)
  const report = useRef(onOutcome)
  report.current = onOutcome
  const [sent, setSent] = useState(false)
  const [pending, setPending] = useState(false)
  const [round, setRound] = useState(0)
  useEffect(() => {
    alive.current = true
    return () => {
      alive.current = false
      running.current?.abort()
    }
  }, [])

  const transport = useMemo<AppTransport>(
    () => ({
      load: async () => {
        const { APPS_CATALOG_ID } = await import('../apps/catalog')
        return surface(APPS_CATALOG_ID, form, draft.current)
      },
      act: async (action) => {
        if (sending.current) return []
        sending.current = true
        setPending(true)
        const context = (action.context ?? {}) as Answers
        const values = Object.fromEntries(
          form.fields
            .filter((f) => !f.calculation && context[f.name] !== undefined)
            .map((f) => [f.name, context[f.name]]),
        )
        const controller = new AbortController()
        running.current = controller
        try {
          let res: Response
          try {
            res = await submitPublicForm(
              token,
              { revision: form.revision, values, website: trap.current?.value ?? '' },
              controller.signal,
            )
          } catch {
            if (!alive.current) return []
            throw new DisplayError(t('publish.form.unconfirmed'))
          }
          if (!alive.current) return []
          if (res.status === 201) {
            setSent(true)
            report.current({ kind: 'sent' })
            return []
          }
          const body = (await res.json().catch(() => null)) as { code?: string } | null
          if (!alive.current) return []
          const code = body?.code
          if (res.status === 401) report.current({ kind: 'challenge', code, values })
          else if (res.status === 404) report.current({ kind: 'gone' })
          else if (res.status === 409 && code === 'publication_form_changed')
            report.current({ kind: 'changed', values })
          else if (code && has(`errors.${code}`)) throw new ApiError(res.status, code, body)
          else throw new DisplayError(t('publish.form.failed'))
          return []
        } finally {
          sending.current = false
          setPending(false)
        }
      },
    }),
    [token, form, t],
  )

  return (
    <>
      <div role="status">
        {sent && (
          <EmptyState
            title={t('publish.form.thanks')}
            actions={
              <Button
                onClick={() => {
                  draft.current = {}
                  setSent(false)
                  setRound((n) => n + 1)
                }}
              >
                {t('publish.form.another')}
              </Button>
            }
          >
            {t('publish.form.thanksHelp')}
          </EmptyState>
        )}
      </div>
      {!sent && (
        <>
          {changed && <Notice tone="warning">{t('publish.form.changed')}</Notice>}
          <div inert={pending}>
            <LazyAppView key={round} surfaceId={SURFACE} label={title} transport={transport} frame="bare" />
          </div>
          <div className="pub-trap" aria-hidden="true" inert>
            <Input ref={trap} name="q_contact" tabIndex={-1} autoComplete="off" />
          </div>
        </>
      )}
    </>
  )
}
