import { type KeyboardEvent, useId, useRef, useState } from 'react'
import { useFormat, useT } from '../i18n'
import { Markdown } from '../markdown'
import { EditorToolbar } from '../textEditing/EditorToolbar'
import { runSourceTool, type SourceTool, sourceShortcut, sourceToolGroups } from '../textEditing/sourceTools'
import { Field } from '../ui/Field'
import { Icon } from '../ui/Icon'
import { Tabs, tabPanelProps } from '../ui/Tabs'
import { Textarea } from '../ui/Textarea'
import { keepBreaks } from './markdownEdit'
import './MarkdownInput.css'

export const COUNTER_SHARE = 0.8

export function MarkdownField({
  label,
  value,
  onChange,
  maxLength,
  error,
}: {
  label?: string
  value: string
  onChange: (value: string) => void
  maxLength?: number
  error?: string
}) {
  const t = useT()
  const { number } = useFormat()
  const ids = useId()
  const box = useRef<HTMLTextAreaElement>(null)
  const [tab, setTab] = useState<'write' | 'preview'>('write')

  const run = (tool: SourceTool) => runSourceTool(tool, box.current, t)

  const shortcut = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    const tool = sourceShortcut(e)
    if (!tool) return
    e.preventDefault()
    run(tool)
  }

  const used = Array.from(value).length
  const over = maxLength !== undefined && used > maxLength * COUNTER_SHARE
  const tabs = [
    { id: 'write', label: t('apps.markdownInput.write') },
    { id: 'preview', label: t('apps.markdownInput.preview') },
  ]

  return (
    <div className="ui-app-markdown-input">
      <Tabs
        label={t('apps.markdownInput.modes')}
        items={tabs}
        value={tab}
        onChange={(id) => setTab(id === 'preview' ? 'preview' : 'write')}
        id={ids}
      />
      <div {...tabPanelProps(ids, 'write')} hidden={tab !== 'write'} className="ui-app-markdown-input-panel">
        <Field label={label ?? t('apps.markdownInput.label')} error={tab === 'write' ? error : undefined}>
          <EditorToolbar groups={sourceToolGroups(t, run)} />
          <Textarea
            ref={box}
            rows={8}
            className="ui-app-markdown-textarea"
            value={value}
            onChange={(e) => onChange(keepBreaks(value, e.target.value, maxLength))}
            onKeyDown={shortcut}
          />
        </Field>
      </div>
      <div {...tabPanelProps(ids, 'preview')} hidden={tab !== 'preview'} className="ui-app-markdown-input-panel">
        {tab === 'preview' &&
          (value.trim() === '' ? (
            <p className="ui-app-markdown-empty">{t('apps.markdownInput.empty')}</p>
          ) : (
            <div className="ui-app-markdown">
              <Markdown text={value} headingShift={2} links="text" />
            </div>
          ))}
        {tab === 'preview' && error && (
          <div className="ui-field-live" aria-live="polite">
            <p className="ui-field-error">
              <Icon name="alert" size={14} />
              <span>{error}</span>
            </p>
          </div>
        )}
      </div>
      {over && maxLength !== undefined && (
        <p className="ui-app-markdown-count" aria-live="polite" data-full={used > maxLength ? '' : undefined}>
          {t('apps.markdownInput.count', { used: number(used), max: number(maxLength) })}
        </p>
      )}
    </div>
  )
}
