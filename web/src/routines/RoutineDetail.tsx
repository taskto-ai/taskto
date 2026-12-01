import { useState } from 'react'
import { api, type Routine, ws } from '../api'
import { scheduleWhen } from '../apps/scheduleLines'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button, ButtonLink } from '../ui/Button'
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
}

export function RoutineDetail({ workspace, id, backHref, onChanged }: Props) {
  const t = useT()
  const f = useFormat()
  const routine = useLoad(() => api<Routine>(`${ws(workspace)}/routines/${id}`), [workspace, id])
  const [saved, setSaved] = useState(false)

  if (!routine.data) {
    return (
      <section className="ui-routine-detail" aria-busy={!routine.error}>
        <BackLink href={backHref} visible={!!routine.error} />
        {routine.error ? <Retry message={routine.error} onRetry={routine.reload} /> : <Skeleton width="60%" />}
      </section>
    )
  }

  const r = routine.data

  return (
    <section className="ui-routine-detail" aria-labelledby={`routine-${id}-title`}>
      <BackLink href={backHref} />
      <header className="ui-routine-head">
        <Heading level={2} size="title" id={`routine-${id}-title`}>
          {r.title}
        </Heading>
        {r.paused_at !== null && <Badge tone="neutral">{t('routines.paused')}</Badge>}
      </header>
      <p className="ui-routine-when">{scheduleWhen(r.calendar, f)}</p>
      {routine.error && <Retry message={routine.error} onRetry={routine.reload} />}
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
          routine.reload()
          onChanged()
        }}
      />
    </section>
  )
}

export function BackLink({ href, visible = false }: { href: string; visible?: boolean }) {
  const t = useT()
  return (
    <ButtonLink
      href={href}
      icon="back"
      variant="ghost"
      size="sm"
      className={visible ? 'ui-routine-back ui-routine-back-shown' : 'ui-routine-back'}
    >
      {t('routines.title')}
    </ButtonLink>
  )
}

export function Retry({ message, onRetry }: { message: string; onRetry: () => void }) {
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
