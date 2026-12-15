import { useId } from 'react'
import { api, type HomeView, ws } from '../api'
import { AppAvatar } from '../apps/AppAvatar'
import { appPath } from '../apps/route'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { NavLink } from '../shell/NavLink'
import { initialsAmong } from '../ui/Avatar'
import { GroupLabel } from '../ui/GroupLabel'
import { useHomeVersion } from './store'

export function PinnedNav({ workspace, path }: { workspace: number; path: string }) {
  const version = useHomeVersion()
  const home = useLoad(() => api<HomeView>(`${ws(workspace)}/home`), [workspace, version])
  const t = useT()
  const title = useId()
  const pins = (home.data?.pins ?? []).filter((p) => p.state === 'ready')
  if (pins.length === 0) return null
  const labels = pins.map((p) => p.label || p.app_name)
  const artwork = pins.map((p) => p.app_icon?.normalize('NFC').replaceAll('\uFE0F', '') ?? '')
  const letters = initialsAmong(labels)
  const used = new Set<string>()
  const compact = letters.map((text, i) => {
    if (artwork[i] && artwork.indexOf(artwork[i]) === artwork.lastIndexOf(artwork[i])) return undefined
    const mark = text && !used.has(text) ? text : `#${i + 1}`
    used.add(mark)
    return mark
  })
  return (
    <section className="ui-shell-pins" aria-labelledby={title}>
      <GroupLabel as="h2" id={title} className="ui-shell-group-title">
        {t('shell.pinned')}
      </GroupLabel>
      <ul className="ui-shell-pin-list">
        {pins.map((p, i) => {
          const href = appPath(workspace, p.space_id, p.app_id, p.screen)
          return (
            <li key={`${p.source}:${p.id ?? p.default_id}`}>
              <NavLink
                href={href}
                current={href === path}
                leading={
                  compact[i] === undefined ? (
                    <AppAvatar name={p.app_name} icon={p.app_icon} size="sm" decorative />
                  ) : (
                    <>
                      <AppAvatar
                        name={p.app_name}
                        icon={p.app_icon}
                        className="ui-shell-pin-art"
                        size="sm"
                        decorative
                      />
                      <AppAvatar
                        name={labels[i]}
                        letters={compact[i]}
                        className="ui-shell-pin-mark"
                        size="sm"
                        decorative
                      />
                    </>
                  )
                }
                label={labels[i]}
                userText
              />
            </li>
          )
        })}
      </ul>
    </section>
  )
}
