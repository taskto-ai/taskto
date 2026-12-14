// @vitest-environment jsdom

import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, test } from 'vitest'
import { Specimen } from './GalleryParts'
import { GroupLabel } from './GroupLabel'
import { Menu, MenuButton, MenuGroup, MenuItem, MenuList } from './Menu'

afterEach(cleanup)

const src = join(import.meta.dirname, '..')

function stylesheets(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const path = join(dir, entry.name)
    if (entry.isDirectory()) return stylesheets(path)
    return entry.name.endsWith('.css') ? [path] : []
  })
}

describe('a group label', () => {
  test('is one rule: the caption role, muted, in the case it is written', () => {
    const css = readFileSync(join(import.meta.dirname, 'GroupLabel.css'), 'utf8')
    expect(css).toContain('font: var(--type-caption)')
    expect(css).toContain('font-weight: 600')
    expect(css).toContain('color: var(--color-text-muted)')
    expect(css).not.toMatch(/text-transform|letter-spacing/)
  })

  test('no stylesheet turns text into capitals', () => {
    const offenders = stylesheets(src).filter((file) => /text-transform:\s*uppercase/.test(readFileSync(file, 'utf8')))
    expect(offenders).toEqual([])
  })

  test('names its list through the id it is given', () => {
    render(
      <section aria-labelledby="pins">
        <GroupLabel as="h2" id="pins" className="extra">
          Pinned apps
        </GroupLabel>
      </section>,
    )
    const heading = screen.getByRole('heading', { name: 'Pinned apps', level: 2 })
    expect(heading.className).toBe('ui-group-label extra')
    expect(screen.getByRole('region', { name: 'Pinned apps' })).toBeTruthy()
  })

  test('is the label of a menu group and of a gallery specimen', () => {
    render(
      <>
        <Menu>
          <MenuButton label="Actions" />
          <MenuList>
            <MenuGroup label="Share">
              <MenuItem onSelect={() => {}}>Copy link</MenuItem>
            </MenuGroup>
          </MenuList>
        </Menu>
        <Specimen caption="Primary">x</Specimen>
      </>,
    )
    act(() => screen.getByRole('button', { name: 'Actions' }).click())
    expect(screen.getByText('Share').classList.contains('ui-group-label')).toBe(true)
    expect(screen.getByText('Primary').classList.contains('ui-group-label')).toBe(true)
    expect(screen.getByRole('group', { name: 'Share' })).toBeTruthy()
  })
})
