// @vitest-environment jsdom

import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import expenses from '../../../internal/apps/templates/expense-tracker.json'
import inspection from '../../../internal/apps/templates/inspection.json'
import teamTasks from '../../../internal/apps/templates/team-tasks.json'
import fallbackAndSubmit from '../../../internal/apps/testdata/publish-labels/fallback-and-submit.json'
import literalPhoto from '../../../internal/apps/testdata/publish-labels/literal-photo-input.json'
import twoScreens from '../../../internal/apps/testdata/publish-labels/two-screens-same-path.json'
import type { App, AppDraft, EffectTarget, Space } from '../api'
import { setPreferences } from '../i18n'
import { PublishPanel } from './AppPublish'

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  await setPreferences({ user: null })
})

const team: Space = {
  id: 3,
  workspace_id: 1,
  kind: 'shared',
  name: 'Team',
  archived_at: null,
  role: 'editor',
  access: 'write',
}

const all = {
  roles: ['builder', 'publisher', 'user', 'data_manager', 'reader'],
  restricted: false,
  view: true,
  design: true,
  publish: true,
  submit: true,
  manage_roles: true,
  read_records: 'all',
  modify_records: 'all',
}

function inspections(): AppDraft {
  const draft = structuredClone(inspection.definition) as unknown as AppDraft
  for (const action of Object.values(draft.actions ?? {})) {
    for (const e of action.effects ?? []) {
      if (e.kind === 'create_card') Object.assign(e, { space_id: 7, board_id: 12 })
    }
  }
  return draft
}

function panel(draft: AppDraft, targets?: EffectTarget[]) {
  const app = {
    id: 9,
    space_id: 3,
    name: 'Inspection',
    archived_at: null,
    version: 1,
    rows: 0,
    access: all,
    live: null,
    unpublished_changes: true,
    draft,
    effect_targets: targets,
  } as unknown as App
  render(<PublishPanel base="/api/x" spaceBase="/api/y" app={app} space={team} onChanged={() => undefined} />)
}

test('with no connection the publish step is disabled and says it needs one', () => {
  vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
  panel(inspections())
  const review = screen.getByRole('button', { name: 'Publish…' }) as HTMLButtonElement
  expect(review.disabled).toBe(true)
  expect(screen.getByText('Needs a connection')).toBeTruthy()
})

test('with a connection the publish step has no such note', () => {
  panel(inspections())
  expect((screen.getByRole('button', { name: 'Publish…' }) as HTMLButtonElement).disabled).toBe(false)
  expect(screen.queryByText('Needs a connection')).toBeNull()
})

test('each Publish panel in a split desk has its own accessible heading', () => {
  panel(inspections())
  panel(inspections())
  for (const region of screen.getAllByRole('region', { name: 'Publish' })) {
    expect(document.getElementById(region.getAttribute('aria-labelledby') ?? '')).toBe(
      within(region).getByRole('heading', { name: 'Publish' }),
    )
  }
})

const NOTHING_ELSE = 'It can’t reach anything else: no other app, document or account.'

test('what it can read names a field by the label its screen gives it, and by its key when none does', () => {
  panel(structuredClone(expenses.definition) as unknown as AppDraft)
  const read = screen.getByText(/^It reads and keeps records with these fields/).textContent ?? ''
  expect(read).toContain('What was it for? (text)')
  expect(read).toContain('Date (date)')
  expect(read).toContain('Photo of the receipt (')
  expect(read).not.toContain('spent_on')
  cleanup()
  panel(inspections())
  const keyed = screen.getByText(/^It reads and keeps records with these fields/).textContent ?? ''
  expect(keyed).toContain('status (')
  expect(keyed).toContain('Site or item (')
})

test('what it can read says what a calculated field is calculated from, by the labels of the screen', () => {
  const draft = structuredClone(expenses.definition) as unknown as AppDraft
  draft.collection?.fields.push({
    name: 'double',
    type: 'number',
    calculation: { op: 'add', fields: ['amount', 'amount'], decimals: 0 },
  })
  panel(draft)
  const read = screen.getByText(/^It reads and keeps records with these fields/).textContent ?? ''
  expect(read).toContain('double (number, calculated: Amount + Amount, rounded to 0 decimal places)')
})

test('what it can read keeps each screen’s form labels with that screen’s own submissions', () => {
  panel(structuredClone(twoScreens) as unknown as AppDraft)
  const read = screen.getByText(/^It reads and keeps records with these fields/).textContent ?? ''
  expect(read).toContain('Customer name (text)')
  expect(read).toContain('Delivery instructions (text)')
})

test('what it can read puts a form label on the field the form submits it as, whichever screen labels the same path first', () => {
  panel(structuredClone(fallbackAndSubmit) as unknown as AppDraft)
  const read = screen.getByText(/^It reads and keeps records with these fields/).textContent ?? ''
  expect(read).toContain('Task title (text)')
  expect(read).toContain('External reference (text)')
  expect(read).not.toContain('Search tasks')
})

test('what it can read labels a capture field by its input even when the input has no value path', () => {
  panel(structuredClone(literalPhoto) as unknown as AppDraft)
  const read = screen.getByText(/^It reads and keeps records with these fields/).textContent ?? ''
  expect(read).toContain('Receipt photo (')
  expect(read).not.toContain('receipt (')
})

test('what it can read never takes a board’s heading for a field’s label', () => {
  panel(structuredClone(teamTasks.definition) as unknown as AppDraft)
  const read = screen.getByText(/^It reads and keeps records with these fields/).textContent ?? ''
  expect(read).toContain('Status (')
  expect(read).not.toContain('Tasks (')
})

test('an app with effects lists each, and doesn’t say it reaches nothing else', () => {
  panel(inspections(), [{ space_id: 7, space: 'Field team', space_kind: 'shared', board_id: 12, board: 'Maintenance' }])
  expect(screen.getByText('Creates a card on Maintenance (Field team), only when result is “fail”.')).toBeTruthy()
  expect(screen.queryByText(NOTHING_ELSE)).toBeNull()
})

test('a draft’s schedules are told as what runs on its own, as the person who publishes', () => {
  const draft = inspections()
  draft.schedules = {
    morning: {
      action: 'submit_inspection',
      calendar: { days: ['mon', 'tue', 'wed', 'thu', 'fri'], at: '09:00', time_zone: 'Europe/Lisbon' },
    },
  }
  panel(draft)
  expect(screen.getByText('It also runs on its own, with nobody pressing a button:')).toBeTruthy()
  expect(screen.getByText('Every weekday at 9:00 AM (Lisbon): runs the “submit_inspection” action.')).toBeTruthy()
  expect(screen.getByText(/These runs happen as the person who publishes it/)).toBeTruthy()
})

test('a draft with no schedules says nothing of running on its own', () => {
  panel(inspections())
  expect(screen.queryByText(/runs on its own/)).toBeNull()
  expect(screen.queryByText(/These runs happen as/)).toBeNull()
})

test('a target the person can’t read is a space or board they can’t see', () => {
  panel(inspections(), [{ space_id: 7, board_id: 12 }])
  expect(screen.getByText('Creates a card on a board you can’t see, only when result is “fail”.')).toBeTruthy()
})

test('an app without effects still says it reaches nothing else', () => {
  const draft = inspections()
  for (const action of Object.values(draft.actions ?? {})) delete action.effects
  panel(draft)
  expect(screen.getByText(NOTHING_ELSE)).toBeTruthy()
})

test('every kind of effect is told, with its rule or its place', () => {
  const draft = inspections()
  draft.actions = {
    a: {
      kind: 'insert',
      effects: [
        {
          kind: 'create_card',
          name: 'fix',
          space_id: 7,
          board_id: 12,
          when: {
            all: [
              { field: 'result', op: 'eq', value: 'fail' },
              {
                any: [
                  { field: 'level', op: 'gte', value: 3 },
                  { field: 'urgent', op: 'eq', value: true },
                ],
              },
            ],
          },
        },
        { kind: 'create_document', space_id: 7, path: 'inspections/{{id}}.md' },
        { kind: 'open_route', route: 'card', card: 'fix' },
        { kind: 'open_route', route: 'board', space_id: 8, board_id: 1 },
        { kind: 'open_route', route: 'document', space_id: 7, path: 'inspections/index.md' },
      ],
    },
    b: { kind: 'update', effects: [{ kind: 'update_card', card: 'fix', column: 'done' }] },
  }
  panel(draft, [
    { space_id: 7, space: 'Field team', space_kind: 'shared', board_id: 12, board: 'Maintenance' },
    { space_id: 7, space: 'Field team', space_kind: 'shared' },
    { space_id: 8 },
  ])
  const lines = screen.getAllByRole('listitem').map((li) => li.textContent)
  expect(lines).toEqual(
    expect.arrayContaining([
      'Creates a card on Maintenance (Field team), only when result is “fail” and (level is at least 3 or urgent is yes).',
      'Creates a document at inspections/{{id}}.md in Field team.',
      'Offers a link to the card this record made.',
      'Offers a link to a board you can’t see.',
      'Offers a link to the document inspections/index.md in Field team.',
      'Moves the card this record made to Done.',
    ]),
  )
})

test('moving or linking to a card says it is the record’s own card, not the board the app now makes cards on', () => {
  const draft = inspections()
  draft.actions = {
    a: { kind: 'insert', effects: [{ kind: 'create_card', name: 'fix', space_id: 7, board_id: 12 }] },
    b: {
      kind: 'update',
      effects: [
        { kind: 'update_card', card: 'fix', column: 'done' },
        { kind: 'open_route', route: 'card', card: 'fix' },
      ],
    },
  }
  panel(draft, [{ space_id: 7, space: 'Field team', space_kind: 'shared', board_id: 12, board: 'Maintenance' }])
  const lines = screen.getAllByRole('listitem').map((li) => li.textContent ?? '')
  expect(lines.filter((l) => l.includes('Maintenance'))).toEqual(['Creates a card on Maintenance (Field team).'])
  expect(lines).toContain('Moves the card this record made to Done.')
  expect(lines).toContain('Offers a link to the card this record made.')
})

test('a draft the caller isn’t given is not an app that reaches nothing else', () => {
  const app = {
    id: 9,
    space_id: 3,
    name: 'Inspection',
    archived_at: null,
    version: 1,
    rows: 0,
    access: { ...all, design: false },
    live: null,
    unpublished_changes: false,
  } as unknown as App
  render(<PublishPanel base="/api/x" spaceBase="/api/y" app={app} space={team} onChanged={() => undefined} />)
  expect(screen.queryByText(NOTHING_ELSE)).toBeNull()
  expect(screen.queryByText(/only shows records/)).toBeNull()
  expect(screen.getByText(/You can’t review this app’s draft/)).toBeTruthy()
})

test('a rule’s numbers, booleans and a column are said in the user’s language', async () => {
  await setPreferences({ user: 'pt-BR' })
  const draft = inspections()
  draft.actions = {
    a: {
      kind: 'insert',
      effects: [
        {
          kind: 'create_card',
          name: 'fix',
          space_id: 7,
          board_id: 12,
          when: {
            all: [
              { field: 'level', op: 'gte', value: 1234.5 },
              { field: 'urgent', op: 'eq', value: true },
              { field: 'checked', op: 'eq', value: false },
            ],
          },
        },
        { kind: 'update_card', card: 'constructor', column: 'constructor' },
      ],
    },
  }
  panel(draft, [{ space_id: 7, space: 'Field team', space_kind: 'shared', board_id: 12, board: 'Maintenance' }])
  const lines = screen.getAllByRole('listitem').map((li) => li.textContent ?? '')
  expect(lines.find((l) => l.startsWith('Cria um cartão'))).toContain(
    'level é no mínimo 1.234,5, urgent é sim e checked é não',
  )
  expect(lines).toContain('Move para constructor o cartão que este registro criou.')
})

test('who may use a restricted app is a skeleton while it loads, said to a screen reader, not a line of text', () => {
  vi.stubGlobal('fetch', () => new Promise(() => {}))
  const app = {
    id: 9,
    space_id: 3,
    name: 'Inspection',
    archived_at: null,
    version: 1,
    rows: 0,
    access: { ...all, restricted: true },
    live: null,
    unpublished_changes: true,
    draft: inspections(),
    effect_targets: [],
  } as unknown as App
  render(<PublishPanel base="/api/x" spaceBase="/api/y" app={app} space={team} onChanged={() => undefined} />)
  const waiting = screen.getByRole('status')
  expect(waiting.getAttribute('aria-busy')).toBe('true')
  expect(waiting.textContent).toBe('Loading…')
  expect(waiting.querySelector('.ui-skeleton')).toBeTruthy()
})
