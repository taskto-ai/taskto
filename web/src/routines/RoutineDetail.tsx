import { useState } from 'react'
import { api, errorText, type Routine, ws } from '../api'
import { scheduleWhen } from '../apps/scheduleLines'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { steps } from '../session'
import { Badge } from '../ui/Badge'
import { Button, ButtonLink } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Heading } from '../ui/Heading'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { fieldsFrom } from './fields'
import { RoutineForm } from './RoutineForm'

type Props = {
  workspace: number
  id: number
  backHref: string
  onChanged: () => void
  onDeleted: () => void
}

export function RoutineDetail({ workspace, id, backHref, onChanged, onDeleted }: Props) {
  const t = useT()
  const f = useFormat()
  const base = `${ws(workspace)}/routines/${id}`
  const routine = useLoad(() => api<Routine>(base), [base])
  const mounted = useMounted()
  const [busy, setBusy] = useState<'pause' | 'delete' | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [saved, setSaved] = useState(false)
  const [confirmDialog, confirm] = useConfirm()

  const changed = () => {
    routine.reload()
    onChanged()
  }

  const togglePause = async (r: Routine) => {
    setBusy('pause')
    setError(null)
    setSaved(false)
    const s = steps(mounted)
    try {
      await api<Routine>(base, { method: 'PATCH', body: { paused: r.paused_at === null } })
      if (s.ok()) changed()
    } catch (e) {
      if (s.ok()) setError(errorText(e))
    } finally {
      if (mounted.current) setBusy(null)
    }
  }

  const remove = async (r: Routine) => {
    const yes = await confirm({
      title: t('routines.deleteTitle'),
      body: t('routines.deleteConfirm', { title: r.title }),
      confirmLabel: t('routines.delete'),
      tone: 'danger',
    })
    if (!yes || !mounted.current) return
    setBusy('delete')
    setError(null)
    const s = steps(mounted)
    try {
      await api<void>(base, { method: 'DELETE' })
      if (s.ok()) {
        onChanged()
        onDeleted()
      }
    } catch (e) {
      if (s.ok()) setError(errorText(e))
    } finally {
      if (mounted.current) setBusy(null)
    }
  }

  if (!routine.data) {
    return (
      <section className="ui-routine-detail" aria-busy={!routine.error}>
        <BackLink href={backHref} />
        {routine.error ? <Retry message={routine.error} onRetry={routine.reload} /> : <Skeleton width="60%" />}
      </section>
    )
  }

  const r = routine.data
  const paused = r.paused_at !== null

  return (
    <section className="ui-routine-detail" aria-labelledby={`routine-${id}-title`}>
      {confirmDialog}
      <BackLink href={backHref} />
      <header className="ui-routine-head">
        <Heading level={2} size="title" id={`routine-${id}-title`}>
          {r.title}
        </Heading>
        {paused && <Badge tone="neutral">{t('routines.paused')}</Badge>}
      </header>
      <p className="ui-routine-when">{scheduleWhen(r.calendar, f)}</p>
      <div className="ui-routine-actions">
        <Button
          icon={paused ? 'check' : 'stop'}
          onClick={() => togglePause(r)}
          loading={busy === 'pause'}
          disabled={busy === 'delete'}
        >
          {t(paused ? 'routines.resume' : 'routines.pause')}
        </Button>
        <Button
          variant="danger"
          icon="close"
          onClick={() => remove(r)}
          loading={busy === 'delete'}
          disabled={busy === 'pause'}
        >
          {t('routines.delete')}
        </Button>
      </div>
      {error && <Notice tone="danger">{error}</Notice>}
      <Heading level={3} size="section">
        {t('routines.settings')}
      </Heading>
      {saved && <Notice tone="success">{t('routines.saved')}</Notice>}
      <RoutineForm
        key={r.updated_at}
        workspace={workspace}
        routineId={id}
        initial={fieldsFrom(r)}
        submitLabel={t('routines.form.save')}
        onSaved={() => {
          setSaved(true)
          changed()
        }}
      />
    </section>
  )
}

export function BackLink({ href }: { href: string }) {
  const t = useT()
  return (
    <ButtonLink href={href} icon="back" variant="ghost" size="sm" className="ui-routine-back">
      {t('routines.title')}
    </ButtonLink>
  )
}

function Retry({ message, onRetry }: { message: string; onRetry: () => void }) {
  const t = useT()
  return (
    <Notice
      tone="danger"
      action={
        <Button size="sm" onClick={onRetry}>
          {t('routines.retry')}
        </Button>
      }
    >
      {message}
    </Notice>
  )
}
