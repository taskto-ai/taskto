import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import type { Me, Workspace } from '../api'
import { useT } from '../i18n'
import { InstallPanel } from '../pwa/InstallPanel'
import { Link, routePath, useNavigate, usePath, usePlacePath } from '../router'
import { SECTION_LABEL } from '../shell/nav'
import { GroupLabel } from '../ui/GroupLabel'
import { Select } from '../ui/Select'
import { AboutTab, ServerStatusTab } from './AboutTab'
import { AdoptionTab } from './AdoptionTab'
import { AgentActivityTab } from './AgentActivityTab'
import { AgentPolicyTab } from './AgentPolicyTab'
import { AgentsTab } from './AgentsTab'
import { ApprovalsTab } from './ApprovalsTab'
import { AuditTab } from './AuditTab'
import {
  type Area,
  AreaContext,
  areasFor,
  destinationLabel,
  destinationOf,
  findTab,
  navTabsOf,
  requestedTab,
  type Scope,
  SettingsNoticeContext,
  type Tab,
  type TabInfo,
  TwinContext,
  tabsOf,
  whyUnavailable,
} from './areas'
import { BudgetsTab } from './BudgetsTab'
import { CapacityTab } from './CapacityTab'
import { ChatDefaultsTab } from './ChatDefaultsTab'
import { CliAccountsTab } from './CliAccountsTab'
import { ComputersTab } from './ComputersTab'
import { ConnectionsTab } from './ConnectionsTab'
import { adoptNotice, type CarriedNotice, carryNotice, releaseNotice } from './carriedNotice'
import { DataTab, WorkspaceExportTab } from './DataTab'
import { DictationTab } from './DictationTab'
import { IntegrationEventsTab } from './EventsTab'
import { GeneralTab } from './GeneralTab'
import { IntegrationsTab } from './IntegrationsTab'
import { KeysTab } from './KeysTab'
import { LegalHoldsTab } from './LegalHoldsTab'
import { MembersTab } from './MembersTab'
import { MemoryTab } from './MemoryTab'
import { MyAgentActivityTab } from './MyAgentActivityTab'
import { NotificationsTab } from './NotificationsTab'
import { OrganizationMembersTab } from './OrganizationMembersTab'
import { OrganizationTab } from './OrganizationTab'
import { PasswordTab } from './PasswordTab'
import { PricesTab } from './PricesTab'
import { ProfileTab } from './ProfileTab'
import { ProvidersTab } from './ProvidersTab'
import { EgressContext } from './parts'
import { RoutinesTab } from './RoutinesTab'
import { SearchTab } from './SearchTab'
import { ServerTab } from './ServerTab'
import { SessionsTab } from './SessionsTab'
import { FilterBox, FilterResults, useFilterEscape } from './SettingsFilter'
import { SkillsTab } from './SkillsTab'
import { SpacesTab } from './SpacesTab'
import { StarterPacksTab } from './StarterPacksTab'
import { StorageTab } from './StorageTab'
import { TokensTab } from './TokensTab'
import { VoiceTab } from './VoiceTab'
import { WorkspaceDirectoryTab } from './WorkspaceDirectoryTab'
import './Settings.css'

function revealCurrentLink(item: HTMLLIElement | null) {
  const list = item?.closest('nav')
  if (!item || !list) return
  const reveal = () => {
    if (!list.clientHeight || (list.matches(':focus-within') && !item.matches(':focus-within'))) return
    const viewport = list.getBoundingClientRect()
    const link = item.getBoundingClientRect()
    if (link.bottom > viewport.bottom) list.scrollTop += link.bottom - viewport.bottom
    else if (link.top < viewport.top) list.scrollTop += link.top - viewport.top
  }
  reveal()
  // The chooser can switch back to the same mounted list when a pane grows.
  if (typeof ResizeObserver === 'undefined') return
  const observer = new ResizeObserver(reveal)
  observer.observe(list)
  return () => observer.disconnect()
}

export function SettingsPage({
  me,
  workspace,
  area = 'settings',
  tab,
}: {
  me: Me
  workspace: Workspace
  area?: Area
  tab?: string
}) {
  const t = useT()
  const go = useNavigate()
  const [query, setQuery] = useState('')
  const areas = areasFor(me, workspace)
  const wanted = findTab(tab, area, areas, me)
  const shownArea = wanted?.area ?? (areas.includes(area) ? area : 'settings')
  const tabs = navTabsOf(shownArea, me)
  const current = wanted ?? tabs[0]
  const destination = destinationOf(current)
  const href = (x: TabInfo) => routePath({ workspace: workspace.id, section: x.area, item: x.tab })
  const exact = shownArea === area && (tab === undefined || wanted?.tab === tab)
  const target = exact ? null : href(current)
  const groups = [...new Set(tabs.map((x) => x.group))]
  const searching = query.trim() !== ''
  const clearFilter = useCallback(() => setQuery(''), [])
  const filterKeys = useFilterEscape(query, clearFilter)
  const title = t(SECTION_LABEL[shownArea])
  const shown = usePath()
  const placed = usePlacePath()
  const frame = useRef<HTMLDivElement>(null)
  const framePath = useRef(placed)
  const groupId = useId()
  useLayoutEffect(() => {
    if (frame.current && framePath.current !== placed) frame.current.scrollTop = 0
    framePath.current = placed
  }, [placed])
  const settled = shown === placed
  const requested = requestedTab(area, tab)
  const message =
    target && (!areas.includes(area) || (!wanted && tab !== undefined))
      ? t(`settings.unavailable.${whyUnavailable(me, area, tab, requested)}`, {
          page: requested ? t(requested.label) : t(SECTION_LABEL[area]),
        })
      : null
  const [notice, setNotice] = useState<CarriedNotice | null>(() => adoptNotice(placed))
  useEffect(() => releaseNotice, [])
  useEffect(() => {
    if (target && settled) {
      const next = message ? { path: target, text: message } : null
      setNotice((previous) => (previous?.path === next?.path && previous?.text === next?.text ? previous : next))
      if (next) carryNotice(next)
      go(target, { replace: true })
    } else if (settled && notice && placed !== notice.path) {
      releaseNotice()
      setNotice(null)
    }
  }, [target, settled, go, message, notice, placed])
  const networkWorkspace =
    me.is_operator === true
      ? ((workspace.role === 'admin' ? workspace : me.workspaces.find((w) => w.role === 'admin'))?.id ?? null)
      : null
  return (
    <div className="settings-layout">
      <div className="settings-frame" ref={frame}>
        <div className="settings-side" ref={filterKeys.regionRef} data-searching={searching ? '' : undefined}>
          <div className="settings-nav-heading">
            <p className="settings-nav-title">{title}</p>
            <p className="settings-nav-description">
              {shownArea === 'server' ? t('settings.server.scope') : t(`shell.areaDescriptions.${shownArea}`)}
            </p>
          </div>
          <FilterBox value={query} onChange={setQuery} inputRef={filterKeys.inputRef} />
          {searching ? (
            <FilterResults
              query={query}
              tabs={areas.flatMap((a) => tabsOf(a, me))}
              areas={areas}
              workspace={workspace.id}
              workspaceName={workspace.name}
              current={current}
              onPick={() => setQuery('')}
            />
          ) : (
            <>
              <nav className="settings-nav" aria-label={title}>
                {groups.map((group) => {
                  const id = `${groupId}-${group}`
                  return (
                    <div key={group}>
                      <GroupLabel id={id} className="settings-nav-label">
                        {t(group)}
                      </GroupLabel>
                      <ul className="settings-nav-group" aria-labelledby={id}>
                        {tabs
                          .filter((x) => x.group === group)
                          .map((x) => (
                            <li key={x.tab} ref={x.tab === destination ? revealCurrentLink : undefined}>
                              <Link
                                className="settings-nav-link"
                                href={href(x)}
                                aria-current={
                                  x.tab === destination ? (x.tab === current.tab ? 'page' : 'true') : undefined
                                }
                              >
                                {t(destinationLabel(x))}
                              </Link>
                            </li>
                          ))}
                      </ul>
                    </div>
                  )
                })}
              </nav>
              <div className="settings-picker">
                <Select
                  aria-label={t('settings.chooseArea', { area: title })}
                  value={destination}
                  onChange={(e) => {
                    const picked = tabs.find((x) => x.tab === e.target.value)
                    if (picked) go(href(picked))
                  }}
                >
                  {groups.map((group) => (
                    <optgroup key={group} label={t(group)}>
                      {tabs
                        .filter((x) => x.group === group)
                        .map((x) => (
                          <option key={x.tab} value={x.tab}>
                            {t(destinationLabel(x))}
                          </option>
                        ))}
                    </optgroup>
                  ))}
                </Select>
                {shownArea === 'server' && <p className="settings-server-scope">{t('settings.server.scopeShort')}</p>}
              </div>
            </>
          )}
        </div>
        <EgressContext.Provider value={{ networkWorkspace }}>
          <AreaContext.Provider value={shownArea}>
            <SettingsNoticeContext.Provider value={message ?? (notice?.path === placed ? notice.text : null)}>
              <TwinContext.Provider
                value={{ tab: current.tab, workspace: workspace.id, admin: workspace.role === 'admin' }}
              >
                <Panel
                  tab={current.tab}
                  scope={current.area === 'admin' ? 'workspace' : 'mine'}
                  me={me}
                  workspace={workspace}
                />
              </TwinContext.Provider>
            </SettingsNoticeContext.Provider>
          </AreaContext.Provider>
        </EgressContext.Provider>
      </div>
    </div>
  )
}

function Panel({ tab, scope, me, workspace }: { tab: Tab; scope: Scope; me: Me; workspace: Workspace }) {
  switch (tab) {
    case 'general':
      return (
        <GeneralTab
          workspace={workspace}
          user={me.user.id}
          computers={me.computers === true}
          operator={me.is_operator === true}
        />
      )
    case 'members':
      return <MembersTab workspace={workspace.id} me={me.user.id} operator={me.is_operator === true} />
    case 'spaces':
      return <SpacesTab workspace={workspace.id} />
    case 'audit':
      return <AuditTab workspace={workspace.id} />
    case 'legal-holds':
      return <LegalHoldsTab workspace={workspace.id} />
    case 'starter-packs':
      return <StarterPacksTab workspace={workspace.id} />
    case 'routines':
      return <RoutinesTab workspace={workspace.id} />
    case 'agent-policy':
      return <AgentPolicyTab workspace={workspace.id} />
    case 'agent-activity':
      return scope === 'mine' ? (
        <MyAgentActivityTab workspace={workspace.id} />
      ) : (
        <AgentActivityTab workspace={workspace.id} />
      )
    case 'adoption':
      return <AdoptionTab workspace={workspace.id} />
    case 'storage':
      return <StorageTab workspace={workspace.id} scope={scope} admin={workspace.role === 'admin'} />
    case 'providers':
      return <ProvidersTab workspace={workspace.id} scope={scope} />
    case 'integrations':
      return (
        <IntegrationsTab
          key={workspace.id}
          user={me.user.id}
          workspace={workspace.id}
          operator={me.is_operator === true}
        />
      )
    case 'integration-approvals':
      return <ApprovalsTab workspace={workspace.id} />
    case 'integration-events':
      return <IntegrationEventsTab workspace={workspace.id} />
    case 'keys':
      return <KeysTab key={workspace.id} workspace={workspace.id} user={me.user.id} />
    case 'connections':
      return <ConnectionsTab workspace={workspace.id} admin={workspace.role === 'admin'} />
    case 'cli-accounts':
      return (
        <CliAccountsTab
          workspace={workspace.id}
          scope={scope}
          user={me.user.id}
          computers={me.computers === true}
          operator={me.is_operator === true}
        />
      )
    case 'chat-defaults':
      return <ChatDefaultsTab key={workspace.id} workspace={workspace.id} />
    case 'memory':
      return <MemoryTab key={workspace.id} workspace={workspace.id} />
    case 'agent-profiles':
      return <AgentsTab key={workspace.id + scope} workspace={workspace.id} scope={scope} />
    case 'skills':
      return (
        <SkillsTab
          key={workspace.id + scope}
          workspace={workspace.id}
          scope={scope}
          operator={me.is_operator && workspace.role === 'admin'}
        />
      )
    case 'search':
      return <SearchTab workspace={workspace.id} scope={scope} />
    case 'voice':
      return <VoiceTab workspace={workspace.id} />
    case 'budgets':
      return <BudgetsTab workspace={workspace.id} admin={workspace.role === 'admin'} scope={scope} />
    case 'prices':
      return <PricesTab workspace={workspace.id} />
    case 'dictation':
      return <DictationTab workspace={workspace.id} scope={scope} />
    case 'notifications':
      return <NotificationsTab me={me.user.id} workspace={workspace.id} timeZone={me.user.time_zone ?? ''} />
    case 'profile':
      return (
        <ProfileTab
          key={JSON.stringify([me.user.id, me.session])}
          picture={me.user.picture}
          user={me.user.id}
          session={me.session}
          name={me.user.name}
          email={me.user.email}
          locale={me.user.locale ?? ''}
          timeZone={me.user.time_zone ?? ''}
        />
      )
    case 'password':
      return <PasswordTab me={me} workspace={workspace.id} />
    case 'sessions':
      return <SessionsTab me={me} workspace={workspace.id} />
    case 'data':
      return <DataTab workspace={workspace.id} workspaces={me.workspaces} user={me.user.id} />
    case 'export':
      return <WorkspaceExportTab workspace={workspace.id} />
    case 'tokens':
      return (
        <TokensTab
          operator={me.is_operator === true}
          admin={workspace.role === 'admin'}
          hasPassword={me.has_password}
          workspace={workspace.id}
          workspaceName={workspace.name}
        />
      )
    case 'computers':
      return (
        <ComputersTab key={me.user.id} user={me.user.id} workspaces={me.workspaces} hasPassword={me.has_password} />
      )
    case 'install':
      return <InstallPanel />
    case 'about':
      return <AboutTab workspace={workspace.id} />
    case 'status':
      return <ServerStatusTab workspace={workspace.id} />
    case 'capacity':
      return <CapacityTab workspace={workspace.id} />
    case 'workspaces':
      return <WorkspaceDirectoryTab workspace={workspace.id} />
    case 'organization-members':
      return <OrganizationMembersTab me={me.user.id} />
    case 'organization':
      return <OrganizationTab workspace={workspace.id} email={me.user.email} />
    case 'email':
    case 'signin':
    case 'retention':
    case 'network':
    case 'agents':
    case 'speech':
    case 'setup':
      return <ServerTab workspace={workspace.id} session={me.session} groups={[tab]} />
  }
}
