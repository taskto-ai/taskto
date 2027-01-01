import assert from 'node:assert/strict'
import { api, focusOn, scenario, setUp } from '../support.mjs'

const C = (id, component, props = {}) => ({ id, component, ...props })
const text = (id, value) => C(id, 'Text', { text: value })

const definition = {
  screens: [
    {
      name: 'main',
      root: 'main-root',
      components: [
        C('main-root', 'Column', { children: ['rows', 'notes', 'save'] }),
        C('rows', 'Table', {
          items: { path: '/items' },
          columns: [{ field: 'notes', label: 'Notes' }],
          label: 'Saved notes',
          open: 'open_note',
        }),
        C('notes', 'MarkdownInput', { field: 'notes', label: 'Notes', value: { path: '/draft/notes' } }),
        C('save', 'Button', {
          variant: 'primary',
          child: 'save-label',
          action: { event: { name: 'add', context: { notes: { path: '/draft/notes' } } } },
        }),
        text('save-label', 'Save'),
      ],
    },
    {
      name: 'detail',
      record: true,
      root: 'detail-root',
      components: [
        C('detail-root', 'Column', { children: ['detail-notes', 'detail-save'] }),
        C('detail-notes', 'MarkdownInput', { field: 'notes', label: 'Notes', value: { path: '/record/notes' } }),
        C('detail-save', 'Button', {
          variant: 'primary',
          child: 'detail-save-label',
          action: {
            event: { name: 'update_note', context: { id: { path: '/record/id' }, notes: { path: '/record/notes' } } },
          },
        }),
        text('detail-save-label', 'Save changes'),
      ],
    },
  ],
  entry: 'main',
  collection: { fields: [{ name: 'notes', type: 'string', max_length: 500 }] },
  actions: {
    add: { kind: 'insert' },
    open_note: { kind: 'navigate', screen: 'detail' },
    update_note: { kind: 'update' },
  },
}

async function publish(context, shown = definition) {
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((x) => x.kind === 'private')
  const base = `/api/workspaces/1/spaces/${space.id}/apps`
  const app = await api(context, 'POST', base, { name: 'Notes', definition: shown })
  await api(context, 'POST', `${base}/${app.id}/publish`, { version: app.version, acknowledge: [] })
  return { base: `${base}/${app.id}`, id: app.id, page: `/w/1/apps/${space.id}-${app.id}` }
}

const notes = async (context, app) =>
  (await api(context, 'GET', `${app.base}/records`)).records.map((r) => r.data.notes)

async function seed(context, app, value) {
  await api(context, 'POST', `${app.base}/actions`, {
    name: 'add',
    surfaceId: `app-${app.id}`,
    sourceComponentId: 'save',
    timestamp: new Date().toISOString(),
    context: { notes: value },
  })
}

scenario('formatting from the toolbar and the shortcuts is undone and redone natively', async (s) => {
  const { page, context } = s
  await setUp(s)
  const app = await publish(context)
  await page.goto(app.page)
  const box = page.getByRole('textbox', { name: 'Notes' })
  await box.click()
  await page.keyboard.type('alpha')
  assert.equal(await box.inputValue(), 'alpha')

  await page.keyboard.press('ControlOrMeta+a')
  await page.getByRole('button', { name: 'Bold' }).click()
  assert.equal(await box.inputValue(), '**alpha**')
  await box.focus()
  await page.keyboard.press('ControlOrMeta+z')
  assert.equal(await box.inputValue(), 'alpha', 'undo reverses the formatting')
  await page.keyboard.press('ControlOrMeta+Shift+z')
  assert.equal(await box.inputValue(), '**alpha**', 'redo brings it back')

  await page.keyboard.press('ControlOrMeta+a')
  await page.keyboard.press('ControlOrMeta+i')
  assert.equal(await box.inputValue(), '_**alpha**_')
  await page.keyboard.press('ControlOrMeta+z')
  assert.equal(await box.inputValue(), '**alpha**')
})

scenario('undo still works after a round trip through Preview', async (s) => {
  const { page, context } = s
  await setUp(s)
  const app = await publish(context)
  await page.goto(app.page)
  const box = page.getByRole('textbox', { name: 'Notes' })
  await box.click()
  await page.keyboard.type('alpha')
  await page.getByRole('tab', { name: 'Preview' }).click()
  assert.equal(await page.getByRole('tabpanel', { name: 'Preview' }).getByText('alpha').count(), 1)
  await page.getByRole('tab', { name: 'Write' }).click()
  await box.focus()
  await page.keyboard.press('ControlOrMeta+z')
  assert.notEqual(await box.inputValue(), 'alpha', 'undo takes back what was typed before Preview')
  await page.keyboard.press('ControlOrMeta+Shift+z')
  assert.equal(await box.inputValue(), 'alpha')

  await page.getByRole('button', { name: 'Save' }).click()
  await page.getByRole('button', { name: /alpha/ }).waitFor()
  assert.deepEqual(await notes(context, app), ['alpha'])
})

scenario('bold and italic leave marks the preview reads', async (s) => {
  const { page, context } = s
  await setUp(s)
  const app = await publish(context)
  await page.goto(app.page)
  const box = page.getByRole('textbox', { name: 'Notes' })
  const preview = page.getByRole('tabpanel', { name: 'Preview' })
  await box.fill('one\n\ntwo')
  await page.keyboard.press('ControlOrMeta+a')
  await page.getByRole('button', { name: 'Bold' }).click()
  assert.equal(await box.inputValue(), '**one**\n\n**two**')
  await page.getByRole('tab', { name: 'Preview' }).click()
  assert.deepEqual(await preview.locator('strong').allTextContents(), ['one', 'two'])
  assert.equal(await preview.locator('text=**').count(), 0)

  await page.getByRole('tab', { name: 'Write' }).click()
  await box.fill('ordinary')
  await box.evaluate((el) => el.setSelectionRange(2, 5))
  await page.keyboard.press('ControlOrMeta+i')
  assert.equal(await box.inputValue(), 'or*din*ary')
  await page.getByRole('tab', { name: 'Preview' }).click()
  assert.equal(await preview.locator('em').textContent(), 'din')
})

scenario('formatting a record saved with Windows line breaks keeps them', async (s) => {
  const { page, context } = s
  await setUp(s)
  const app = await publish(context)
  await seed(context, app, 'one\r\ntwo\r\nthree')
  await page.goto(app.page)
  await page.getByRole('button', { name: /one/ }).click()
  const box = page.getByRole('textbox', { name: 'Notes' })
  await page.waitForFunction(() => document.querySelector('textarea')?.value)
  assert.equal(await box.inputValue(), 'one\ntwo\nthree')
  await box.evaluate((el) => {
    el.focus()
    el.setSelectionRange(0, 7)
  })
  await page.getByRole('button', { name: 'Bold' }).click()
  assert.equal(await box.inputValue(), '**one**\n**two**\nthree')
  await Promise.all([
    page.waitForResponse((r) => r.request().method() === 'POST' && r.url().endsWith('/actions') && r.ok()),
    page.getByRole('button', { name: 'Save changes' }).click(),
  ])
  assert.deepEqual(await notes(context, app), ['**one**\r\n**two**\r\nthree'])
})

scenario(
  'a paste over a record saved with Windows line breaks counts what came in and saves at the limit',
  async (s) => {
    const { page, context } = s
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])
    await setUp(s)
    const app = await publish(context)
    await seed(context, app, `${'a'.repeat(497)}\r\nb`)
    await page.goto(app.page)
    await page.getByRole('button', { name: /aaaa/ }).click()
    const box = page.getByRole('textbox', { name: 'Notes' })
    await page.waitForFunction(() => document.querySelector('textarea')?.value)
    const pasted = `${'c'.repeat(498)}\nd`
    await page.evaluate((text) => navigator.clipboard.writeText(text), pasted)
    await box.focus()
    await page.keyboard.press('ControlOrMeta+a')
    await page.keyboard.press('ControlOrMeta+v')
    assert.equal(await box.inputValue(), pasted)
    assert.equal(await page.getByText('500 of 500').count(), 1)
    await Promise.all([
      page.waitForResponse((r) => r.request().method() === 'POST' && r.url().endsWith('/actions') && r.ok()),
      page.getByRole('button', { name: 'Save changes' }).click(),
    ])
    assert.deepEqual(await notes(context, app), [pasted])
  },
)

async function openRecord(s, stored, name) {
  const { page, context } = s
  await setUp(s)
  const app = await publish(context)
  await seed(context, app, stored)
  await page.goto(app.page)
  await page.getByRole('button', { name }).click()
  await page.waitForFunction(() => document.querySelector('textarea')?.value)
  return { app, box: page.getByRole('textbox', { name: 'Notes' }) }
}

const saveChanges = (page) =>
  Promise.all([
    page.waitForResponse((r) => r.request().method() === 'POST' && r.url().endsWith('/actions') && r.ok()),
    page.getByRole('button', { name: 'Save changes' }).click(),
  ])

scenario('changing a checklist to bullets over Windows line breaks changes the prefixes and keeps them', async (s) => {
  const { page, context } = s
  const { app, box } = await openRecord(s, '- [ ] one\r\n- [ ] two', /one/)
  await box.focus()
  await page.keyboard.press('ControlOrMeta+a')
  await page.getByRole('button', { name: 'Bulleted list' }).click()
  assert.equal(await box.inputValue(), '- one\n- two')
  await saveChanges(page)
  assert.deepEqual(await notes(context, app), ['- one\r\n- two'])
  await page.getByRole('button', { name: 'Checklist' }).click()
  await saveChanges(page)
  assert.deepEqual(await notes(context, app), ['- [ ] one\r\n- [ ] two'])
})

scenario('undo and redo of a toolbar edit over Windows line breaks bring back the stored text', async (s) => {
  const { page, context } = s
  const { app, box } = await openRecord(s, 'one\r\ntwo', /one/)
  await box.focus()
  await page.keyboard.press('ControlOrMeta+a')
  await page.getByRole('button', { name: 'Bold' }).click()
  assert.equal(await box.inputValue(), '**one**\n**two**')
  await box.focus()
  await page.keyboard.press('ControlOrMeta+z')
  assert.equal(await box.inputValue(), 'one\ntwo')
  await saveChanges(page)
  assert.deepEqual(await notes(context, app), ['one\r\ntwo'])
  await page.keyboard.press('ControlOrMeta+Shift+z')
  assert.equal(await box.inputValue(), '**one**\n**two**')
  await saveChanges(page)
  assert.deepEqual(await notes(context, app), ['**one**\r\n**two**'])
})

scenario(
  'typing in the middle of a record saved with Windows line breaks keeps the caret and the breaks',
  async (s) => {
    const { page, context } = s
    const { app, box } = await openRecord(s, 'one\r\ntwo', /one/)
    await box.focus()
    await box.evaluate((el) => el.setSelectionRange(1, 1))
    await page.keyboard.type('XYZ')
    assert.equal(await box.inputValue(), 'oXYZne\ntwo')
    assert.equal(await box.evaluate((el) => el.selectionStart), 4)
    await box.evaluate((el) => el.setSelectionRange(el.value.length, el.value.length))
    await page.keyboard.press('Enter')
    await page.keyboard.type('x')
    await page.keyboard.press('Backspace')
    assert.equal(await box.inputValue(), 'oXYZne\ntwo\n')
    await page.keyboard.type('!')
    await saveChanges(page)
    assert.deepEqual(await notes(context, app), ['oXYZne\r\ntwo\r\n!'])
  },
)

scenario('four-byte characters around a new line keep the Windows breaks', async (s) => {
  const { page, context } = s
  const { app, box } = await openRecord(s, '\u{1F600}\r\n\u{1F600}', /\u{1F600}/u)
  await box.focus()
  await box.evaluate((el) => el.setSelectionRange(el.value.length, el.value.length))
  await page.keyboard.type('end')
  await page.keyboard.press('Enter')
  await page.keyboard.type('\u{1F680}')
  assert.equal(await box.inputValue(), '\u{1F600}\n\u{1F600}end\n\u{1F680}')
  await saveChanges(page)
  assert.deepEqual(await notes(context, app), ['\u{1F600}\r\n\u{1F600}end\r\n\u{1F680}'])
})

scenario('undo of a paste, then undo of Bold, ends on the stored text with its Windows breaks', async (s) => {
  const { page, context } = s
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  const { app, box } = await openRecord(s, 'one\r\ntwo', /one/)
  await box.focus()
  await page.keyboard.press('ControlOrMeta+a')
  await page.getByRole('button', { name: 'Bold' }).click()
  await page.evaluate((text) => navigator.clipboard.writeText(text), 'x\ny')
  await box.focus()
  await page.keyboard.press('ControlOrMeta+a')
  await page.keyboard.press('ControlOrMeta+v')
  assert.equal(await box.inputValue(), 'x\ny')
  await page.keyboard.press('ControlOrMeta+z')
  assert.equal(await box.inputValue(), '**one**\n**two**')
  await page.keyboard.press('ControlOrMeta+z')
  assert.equal(await box.inputValue(), 'one\ntwo')
  await saveChanges(page)
  assert.deepEqual(await notes(context, app), ['one\r\ntwo'])
})

scenario(
  'a paste of the same visible text, then a dictation, keeps the Windows breaks around the dictation',
  async (s) => {
    const { page, context } = s
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])
    const { app, box } = await openRecord(s, 'one\r\ntwo\r\nthree', /one/)
    await page.evaluate((text) => navigator.clipboard.writeText(text), 'one\ntwo\nthree')
    await box.focus()
    await page.keyboard.press('ControlOrMeta+a')
    await page.keyboard.press('ControlOrMeta+v')
    assert.equal(await box.inputValue(), 'one\ntwo\nthree')
    await box.evaluate((el) => {
      el.setSelectionRange(3, 3)
      document.execCommand('insertText', false, ' spoken')
    })
    assert.equal(await box.inputValue(), 'one spoken\ntwo\nthree')
    await saveChanges(page)
    assert.deepEqual(await notes(context, app), ['one spoken\r\ntwo\r\nthree'])
  },
)

scenario('italic over lines that use both markers takes the marks off instead of nesting them', async (s) => {
  const { page, context } = s
  await setUp(s)
  const app = await publish(context)
  await page.goto(app.page)
  const box = page.getByRole('textbox', { name: 'Notes' })
  const preview = page.getByRole('tabpanel', { name: 'Preview' })
  await box.fill('_one_\n*two*')
  await page.keyboard.press('ControlOrMeta+a')
  await page.keyboard.press('ControlOrMeta+i')
  assert.equal(await box.inputValue(), 'one\ntwo')
  await page.keyboard.press('ControlOrMeta+a')
  await page.keyboard.press('ControlOrMeta+i')
  assert.equal(await box.inputValue(), '_one_\n_two_')
  await page.getByRole('tab', { name: 'Preview' }).click()
  assert.deepEqual(await preview.locator('em').allTextContents(), ['one', 'two'])
})

const fieldsDefinition = {
  screens: [
    {
      name: 'main',
      root: 'main-root',
      components: [
        C('main-root', 'Column', { children: ['site', 'notes'] }),
        C('site', 'TextField', { label: 'Site', value: { path: '/draft/site' } }),
        C('notes', 'MarkdownInput', { field: 'notes', label: 'Notes', value: { path: '/draft/notes' } }),
      ],
    },
  ],
  entry: 'main',
  collection: { fields: [{ name: 'notes', type: 'string', max_length: 500 }] },
  actions: { add: { kind: 'insert' } },
}

scenario('a field’s microphone sits on the field’s own row, never alone under it', async (s) => {
  const { page, context } = s
  await page.route('**/api/workspaces/1/dictation', (route) =>
    route.fulfill({ json: { engine: 'local', max_seconds: 600 } }),
  )
  await page.route('**/api/workspaces/1/dictation/warm', (route) => route.fulfill({ json: {} }))
  await setUp(s)
  const app = await publish(context, fieldsDefinition)
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 900 })
    await page.goto(app.page)
    const site = await page.getByRole('button', { name: 'Dictate into Site' }).boundingBox()
    const input = await page.getByRole('textbox', { name: 'Site' }).boundingBox()
    const label = await page.locator('a2ui-basic-textfield > label', { hasText: 'Site' }).boundingBox()
    assert.ok(site && input && label)
    assert.ok(site.y + site.height <= input.y + 1, `the Site mic is not below its input at ${width}px`)
    assert.ok(site.y >= label.y - 24, `the Site mic is on the label's row at ${width}px`)
    assert.ok(site.x + site.width <= width, `the Site mic is inside the screen at ${width}px`)
    const notes = await page.getByRole('button', { name: 'Dictate into Notes' }).boundingBox()
    const area = await page.getByRole('textbox', { name: 'Notes' }).boundingBox()
    const tabs = await page.getByRole('tab', { name: 'Write' }).boundingBox()
    assert.ok(notes && area && tabs)
    assert.ok(notes.y + notes.height <= area.y + 1, `the Notes mic is not below its editor at ${width}px`)
    assert.ok(notes.y <= tabs.y + tabs.height, `the Notes mic is on the tabs' row at ${width}px`)
    assert.ok(notes.x + notes.width <= width, `the Notes mic is inside the screen at ${width}px`)
  }
})

const longLabel = 'W'.repeat(100)

scenario('a field’s label too long for its column wraps and stays clear of the microphone', async (s) => {
  const { page, context } = s
  await page.route('**/api/workspaces/1/dictation', (route) =>
    route.fulfill({ json: { engine: 'local', max_seconds: 600 } }),
  )
  await page.route('**/api/workspaces/1/dictation/warm', (route) => route.fulfill({ json: {} }))
  await setUp(s)
  const app = await publish(context, {
    ...fieldsDefinition,
    screens: [
      {
        name: 'main',
        root: 'main-root',
        components: [
          C('main-root', 'Column', { children: ['site'] }),
          C('site', 'TextField', { label: longLabel, value: { path: '/draft/site' } }),
        ],
      },
    ],
  })
  for (const dir of ['ltr', 'rtl']) {
    await page.setViewportSize({ width: 320, height: 900 })
    await page.goto(app.page)
    await page.addStyleTag({ content: 'html { font-size: 20px }' })
    await page.evaluate((d) => document.documentElement.setAttribute('dir', d), dir)
    const mic = await page.getByRole('button', { name: `Dictate into ${longLabel}` }).boundingBox()
    const label = page.locator('a2ui-basic-textfield > label')
    const box = await label.boundingBox()
    assert.ok(mic && box)
    const overflow = await label.evaluate((el) => el.scrollWidth - el.clientWidth)
    assert.ok(overflow <= 1, `the label's text stays inside its box (${dir})`)
    const apart = dir === 'ltr' ? box.x + box.width <= mic.x + 1 : mic.x + mic.width <= box.x + 1
    assert.ok(apart, `the label and the microphone do not overlap (${dir})`)
  }
})

scenario('with no connection the reason takes its own row and the microphone stays on the label’s row', async (s) => {
  const { page, context } = s
  await page.route('**/api/workspaces/1/dictation', (route) =>
    route.fulfill({ json: { engine: 'local', max_seconds: 600 } }),
  )
  await page.route('**/api/workspaces/1/dictation/warm', (route) => route.fulfill({ json: {} }))
  await setUp(s)
  const app = await publish(context, fieldsDefinition)
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 900 })
    await page.goto(app.page)
    await page.getByRole('button', { name: 'Dictate into Site' }).waitFor()
    await context.setOffline(true)
    const note = page.getByRole('status').filter({ hasText: 'needs a connection' }).first()
    await note.waitFor()
    const mic = await page.getByRole('button', { name: 'Dictate into Site' }).boundingBox()
    const input = await page.getByRole('textbox', { name: 'Site' }).boundingBox()
    const label = await page.locator('a2ui-basic-textfield > label', { hasText: 'Site' }).boundingBox()
    const reason = await note.boundingBox()
    assert.ok(mic && input && label && reason)
    assert.ok(mic.y + mic.height <= input.y + 1, `the Site mic stays above its input at ${width}px`)
    assert.ok(mic.y >= label.y - 24, `the Site mic stays on the label's row at ${width}px`)
    assert.ok(reason.y >= input.y + input.height - 1, `the reason is on its own row, below the input at ${width}px`)
    assert.ok(reason.x + reason.width <= width + 1, `the reason is inside the screen at ${width}px`)
    await context.setOffline(false)
  }
})

scenario('a failed dictation and the offline reason do not overlap on a phone', async (s) => {
  const { page, context } = s
  await page.addInitScript(() => {
    navigator.mediaDevices.getUserMedia = async () => {
      const audio = new AudioContext()
      await audio.resume()
      const tone = audio.createOscillator()
      const out = audio.createMediaStreamDestination()
      tone.connect(out)
      tone.start()
      return out.stream
    }
  })
  await page.route('**/api/workspaces/1/dictation', (route) =>
    route.fulfill({ json: { engine: 'local', max_seconds: 600 } }),
  )
  await page.route('**/api/workspaces/1/dictation/warm', (route) => route.fulfill({ json: {} }))
  await page.route('**/api/workspaces/1/dictation/transcriptions', (route) =>
    route.fulfill({ status: 500, json: { error: 'the engine stopped', code: 'internal' } }),
  )
  await setUp(s)
  const app = await publish(context, fieldsDefinition)
  await page.setViewportSize({ width: 390, height: 900 })
  await page.goto(app.page)
  await page.getByRole('button', { name: 'Dictate into Site' }).click()
  await page.getByRole('timer').waitFor()
  await page.waitForTimeout(1000)
  await page.getByRole('button', { name: 'Stop dictation' }).click()
  const failure = page.locator('.ui-dictate-error')
  await failure.getByRole('button', { name: 'Try again' }).waitFor()
  await context.setOffline(true)
  const reason = page.getByRole('status').filter({ hasText: 'needs a connection' }).first()
  await reason.waitFor()
  const a = await failure.boundingBox()
  const b = await reason.boundingBox()
  assert.ok(a && b)
  const apart = a.y + a.height <= b.y + 1 || b.y + b.height <= a.y + 1
  assert.ok(apart, 'the failure and the offline reason are on different rows')
  await context.setOffline(false)
})

scenario('a dictation that finishes while Preview is open lands in the text', async (s) => {
  const { page, context } = s
  await page.addInitScript(() => {
    navigator.mediaDevices.getUserMedia = async () => {
      const audio = new AudioContext()
      await audio.resume()
      const tone = audio.createOscillator()
      const out = audio.createMediaStreamDestination()
      tone.connect(out)
      tone.start()
      return out.stream
    }
  })
  let heard
  const arrived = new Promise((resolve) => {
    heard = resolve
  })
  let release
  const held = new Promise((resolve) => {
    release = resolve
  })
  await page.route('**/api/workspaces/1/dictation', (route) =>
    route.fulfill({ json: { engine: 'local', max_seconds: 600 } }),
  )
  await page.route('**/api/workspaces/1/dictation/warm', (route) => route.fulfill({ json: {} }))
  await page.route('**/api/workspaces/1/dictation/transcriptions', async (route) => {
    heard()
    await held
    await route.fulfill({ json: { text: 'spoken phrase' } })
  })
  await setUp(s)
  const app = await publish(context)
  await page.goto(app.page)
  const box = page.getByRole('textbox', { name: 'Notes' })
  await box.fill('base')

  await page.getByRole('button', { name: 'Dictate into Notes' }).click()
  await page.getByRole('timer').waitFor()
  await page.waitForTimeout(1000)
  await page.getByRole('button', { name: 'Stop dictation' }).click()
  await arrived
  await page.getByRole('tab', { name: 'Preview' }).click()
  await page.getByRole('tabpanel', { name: 'Preview' }).waitFor()
  release()
  await page.getByRole('tabpanel', { name: 'Preview' }).getByText('base spoken phrase').waitFor()
  await page.getByRole('tab', { name: 'Write' }).click()
  assert.equal(await box.inputValue(), 'base spoken phrase')
  await page.getByRole('button', { name: 'Save' }).click()
  await page.getByRole('button', { name: /base spoken phrase/ }).waitFor()
  assert.deepEqual(await notes(context, app), ['base spoken phrase'])
})

scenario(
  'an editor bound to a literal, to another field or to a record its screen does not show is refused when the app is saved',
  async (s) => {
    const { context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const base = `/api/workspaces/1/spaces/${space.id}/apps`
    for (const value of ['template', { path: '/draft/other' }, { path: '/record/other' }, { path: '/record/notes' }]) {
      const bad = structuredClone(definition)
      bad.screens[0].components.find((c) => c.id === 'notes').value = value
      const res = await context.request.fetch(base, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        data: JSON.stringify({ name: 'Bound wrong', definition: bad }),
      })
      assert.equal(res.status(), 400, `${JSON.stringify(value)}: ${await res.text()}`)
    }
  },
)

scenario('a failed check stays visible in Preview, beside the action it blocks', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((x) => x.kind === 'private')
  const base = `/api/workspaces/1/spaces/${space.id}/apps`
  const checked = structuredClone(definition)
  checked.screens[0].components.find((c) => c.id === 'notes').checks = [
    {
      condition: { call: 'length', args: { value: { path: '/draft/notes' }, min: 5 } },
      message: 'Write at least five characters',
    },
  ]
  const app = await api(context, 'POST', base, { name: 'Checked', definition: checked })
  await api(context, 'POST', `${base}/${app.id}/publish`, { version: app.version, acknowledge: [] })
  await page.goto(`/w/1/apps/${space.id}-${app.id}`)
  await page.getByRole('textbox', { name: 'Notes' }).fill('ab')
  await page.getByText('Write at least five characters').waitFor()
  await page.getByRole('tab', { name: 'Preview' }).click()
  await page.getByRole('tabpanel', { name: 'Preview' }).getByText('Write at least five characters').waitFor()
  await page.getByRole('button', { name: 'Save' }).waitFor()
})

scenario(
  'the field’s toolbar is one row of the document editor’s icons, next to the text, and keeps the caret',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const app = await publish(context, fieldsDefinition)
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      await page.goto(app.page)
      const box = page.getByRole('textbox', { name: 'Notes' })
      const tools = page.getByRole('toolbar', { name: 'Formatting' }).getByRole('button')
      await box.fill('alpha')
      assert.deepEqual(await tools.evaluateAll((all) => all.map((b) => b.getAttribute('aria-label'))), [
        'Bold',
        'Italic',
        'Heading',
        'Bulleted list',
        'Checklist',
        'Link',
      ])
      assert.deepEqual(
        await tools.evaluateAll((all) => all.map((b) => b.querySelectorAll('svg').length)),
        [1, 1, 1, 1, 1, 1],
      )
      const spots = await Promise.all((await tools.all()).map((tool) => tool.boundingBox()))
      assert.equal(new Set(spots.map((spot) => spot.y)).size, 1, `one row at ${width}px`)
      const area = await box.boundingBox()
      const label = await page.locator('.ui-app-markdown-input .ui-field-label').boundingBox()
      const site = await page.getByRole('textbox', { name: 'Site' }).boundingBox()
      assert.ok(label.y + label.height <= spots[0].y, `the label is above the tools at ${width}px`)
      const gap = area.y - spots[0].y - spots[0].height
      assert.ok(gap >= 0 && gap <= 12, `the tools are next to the text at ${width}px: ${gap}`)
      assert.ok(Math.abs(area.width - site.width) <= 1, `the field is as wide as the others at ${width}px`)
      await box.press('ControlOrMeta+a')
      await tools.last().hover()
      await page.locator('.ui-tooltip[data-open]', { hasText: 'Link' }).waitFor()
      await page.mouse.down()
      await focusOn(box)
      await page.mouse.up()
      assert.equal(await box.inputValue(), '[alpha](https://)')
    }
  },
)
