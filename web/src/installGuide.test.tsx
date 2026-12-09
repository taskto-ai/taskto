// @vitest-environment jsdom

import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import en from './i18n/locales/en.json'
import pt from './i18n/locales/pt-BR.json'
import { installGuide } from './installGuide'

afterEach(cleanup)

test.each([
  ['v1.2.3', 'v1.2.3'],
  ['a'.repeat(40), 'a'.repeat(40)],
  ['dev', 'main'],
  ['../../other', 'main'],
])('install guide uses the running version %s safely', (version, ref) => {
  render(installGuide(version, 'email')('Guide'))
  expect(screen.getByRole('link').getAttribute('href')).toBe(
    `https://github.com/taskto-ai/taskto/blob/${ref}/docs/install.md#email`,
  )
})

test.each([en, pt])('operator and checklist copy contains no printed install path', (locale) => {
  expect(JSON.stringify([locale.settings.about, locale.checklist])).not.toMatch(/docs\/install\.md|deploy\/INSTALL\.md/)
})
