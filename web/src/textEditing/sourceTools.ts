import {
  CHECKLIST_PREFIX,
  type Edit,
  HEADING_PREFIX,
  LIST_PREFIX,
  link,
  prefixLines,
  splice,
  wrap,
} from '../apps/markdownEdit'
import type { useT } from '../i18n'
import type { EditorTool } from './EditorToolbar'

const TOOLS = [['bold', 'italic'], ['heading', 'list', 'checklist'], ['link']] as const

export type SourceTool = (typeof TOOLS)[number][number]

type Translate = ReturnType<typeof useT>

const ADDRESS = 'https://'

function typeInto(el: HTMLTextAreaElement, edit: Edit) {
  const before = el.value
  const { at, removed, insert } = splice(before, edit.text)
  el.focus()
  el.setSelectionRange(at, at + removed)
  const done =
    typeof document.execCommand === 'function' && document.execCommand(insert ? 'insertText' : 'delete', false, insert)
  if (!done || el.value === before) {
    el.setRangeText(insert, at, at + removed, 'end')
    el.dispatchEvent(
      new InputEvent('input', {
        bubbles: true,
        inputType: insert ? 'insertText' : 'deleteContentBackward',
        data: insert || null,
      }),
    )
  }
  el.setSelectionRange(edit.start, edit.end)
}

function editFor(
  tool: SourceTool,
  { value, selectionStart: from, selectionEnd: to }: HTMLTextAreaElement,
  t: Translate,
) {
  switch (tool) {
    case 'bold':
      return wrap(value, from, to, '**', t('apps.markdownInput.boldSample'))
    case 'italic':
      return wrap(value, from, to, '_', t('apps.markdownInput.italicSample'), '*')
    case 'heading':
      return prefixLines(value, from, to, HEADING_PREFIX)
    case 'list':
      return prefixLines(value, from, to, LIST_PREFIX)
    case 'checklist':
      return prefixLines(value, from, to, CHECKLIST_PREFIX)
    case 'link':
      return link(value, from, to, t('apps.markdownInput.linkSample'), ADDRESS)
  }
}

export function runSourceTool(tool: SourceTool, el: HTMLTextAreaElement | null, t: Translate) {
  if (el) typeInto(el, editFor(tool, el, t))
}

export const sourceToolGroups = (t: Translate, run: (tool: SourceTool) => void): EditorTool[][] =>
  TOOLS.map((group) =>
    group.map((name) => ({ name, icon: name, label: t(`knowledge.editor.${name}`), run: () => run(name) })),
  )

interface Keys {
  key: string
  ctrlKey: boolean
  metaKey: boolean
  altKey: boolean
  shiftKey: boolean
}

export function sourceShortcut({ key, ctrlKey, metaKey, altKey, shiftKey }: Keys): SourceTool | null {
  if (!(ctrlKey || metaKey) || altKey || shiftKey) return null
  const letter = key.toLowerCase()
  return letter === 'b' ? 'bold' : letter === 'i' ? 'italic' : null
}
