import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, test } from 'vitest'
import { KEYBOARD_HINT, keyboardHint } from './keyboardHint'

const read = (path: string) => readFileSync(resolve(__dirname, path), 'utf8')

test('a hint keeps its own class and takes the shared one', () => {
  expect(keyboardHint('palette-hint')).toBe(`palette-hint ${KEYBOARD_HINT}`)
})

test('the shared class hides a hint unless the device has a mouse or a trackpad', () => {
  const css = read('KeyboardHint.css')
  expect(css).toMatch(
    /@media not all and \(hover: hover\) and \(pointer: fine\)\s*\{\s*\.ui-keyboard-hint\s*\{\s*display:\s*none/,
  )
})

test.each([
  ['../shell/PhoneBar.tsx', /keyboardHint\('ui-shell-search-keys'\)/],
  ['../shell/Sidebar.tsx', /keyboardHint\('ui-shell-search-keys'\)/],
  [
    '../conversations/Composer.tsx',
    /keyboardHint\('ui-chat-composer-hint'\)[^<]*<span>[^<]*conversations\.composer\.keyboard/,
  ],
  ['../palette/Palette.tsx', /keyboardHint\('palette-hint'\)/],
  ['../desk/DeskTip.tsx', /keyboardHint\('desk-hint-keys'\)/],
  ['../desk/TabStrip.tsx', /keyboardHint\('desk-tab-menu-help'\)/],
])('%s gives its key advice the shared class', (file, pattern) => {
  expect(read(file)).toMatch(pattern)
})
