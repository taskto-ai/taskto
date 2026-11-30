import { useT } from '../i18n'
import { IconButton } from '../ui/IconButton'
import '../ui/Tabs.css'

export const tabDomId = (id: string) => `desk-tab-${id}`
export const panelDomId = (group: string) => `desk-panel-${group}`

export function TabStrip({
  group,
  tabs,
  active,
  closable,
  onActivate,
  onClose,
  onNew,
  onSplit,
}: {
  group: string
  tabs: { id: string; title: string }[]
  active: string
  closable: boolean
  onActivate: (id: string) => void
  onClose: (id: string) => void
  onNew: () => void
  onSplit: (axis: 'row' | 'column') => void
}) {
  const t = useT()
  return (
    <div className="desk-strip">
      <div className="desk-tabs" role="tablist" aria-label={t('desk.tabs')}>
        {tabs.map((tab) => {
          const selected = tab.id === active
          return (
            <div key={tab.id} className="desk-tab" role="presentation">
              <button
                type="button"
                role="tab"
                id={tabDomId(tab.id)}
                aria-selected={selected}
                aria-controls={selected ? panelDomId(group) : undefined}
                className="ui-tab desk-tab-button"
                onClick={() => onActivate(tab.id)}
              >
                <span className="ui-tab-label">{tab.title}</span>
              </button>
              {closable && (
                <IconButton
                  icon="close"
                  size="sm"
                  label={t('desk.closeTab', { title: tab.title })}
                  className="desk-tab-close"
                  onClick={() => onClose(tab.id)}
                />
              )}
            </div>
          )
        })}
      </div>
      <div className="desk-strip-actions">
        <IconButton icon="plus" size="sm" label={t('desk.newTab')} onClick={onNew} />
        <IconButton icon="boards" size="sm" label={t('desk.splitSide')} onClick={() => onSplit('row')} />
        <IconButton icon="rows" size="sm" label={t('desk.splitBelow')} onClick={() => onSplit('column')} />
      </div>
    </div>
  )
}
