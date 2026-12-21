import { type ComponentPropsWithRef, type DragEvent, type ReactNode, useId, useRef, useState } from 'react'
import { useFormat, useT } from '../i18n'
import { Button } from './Button'
import { useFieldControl } from './Field'
import { Icon } from './Icon'
import './FileDrop.css'

export function useFileDrop(onFiles: (files: File[]) => void, blocked = false) {
  const [dragging, setDragging] = useState(false)
  return {
    dragging,
    handlers: {
      onDragOver(e: DragEvent<HTMLElement>) {
        if (!e.dataTransfer.types.includes('Files')) return
        e.preventDefault()
        e.dataTransfer.dropEffect = blocked ? 'none' : 'copy'
        setDragging(!blocked)
      },
      onDragLeave(e: DragEvent<HTMLElement>) {
        if (!(e.relatedTarget instanceof Node && e.currentTarget.contains(e.relatedTarget))) setDragging(false)
      },
      onDrop(e: DragEvent<HTMLElement>) {
        e.preventDefault()
        setDragging(false)
        const files = Array.from(e.dataTransfer.files ?? [])
        if (!blocked && files.length) onFiles(files)
      },
    },
  }
}

export type FileDropProps = Omit<ComponentPropsWithRef<'button'>, 'title' | 'onClick' | 'children' | 'type'> & {
  onFiles: (files: File[]) => void
  title?: ReactNode
  hint?: ReactNode
  accept?: string
  multiple?: boolean
  capture?: 'user' | 'environment'
  loading?: boolean
  droppable?: boolean
  files?: readonly File[]
  className?: string
}

export function FileDrop({
  onFiles,
  title,
  hint,
  accept,
  multiple = false,
  capture,
  loading = false,
  disabled = false,
  droppable = true,
  files,
  className,
  id,
  'aria-describedby': describedBy,
  ...rest
}: FileDropProps) {
  const t = useT()
  const f = useFormat()
  const titleId = useId()
  const hintId = useId()
  const input = useRef<HTMLInputElement>(null)
  const field = useFieldControl({ id, 'aria-describedby': describedBy })
  const blocked = disabled || loading
  const take = (list: File[]) => {
    if (list.length) onFiles(multiple ? list : list.slice(0, 1))
  }
  const drop = useFileDrop(take, blocked)
  const shownHint = hint === undefined ? t(multiple ? 'ui.fileDrop.dropMany' : 'ui.fileDrop.drop') : hint
  return (
    <div
      className={['ui-filedrop', className ?? ''].filter(Boolean).join(' ')}
      data-dragging={(droppable && drop.dragging) || undefined}
      {...(droppable ? drop.handlers : {})}
    >
      <input
        ref={input}
        hidden
        tabIndex={-1}
        aria-hidden="true"
        type="file"
        accept={accept}
        multiple={multiple}
        capture={capture}
        disabled={disabled}
        onChange={(e) => {
          const list = Array.from(e.target.files ?? [])
          e.target.value = ''
          take(list)
        }}
      />
      <Button
        {...rest}
        id={field.id}
        className="ui-filedrop-zone"
        icon="upload"
        aria-labelledby={[field.id ? `${field.id}-label` : '', titleId].filter(Boolean).join(' ')}
        aria-describedby={
          [shownHint ? hintId : '', field['aria-describedby'] ?? ''].filter(Boolean).join(' ') || undefined
        }
        loading={loading}
        disabled={disabled}
        onClick={() => input.current?.click()}
      >
        <span id={titleId} className="ui-filedrop-title">
          {title ?? t(multiple ? 'ui.fileDrop.chooseMany' : 'ui.fileDrop.choose')}
        </span>
        {shownHint && (
          <span id={hintId} className="ui-filedrop-hint">
            {shownHint}
          </span>
        )}
      </Button>
      {files && files.length > 0 && (
        <ul className="ui-filedrop-files" aria-label={t('ui.fileDrop.chosen')}>
          {files.map((file) => (
            <li key={`${file.name}:${file.size}:${file.lastModified}`} className="ui-filedrop-file">
              <Icon name="file" size={16} />
              <span className="ui-filedrop-name">{file.name}</span>
              <span className="ui-filedrop-size">{f.bytes(file.size)}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
