import { createContext, type ReactNode, useCallback, useContext, useEffect, useId, useState } from 'react'
import { type Key, useT } from '../i18n'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import './AppAbout.css'

export type AboutSection = 'effects' | 'schedules' | 'offline'

const SECTION_NAMES: Record<AboutSection, Key> = {
  effects: 'apps.effects.open',
  schedules: 'apps.schedules.title',
  offline: 'offline.title',
}

const ORDER: AboutSection[] = ['effects', 'schedules', 'offline']

const AboutContext = createContext<((section: AboutSection, needs: boolean) => void) | null>(null)

export function useAboutAttention(section: AboutSection, needs: boolean) {
  const report = useContext(AboutContext)
  useEffect(() => {
    report?.(section, needs)
    return () => report?.(section, false)
  }, [report, section, needs])
}

export function AppAbout({
  locked = false,
  onCollapseLocked,
  children,
}: {
  locked?: boolean
  onCollapseLocked?: () => void
  children: ReactNode
}) {
  const t = useT()
  const [needing, setNeeding] = useState<ReadonlySet<AboutSection>>(new Set())
  const [chosen, setChosen] = useState<boolean | null>(null)
  const bodyId = useId()
  const titleId = useId()
  const report = useCallback((section: AboutSection, needs: boolean) => {
    setNeeding((now) => {
      if (now.has(section) === needs) return now
      const next = new Set(now)
      if (needs) next.add(section)
      else next.delete(section)
      return next
    })
  }, [])
  const names = ORDER.filter((s) => needing.has(s)).map((s) => t(SECTION_NAMES[s]))
  const open = locked || (chosen ?? names.length > 0)
  const toggle = () => {
    if (locked) onCollapseLocked?.()
    setChosen(!open)
  }
  return (
    <section className="ui-about" aria-labelledby={titleId}>
      <div className="ui-about-head">
        <Heading level={2} size="subsection" id={titleId} className="ui-about-title">
          <Button
            size="sm"
            variant="ghost"
            icon={open ? 'chevron-up' : 'chevron-down'}
            aria-expanded={open}
            aria-controls={bodyId}
            onClick={toggle}
          >
            {t('apps.about.title')}
          </Button>
        </Heading>
        {names.length > 0 && (
          <p role="status" className="ui-about-attention">
            <Badge tone="warning" dot>
              {t('apps.about.attention')}
            </Badge>
            <span className="ui-about-names">{names.join(', ')}</span>
          </p>
        )}
      </div>
      <div id={bodyId} hidden={!open}>
        <div className="ui-about-body">
          <AboutContext.Provider value={report}>{children}</AboutContext.Provider>
        </div>
      </div>
    </section>
  )
}
