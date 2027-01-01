import assert from 'node:assert/strict'
import { api, focusOn, scenario, setUp, smallTargets } from '../support.mjs'

const DOC = `# Welcome

This is the **knowledge base**, with a soft
line break, \`inline code\` and a [link](https://example.com).

## Getting started

- Write a note
- Link it to a card
  - A nested point

### Checklist

- [x] Invite the team
- [ ] Connect a service
  - Under a task

1. First
2. Second

> Everything is versioned in git.
>
> A second paragraph.

\`\`\`sh
taskto backup --out backup.tar.gz
\`\`\`

| Plan | Seats | Price | Note |
| --- | --- | --- | :---: |
| Solo | 1 | 0 | a |
| Team | 10 | 49 | b |

---

The last paragraph.
`

async function put({ page, context }, name, content) {
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const { id } = spaces.find((space) => space.kind === 'private')
  const url = `/api/workspaces/1/spaces/${id}/docs/${name}`
  await api(context, 'PUT', url, { content })
  const open = async () => {
    await page.goto(`/w/1/knowledge/${encodeURIComponent(`${id}:${name}`)}`)
    await page.locator('.kb-doc .ui-prose').waitFor()
  }
  await open()
  return { open, saved: async () => (await api(context, 'GET', url)).content }
}

const edit = (page) => page.getByRole('button', { name: 'Edit', exact: true }).click()
const show = (page, view) => page.getByRole('radio', { name: view, exact: true }).check()

const words = (root) =>
  root.evaluate((el) => {
    const origin = el.getBoundingClientRect()
    const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
    const found = []
    while (walker.nextNode()) {
      const node = walker.currentNode
      if (node.parentElement.closest('[contenteditable="false"]')) continue
      const style = getComputedStyle(node.parentElement)
      for (const word of node.data.matchAll(/\S+/g)) {
        const range = document.createRange()
        range.setStart(node, word.index)
        range.setEnd(node, word.index + word[0].length)
        const box = range.getBoundingClientRect()
        found.push({
          word: word[0],
          x: Math.round(box.x - origin.x),
          y: Math.round(box.y - origin.y),
          type: [
            style.fontFamily,
            style.fontSize,
            style.fontWeight,
            style.lineHeight,
            style.letterSpacing,
            style.color,
          ].join(' '),
        })
      }
    }
    return found
  })

const boxes = (root) =>
  root.evaluate((el) => {
    const origin = el.getBoundingClientRect()
    return [...el.querySelectorAll('blockquote, pre, table, th, td, hr, input')].map((part) => {
      const box = part.getBoundingClientRect()
      const style = getComputedStyle(part)
      return {
        part: part.localName,
        x: Math.round(box.x - origin.x),
        y: Math.round(box.y - origin.y),
        height: Math.round(box.height),
        edges: [style.borderTopWidth, style.borderInlineStartWidth, style.borderBottomWidth].join(' '),
        ground: part.localName === 'input' ? '' : style.backgroundColor,
      }
    })
  })

scenario('a document keeps its type, spacing and shapes from reading to Visual and Preview', async (s) => {
  const { page } = s
  await setUp(s)
  const doc = await put(s, 'welcome.md', DOC)
  const reading = page.locator('.kb-doc .ui-prose')
  const read = { words: await words(reading), boxes: await boxes(reading) }
  assert.ok(read.words.length > 50 && read.boxes.length > 15)

  await edit(page)
  const visual = page.locator('.kb-visual-prose')
  await visual.waitFor()
  assert.deepEqual(await words(visual), read.words)
  assert.deepEqual(await boxes(visual), read.boxes)

  await show(page, 'Preview')
  const preview = page.locator('.kb-editor-preview .ui-prose')
  assert.deepEqual(await words(preview), read.words)
  assert.deepEqual(await boxes(preview), read.boxes)
  assert.equal(await doc.saved(), DOC)
})

scenario('typing in Visual saves plain spaces and keeps the line breaks the text had', async (s) => {
  const { page } = s
  await setUp(s)
  const doc = await put(s, 'lines.md', 'one two\nthree four\nfive\n')
  await edit(page)
  const visual = page.locator('.kb-visual-prose')
  await visual.waitFor()
  await visual.press('ControlOrMeta+Home')
  await page.keyboard.type('Now ')
  await page.keyboard.press('End')
  await page.keyboard.type(' six')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await page.getByRole('button', { name: 'Edit', exact: true }).waitFor()
  assert.equal(await doc.saved(), 'Now one two\nthree four\nfive six\n')

  const table = await put(s, 'table.md', '| Name | Seats |\n| --- | --- |\n| a | 1 |\n')
  await edit(page)
  await visual.locator('th').first().click()
  await page.keyboard.press('End')
  await page.keyboard.type(' of plan ')
  assert.equal(
    await visual
      .locator('th')
      .first()
      .evaluate((cell) => cell.textContent),
    'Name of plan ',
  )
  await page.keyboard.type('x')
  await visual.locator('td').nth(1).click()
  await page.keyboard.press('End')
  await page.keyboard.type(' 000 ')
  await page.keyboard.type('5')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await page.getByRole('button', { name: 'Edit', exact: true }).waitFor()
  const saved = await table.saved()
  assert.match(saved, /\| Name of plan x +\|/)
  assert.match(saved, /\| 1 000 5 +\|/)
  assert.ok(!/\u00a0|&nbsp;/.test(saved), 'a space typed in a table is saved as a plain space')
})

scenario('a field has one edge: its focus ring covers its own border', async (s) => {
  const { page } = s
  await setUp(s)
  await put(s, 'plan.md', '# Plan\n')
  await edit(page)
  const ring = (field) =>
    field.evaluate((el) => {
      const style = getComputedStyle(el)
      return {
        drawn: style.outlineStyle,
        covers:
          Number.parseFloat(style.outlineWidth) >= 2 &&
          Number.parseFloat(style.outlineOffset) <= -Number.parseFloat(style.outlineWidth) + 0.01 &&
          Number.parseFloat(style.outlineWidth) > Number.parseFloat(style.borderTopWidth),
      }
    })
  await page.locator('.kb-visual-prose').focus()
  assert.deepEqual(await ring(page.locator('.kb-visual-content')), { drawn: 'solid', covers: true })
  await show(page, 'Write')
  await page.locator('.kb-editor-text').focus()
  assert.deepEqual(await ring(page.locator('.kb-editor-text')), { drawn: 'solid', covers: true })
})

const LINES = Array.from({ length: 60 }, (_, i) => `line ${i}`)

const bars = (page) =>
  page.evaluate(() => {
    const scroller = document.querySelector('.kb-page')
    const pane = scroller.getBoundingClientRect()
    const foot = document.querySelector('.kb-editor-foot')
    const box = foot.getBoundingClientRect()
    const tools = document.querySelector('.ui-editor-toolbar')?.getBoundingClientRect()
    return {
      pinned: getComputedStyle(foot).position === 'sticky',
      sideways: scroller.scrollWidth - scroller.clientWidth,
      wide: box.left <= pane.left && box.right >= pane.right,
      below: pane.bottom - box.bottom,
      top: tools ? tools.bottom : pane.top,
      bottom: Math.min(box.top, pane.bottom),
      atFoot: foot.contains(document.elementFromPoint(pane.left + pane.width / 2, pane.bottom - 2)),
    }
  })

const inWrite = (el) => {
  const style = getComputedStyle(el)
  const line = Number.parseFloat(style.lineHeight)
  const row = el.value.slice(0, el.selectionStart).split('\n').length - 1
  const top = el.getBoundingClientRect().top + el.clientTop + Number.parseFloat(style.paddingTop) - el.scrollTop
  return { top: top + row * line, bottom: top + (row + 1) * line }
}

const inVisual = (el) => {
  const at = getSelection().anchorNode
  const box = (at.nodeType === Node.TEXT_NODE ? at.parentElement : at).closest('p').getBoundingClientRect()
  return { top: box.top, bottom: box.bottom, inside: el.contains(at) }
}

for (const width of [320, 390]) {
  scenario(
    `on a ${width}px phone the Save bar covers no line a person reads or types, also with the keyboard open`,
    async (s) => {
      const { page } = s
      await setUp(s)
      const doc = await put(s, 'long.md', `${LINES.join('\n\n')}\n`)
      await edit(page)
      const write = page.locator('.kb-editor-text')
      const visual = page.locator('.kb-visual-prose')
      await write.waitFor()

      const clear = async (field, caret, where) => {
        let at = {}
        for (let tries = 0; tries < 20; tries++) {
          at = { ...(await field.evaluate(caret)), bars: await bars(page) }
          if (at.top >= at.bars.top - 0.5 && at.bottom <= at.bars.bottom + 0.5) break
          await page.waitForTimeout(50)
        }
        const said = `${where}: ${JSON.stringify(at)}`
        assert.ok(at.top >= at.bars.top - 0.5 && at.bottom <= at.bars.bottom + 0.5, `the caret is covered, ${said}`)
        assert.equal(at.bars.sideways, 0, `the page scrolls sideways, ${said}`)
        if (!at.bars.pinned) return
        assert.ok(at.bars.wide && at.bars.below <= 0.5 && at.bars.atFoot, `text shows beside the bar, ${said}`)
      }

      for (const keyboard of [0, 260, 340]) {
        await page.evaluate((hidden) => {
          const height = innerHeight - hidden
          Object.defineProperty(visualViewport, 'height', { value: height, configurable: true })
          visualViewport.dispatchEvent(new Event('resize'))
        }, keyboard)
        await page.locator(`html${keyboard ? '[data-keyboard="open"]' : ':not([data-keyboard])'}`).waitFor()

        await show(page, 'Write')
        await write.focus()
        await write.press('ControlOrMeta+End')
        await page.keyboard.type('end')
        await clear(write, inWrite, `Write, the end, keyboard ${keyboard}`)
        for (let i = 0; i < 50; i++) await page.keyboard.press('ArrowUp')
        await clear(write, inWrite, `Write, going up, keyboard ${keyboard}`)
        for (let i = 0; i < 30; i++) await page.keyboard.press('ArrowDown')
        await clear(write, inWrite, `Write, going down, keyboard ${keyboard}`)

        await show(page, 'Visual')
        await visual.focus()
        await visual.press('ControlOrMeta+End')
        await page.keyboard.type('end')
        await clear(visual, inVisual, `Visual, the end, keyboard ${keyboard}`)
        for (let i = 0; i < 30; i++) await page.keyboard.press('ArrowUp')
        await clear(visual, inVisual, `Visual, going up, keyboard ${keyboard}`)
        for (let i = 0; i < 15; i++) await page.keyboard.press('ArrowDown')
        await clear(visual, inVisual, `Visual, going down, keyboard ${keyboard}`)

        await show(page, 'Preview')
        const preview = page.locator('.kb-editor-preview .ui-prose')
        if ((await bars(page)).pinned) {
          await page.locator('.kb-page').evaluate((el) => el.scrollTo(0, el.scrollHeight))
        } else {
          await preview.evaluate((el) => el.lastElementChild.scrollIntoView({ block: 'end' }))
        }
        await clear(
          preview,
          (el) => el.lastElementChild.getBoundingClientRect().toJSON(),
          `Preview, the last line, keyboard ${keyboard}`,
        )
      }
      assert.equal(await doc.saved(), `${LINES.join('\n\n')}\n`)
    },
    { viewport: { width, height: width === 320 ? 568 : 844 }, touch: true },
  )
}

scenario(
  'on a 320px phone every formatting tool is a 44px target in one row that scrolls in itself',
  async (s) => {
    const { page } = s
    await setUp(s)
    await put(s, 'plan.md', '# Plan\n\nSome text.\n\n- [ ] A task\n- [ ] Another\n')
    await edit(page)
    for (const [view, tools] of [
      ['Write', 6],
      ['Visual', 10],
    ]) {
      await show(page, view)
      const toolbar = page.getByRole('toolbar', { name: 'Formatting' })
      const buttons = toolbar.getByRole('button')
      await buttons.nth(tools - 1).waitFor()
      assert.equal(await buttons.count(), tools)
      assert.deepEqual(await smallTargets(page, '.ui-editor-toolbar button'), [])
      const tops = await buttons.evaluateAll((all) => all.map((b) => b.getBoundingClientRect().top))
      assert.equal(new Set(tops).size, 1, 'the tools are on one row')
      assert.ok((await bars(page)).sideways <= 0, 'the page doesn’t scroll sideways')
      await buttons.first().focus()
      await page.keyboard.press('End')
      const last = await buttons.last().boundingBox()
      assert.ok(last.x >= 0 && last.x + last.width <= 320, 'the last tool comes into view')
    }
    const text = page.locator('.kb-visual-prose > p').first()
    await text.tap()
    await page.getByRole('button', { name: 'Bulleted list' }).tap()
    await page.locator('.kb-visual-prose > ul li', { hasText: 'Some text.' }).waitFor()
    assert.equal(await page.getByRole('button', { name: 'Bulleted list' }).getAttribute('aria-pressed'), 'true')

    const box = page.getByRole('checkbox', { name: 'Done: A task' })
    const at = await box.boundingBox()
    const target = await box.locator('..').boundingBox()
    assert.ok(target.height >= 43.5 && target.width >= at.width + 12, `a checkbox’s target: ${JSON.stringify(target)}`)
    await page.touchscreen.tap(at.x + at.width / 2, at.y - 7)
    assert.ok(await box.isChecked(), 'a checkbox takes a tap just above its square')
    await page.touchscreen.tap(at.x - 8, at.y + at.height / 2)
    assert.ok(!(await box.isChecked()), 'a checkbox takes a tap just beside its square')
  },
  { viewport: { width: 320, height: 568 }, touch: true },
)

scenario('a formatting tool shows its name and leaves the caret in the text', async (s) => {
  const { page } = s
  await setUp(s)
  await put(s, 'plan.md', 'Some text.\n')
  await edit(page)
  const visual = page.locator('.kb-visual-prose')
  await visual.press('ControlOrMeta+a')
  const bold = page.getByRole('button', { name: 'Bold', exact: true })
  await bold.hover()
  await page.locator('.ui-tooltip[data-open]', { hasText: 'Bold' }).waitFor()
  const typing = () => visual.evaluate((el) => el === document.activeElement)
  await page.mouse.down()
  assert.ok(await typing(), 'pressing a tool takes the caret out of the text')
  await page.mouse.up()
  assert.ok(await typing())
  assert.equal(await bold.getAttribute('aria-pressed'), 'true')
  await visual.locator('strong', { hasText: 'Some text.' }).waitFor()
})

const LINKED = 'Read the [guide](https://example.com/a) before Monday.\n'

const selected = (page) => page.evaluate(() => getSelection().toString())
const typing = (page) => focusOn(page.locator('.kb-visual-prose'), 'the focus is back in the text')
const linkBox = (page, name) => page.getByRole('dialog', { name, exact: true })
const linkTool = (page) => page.getByRole('button', { name: 'Link', exact: true })

async function save(page) {
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await page.getByRole('button', { name: 'Edit', exact: true }).waitFor()
}

scenario('the link box adds, edits and removes a link with the keyboard alone', async (s) => {
  const { page } = s
  await setUp(s)
  const doc = await put(s, 'links.md', LINKED)
  await edit(page)
  const visual = page.locator('.kb-visual-prose')
  await visual.press('ControlOrMeta+End')
  await page.keyboard.press('ArrowLeft')
  await page.keyboard.press('ControlOrMeta+Shift+ArrowLeft')
  assert.equal(await selected(page), 'Monday')

  await page.keyboard.press('Shift+Tab')
  await page.keyboard.press('End')
  await page.keyboard.press('ArrowLeft')
  await focusOn(linkTool(page))
  await page.keyboard.press('Enter')
  const add = linkBox(page, 'Add link')
  const address = add.getByRole('textbox', { name: 'Address' })
  await focusOn(address)
  assert.equal(await page.locator('.kb-visual-link-target').textContent(), 'Monday')
  await page.keyboard.type('https://example.com/b')
  await page.keyboard.press('Escape')
  await add.waitFor({ state: 'detached' })
  await typing(page)
  assert.equal(await selected(page), 'Monday', 'Escape gives the selection back')

  await linkTool(page).click()
  await focusOn(address)
  assert.equal(await address.inputValue(), '', 'what Escape left is gone')
  for (const refused of ['javascript:alert(1)', 'data:text/html,hi', 'https://']) {
    await address.fill(refused)
    await page.keyboard.press('Enter')
    await add.getByText('This address can’t be used.').waitFor()
    await focusOn(address)
    assert.equal(await address.getAttribute('aria-invalid'), 'true')
  }
  assert.equal(await visual.locator('a').count(), 1)
  await address.fill('https://example.com/b')
  await page.keyboard.press('Enter')
  await add.waitFor({ state: 'detached' })
  await typing(page)
  assert.equal(await selected(page), 'Monday', 'saving gives the selection back')
  await visual.locator('a', { hasText: 'Monday' }).waitFor()

  await page.keyboard.press('ArrowRight')
  await page.keyboard.press('ControlOrMeta+End')
  await linkTool(page).click()
  await add.getByRole('textbox', { name: 'Text' }).fill('Ask')
  await address.fill('mailto:help@example.com')
  await page.keyboard.press('Enter')
  await typing(page)
  await page.keyboard.type(' first')

  await visual.getByText('guide').click()
  await linkTool(page).click()
  const change = linkBox(page, 'Edit link')
  const current = change.getByRole('textbox', { name: 'Address' })
  await focusOn(current)
  assert.equal(await current.inputValue(), 'https://example.com/a')
  await page.keyboard.type('notes/plan.md')
  await page.keyboard.press('Enter')
  await typing(page)
  await visual.getByText('Monday').click()
  await linkTool(page).click()
  await change.getByRole('button', { name: 'Remove link' }).click()
  await typing(page)
  await save(page)
  assert.equal(
    await doc.saved(),
    'Read the [guide](notes/plan.md) before Monday.[Ask](mailto:help@example.com) first\n',
  )
})

for (const width of [320, 390]) {
  scenario(
    `on a ${width}px phone the link box fits above the keyboard, clear of the text it is for`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await put(s, 'links.md', LINKED)
      await edit(page)
      await show(page, 'Visual')
      await page.locator('.kb-visual-prose').getByText('guide').tap()
      await linkTool(page).tap()
      const box = linkBox(page, 'Edit link')
      await focusOn(box.getByRole('textbox', { name: 'Address' }))
      assert.deepEqual(await smallTargets(page, '.ui-link-box :is(button, input)'), [])
      for (const keyboard of [0, 260]) {
        const room = await page.evaluate((hidden) => {
          const height = innerHeight - hidden
          Object.defineProperty(visualViewport, 'height', { value: height, configurable: true })
          visualViewport.dispatchEvent(new Event('resize'))
          return height
        }, keyboard)
        const at = await box.boundingBox()
        const text = await page.locator('.kb-visual-link-target').boundingBox()
        const said = JSON.stringify({ at, text, room })
        assert.ok(at.x >= 0 && at.x + at.width <= width, `the box is inside the screen, ${said}`)
        assert.ok(at.y >= 0 && at.y + at.height <= room, `the box is above the keyboard, ${said}`)
        if (keyboard === 0) {
          assert.ok(at.y >= text.y + text.height || at.y + at.height <= text.y, `the box covers the text, ${said}`)
        }
      }
      assert.ok((await bars(page)).sideways <= 0, 'the page doesn’t scroll sideways')
      await box.getByRole('button', { name: 'Cancel' }).tap()
      await box.waitFor({ state: 'detached' })
      await typing(page)
    },
    { viewport: { width, height: width === 320 ? 568 : 844 }, touch: true },
  )
}
