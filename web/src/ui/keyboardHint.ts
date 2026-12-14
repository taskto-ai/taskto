import './KeyboardHint.css'

export const KEYBOARD_HINT = 'ui-keyboard-hint'

export function keyboardHint(className: string): string {
  return `${className} ${KEYBOARD_HINT}`
}
