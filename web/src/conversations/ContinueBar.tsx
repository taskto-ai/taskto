import { useId, useState } from 'react'
import {
  ApiError,
  api,
  type CliAccount,
  continueConversation,
  continueModels,
  errorText,
  type LimitWaitStatus,
} from '../api'
import { useUsageRefresh } from '../CliWindows'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameSession } from '../session'
import { Button } from '../ui/Button'
import { Select } from '../ui/Select'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { AccountPicker } from './AccountPicker'
import type { ModelRef } from './ModelPicker'
import { cliModelName, isCliDefault } from './modelNames'
import { onComputer } from './modelReadiness'
import { useKeptTextQuestion } from './useKeptTextQuestion'

const modelKey = (m: ModelRef) => JSON.stringify([m.provider, m.model_id])

export function ContinueBar({
  base,
  current,
  routine,
  accounts,
  reload,
  afterEntry,
  claim,
  onContinued,
  onPending,
}: {
  base: string
  routine?: boolean
  current: ModelRef
  accounts: CliAccount[]
  reload: () => void
  afterEntry: number
  claim: () => (m: ModelRef) => void
  onContinued: () => void
  onPending: (pending: boolean) => void
}) {
  const t = useT()
  const f = useFormat()
  const wait = useLoad(() => api<LimitWaitStatus>(`${base}/limit-wait`), [base, afterEntry])
  useUsageRefresh(wait, Boolean(wait.data?.at) || Boolean(routine && (wait.settled ?? 0) < 4))
  const id = useId()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const keptText = useKeptTextQuestion()
  const models = useLoad(() => continueModels(base), [base, afterEntry])

  const cancelWait = async () => {
    const same = sameSession()
    setBusy(true)
    setError(null)
    try {
      await api(`${base}/limit-wait`, { method: 'DELETE' })
      if (same()) wait.reload()
    } catch (e) {
      if (same()) setError(errorText(e))
    } finally {
      if (same()) setBusy(false)
    }
  }

  const run = async (model: ModelRef) => {
    setBusy(true)
    setError(null)
    onPending(true)
    const same = sameSession()
    try {
      const went = await keptText.asking(async (accepted) => {
        const choose = claim()
        const reply = await continueConversation(base, { model: { ...model, ...accepted }, after_entry: afterEntry })
        if (same()) choose(reply.model)
        return true
      })
      if (!same()) return
      if (went) onContinued()
      else setBusy(false)
    } catch (e) {
      if (!same()) return
      setBusy(false)
      setError(errorText(e))
      if (e instanceof ApiError && e.status === 409) {
        models.reload()
        onContinued()
      }
    } finally {
      onPending(false)
    }
  }

  return (
    <div className="ui-chat-continue">
      {wait.data?.at && (
        <>
          <span role="status">{t('conversations.waitingLimit', { time: f.dateTime(wait.data.at) })}</span>
          <Button size="sm" variant="ghost" onClick={cancelWait} disabled={busy}>
            {t('conversations.cancelWait')}
          </Button>
        </>
      )}
      <Button size="sm" onClick={() => run(current)} disabled={busy}>
        {t('conversations.tryAgain')}
      </Button>
      <AccountPicker
        accounts={accounts}
        reload={reload}
        current={current}
        disabled={busy}
        continuation
        onChange={run}
      />
      <VisuallyHidden>
        <label htmlFor={id}>{t('conversations.continueOn')}</label>
      </VisuallyHidden>
      <p className="ui-chat-continue-hint" id={`${id}-hint`}>
        {t('conversations.continueHint')}
      </p>
      <Select
        id={id}
        aria-describedby={`${id}-hint`}
        size="sm"
        className="ui-chat-continue-select"
        value=""
        disabled={busy}
        onChange={(e) => {
          const [provider, model_id] = JSON.parse(e.target.value) as [string, string]
          void run({ provider, model_id })
        }}
      >
        <option value="" disabled>
          {t('conversations.continueOn')}
        </option>
        {(models.data?.providers ?? []).flatMap((p) =>
          (p.models ?? [])
            .filter((m) => modelKey({ provider: p.provider, model_id: m.id }) !== modelKey(current))
            .map((m) => (
              <option key={`${p.provider} ${m.id}`} value={modelKey({ provider: p.provider, model_id: m.id })}>
                {onComputer(p)
                  ? t('conversations.continueComputer', { computer: p.name, model: m.name })
                  : isCliDefault(p.provider, m.id)
                    ? cliModelName(t, p, m)
                    : t('conversations.continueOption', { provider: p.name, model: m.name })}
              </option>
            )),
        )}
      </Select>
      {models.error && (
        <>
          <span role="alert" className="ui-chat-continue-note">
            {t('conversations.continueModelsFailed', { reason: models.error })}
          </span>
          <Button size="sm" variant="ghost" onClick={models.reload}>
            {t('conversations.continueModelsRetry')}
          </Button>
        </>
      )}
      {error && (
        <span role="alert" className="ui-chat-continue-note">
          {error}
        </span>
      )}
      {keptText.dialog}
    </div>
  )
}
