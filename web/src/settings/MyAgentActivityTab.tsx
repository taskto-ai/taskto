import { useState } from 'react'
import { type AgentActivityMine, agentActivityMinePath, api } from '../api'
import { useClock } from '../clock'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { MemberNotice } from './AgentActivityNotice'
import { Figures, firstDay, hasActivity, MembersTable, type Range, RangeField } from './AgentActivityTab'
import { Alert, Loading, Section, SettingsTab } from './parts'

export function MyAgentActivityTab({ workspace }: { workspace: number }) {
  const t = useT()
  const clock = useClock()
  const [range, setRange] = useState<Range>(30)
  const mine = useLoad(
    () => api<AgentActivityMine>(`${agentActivityMinePath(workspace)}?from=${firstDay(clock.now(), range)}`),
    [workspace, range],
  )
  const report = mine.error ? undefined : mine.data
  const title = t('settings.agentActivity.mine.counts')
  return (
    <SettingsTab
      title={t('settings.agentActivity.mine.title')}
      actions={
        <Button disabled={mine.loading} onClick={mine.reload}>
          {t('settings.agentActivity.refresh')}
        </Button>
      }
    >
      <MemberNotice workspace={workspace} />
      <Alert error={mine.error} />
      <RangeField range={range} onChange={setRange} />
      {!report && !mine.error && <Loading lines={4} />}
      {report && (
        <div className="agent-activity">
          <Section title={title}>
            {hasActivity(report.member) ? (
              <MembersTable members={[report.member]} caption={title} />
            ) : (
              <EmptyState title={t('settings.agentActivity.members.empty')} />
            )}
          </Section>
          <Figures members={[report.member]} tools={report.member.days} recorded={report.denials_recorded} own />
        </div>
      )}
    </SettingsTab>
  )
}
