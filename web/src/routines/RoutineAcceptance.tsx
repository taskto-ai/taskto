import { type ReactNode, useId, useState } from 'react'
import type { Routine, RoutineCodingAgent } from '../api'
import type { ModelProvider } from '../conversations/ModelPicker'
import { type Key, useFormat, useT } from '../i18n'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Notice } from '../ui/Notice'
import { AgentName } from '../ui/providerMarks/ProviderMark'
import { Skeleton } from '../ui/Skeleton'
import { CodingFields, CodingStates } from './CodingFields'
import { CodingRules } from './CodingRules'
import { agentName, agentOf, choiceOf, codingCli, usable, withOnlyAccount } from './coding'
import { modelKey, routineWhen } from './fields'

type Props = {
  workspace: number
  routine: Routine
  agents: RoutineCodingAgent[] | undefined
  names: ModelProvider[]
  disabled: boolean
  busy: boolean
  failure: ReactNode
  onAccept: (model: Routine['model']) => void
}

export function RoutineAcceptance({ workspace, routine, agents, names, disabled, busy, failure, onAccept }: Props) {
  const t = useT()
  const f = useFormat()
  const saved = modelKey(routine.model.provider, routine.model.model_id, routine.model.account)
  const [edit, setEdit] = useState<{ saved: string; key: string } | null>(null)
  const cli = codingCli(routine.model.provider)
  const agent = agentOf(agents, cli)
  const key = edit?.saved === saved ? edit.key : withOnlyAccount(saved, agent)
  const headingId = useId()
  const { provider, model, account } = choiceOf(key)
  const ready = agent?.state === 'ready'
  const undecided = ready && account === ''
  return (
    <section className="ui-routine-review" aria-labelledby={headingId}>
      <Heading level={2} size="section" id={headingId}>
        {t('routines.coding.review')}
      </Heading>
      <p className="ui-routine-review-intro">{t('routines.coding.reviewIntro')}</p>
      <dl className="ui-routine-summary-facts">
        <dt>{t('routines.summary.prompt')}</dt>
        <dd>{routine.prompt}</dd>
        <dt>{t('routines.form.when')}</dt>
        <dd>{routineWhen(routine, f)}</dd>
        {routine.precheck && (
          <>
            <dt>{t('routines.summary.precheck')}</dt>
            <dd>
              <code>{routine.precheck}</code>
            </dd>
          </>
        )}
        <dt>{t('routines.form.notify')}</dt>
        <dd>{t(`routines.notify.${routine.notify}` as Key)}</dd>
        <dt>{t('routines.coding.agent')}</dt>
        <dd>
          <AgentName cli={cli ?? ''}>{agentName({ cli: cli ?? routine.model.provider })}</AgentName>
        </dd>
      </dl>
      {!agents && <Skeleton shape="block" height="4rem" />}
      {agent && !ready && (
        <Notice tone="warning" live={false}>
          <CodingStates workspace={workspace} agents={[agent]} />
        </Notice>
      )}
      {agent && ready && (
        <CodingFields
          agent={agent}
          names={names}
          value={key}
          onChange={(next) => setEdit({ saved, key: next })}
          disabled={disabled || busy}
        />
      )}
      {cli && <CodingRules cli={cli} precheck={routine.precheck} />}
      <p className="ui-routine-help">{t('routines.coding.again')}</p>
      {failure}
      <div className="ui-routine-form-actions">
        <Button
          variant="primary"
          loading={busy}
          disabled={disabled || !usable(key, agent)}
          onClick={() => onAccept({ provider, model_id: model, account })}
        >
          {t('routines.codingAccept')}
        </Button>
        {undecided && <p className="ui-routine-help">{t('routines.coding.accountFirst')}</p>}
      </div>
    </section>
  )
}
