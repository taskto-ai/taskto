const MAX_DOTS = 12

export type DrawnField =
  | { kind: 'words'; words: string; isHint: boolean }
  | { kind: 'button'; words: string }
  | { kind: 'mark'; checked: boolean }
  | { kind: 'level' }
  | { kind: 'hidden' }
  | { kind: 'left out' }

export const FIELDS = new Set(['input', 'select', 'textarea'])

function written(words: string | null, hint: string | null): DrawnField {
  return words ? { kind: 'words', words, isHint: false } : { kind: 'words', words: hint || '\u00a0', isHint: true }
}

function chosen(select: Element): DrawnField {
  const options = Array.from(select.querySelectorAll('option'))
  if (select.hasAttribute('multiple') || Number(select.getAttribute('size')) > 1) return { kind: 'left out' }
  const option =
    options.filter((one) => one.hasAttribute('selected')).pop() ??
    options.find((one) => !one.hasAttribute('disabled')) ??
    options[0]
  return written((option?.getAttribute('label') || option?.textContent?.trim()) ?? null, null)
}

export function drawnField(field: Element): DrawnField {
  const value = field.getAttribute('value')
  const hint = field.getAttribute('placeholder')
  if (field.localName === 'select') return chosen(field)
  if (field.localName === 'textarea') return written(field.textContent, hint)
  switch (field.getAttribute('type')?.trim().toLowerCase()) {
    case 'hidden':
      return { kind: 'hidden' }
    case 'checkbox':
    case 'radio':
      return { kind: 'mark', checked: field.hasAttribute('checked') }
    case 'button':
    case 'submit':
    case 'reset':
      return value ? { kind: 'button', words: value } : { kind: 'left out' }
    case 'range':
      return { kind: 'level' }
    case 'color':
    case 'file':
    case 'image':
      return { kind: 'left out' }
    case 'password':
      return written(value && '•'.repeat(Math.min(value.length, MAX_DOTS)), hint)
    default:
      return written(value, hint)
  }
}
