import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { openReply, streamReply } from '../replies.mjs'
import { scenario } from '../support.mjs'

const penguin = readFileSync(new URL('../testdata/penguin.svg', import.meta.url), 'utf8').trimEnd()
const F = '```'
const LINES =
  '<svg viewBox="0 0 40 20"><title>Dark lines</title><path d="M0 10H40" stroke="black" stroke-width="4"/></svg>'

const drawn = (page, count) =>
  page.waitForFunction(
    (n) => {
      const pictures = [...document.querySelectorAll('.ui-chat-drawing .svg-picture-image')]
      return pictures.length === n && pictures.every((p) => !p.hidden && p.complete && p.naturalWidth > 0)
    },
    count,
    { timeout: 10_000 },
  )

for (const [width, touch] of [
  [390, true],
  [1440, false],
]) {
  scenario(
    `a penguin sent raw and in a fence is drawn, enlarged and downloaded, at ${width}px`,
    async (s) => {
      const { page } = s
      await page.setViewportSize({ width, height: 900 })
      await openReply(s, `Here it is:\n\n${penguin}\n\nAnd again:\n\n${F}svg\n${penguin}\n${F}\n\n${LINES}`)
      const figures = page.getByRole('figure', { name: 'Drawing: A penguin' })
      for (const at of [0, 1]) {
        await figures.nth(at).scrollIntoViewIfNeeded()
        const picture = figures.nth(at).getByRole('img', { name: 'A penguin' })
        await picture.waitFor()
        assert.ok(await picture.evaluate((img) => img.naturalWidth > 100))
      }
      assert.equal(await page.locator('.ui-chat-markdown', { hasText: '<' }).count(), 0)

      const expand = figures.first().getByRole('button', { name: 'Expand the drawing' })
      if (touch) {
        const size = await expand.boundingBox()
        assert.ok(size.width >= 44 && size.height >= 44, `the button is ${size.width}×${size.height}`)
      }
      await expand.focus()
      await page.keyboard.press('Enter')
      const dialog = page.getByRole('dialog', { name: 'A penguin' })
      await dialog.getByRole('img', { name: 'A penguin' }).waitFor()
      const fits = await dialog.evaluate((el) => {
        const body = el.querySelector('.ui-dialog-body')
        return body.scrollHeight <= body.clientHeight + 1 && body.scrollWidth <= body.clientWidth + 1
      })
      assert.ok(fits, 'the enlarged drawing fits its dialog')
      await page.keyboard.press('Escape')
      await dialog.waitFor({ state: 'detached' })
      assert.equal(await expand.evaluate((el) => el === document.activeElement), true)

      const saving = page.waitForEvent('download')
      await figures.first().getByRole('button', { name: 'Download the picture' }).click()
      const file = await saving
      assert.equal(file.suggestedFilename(), 'A penguin.svg')
      const saved = readFileSync(await file.path(), 'utf8')
      const shown = await figures.first().getByRole('img').getAttribute('src')
      assert.equal(saved, Buffer.from(shown.split(',')[1], 'base64').toString('utf8'))

      await figures.first().getByRole('radio', { name: 'Preview' }).focus()
      await page.keyboard.press('ArrowRight')
      await figures.first().locator('pre').getByText('radialGradient').first().waitFor()

      await page.emulateMedia({ colorScheme: 'dark' })
      const lines = page.getByRole('figure', { name: 'Drawing: Dark lines' })
      await lines.scrollIntoViewIfNeeded()
      const paper = await lines.getByRole('img').evaluate((img) => getComputedStyle(img).backgroundColor)
      assert.equal(paper, 'rgb(255, 255, 255)')
      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
      )
      assert.equal(overflow, 0, 'the page scrolls sideways')
    },
    { touch },
  )
}

scenario('a drawing that streams in shows no markup and is drawn once, through the save and a reconnect', async (s) => {
  const { page } = s
  const reply = await streamReply(s)
  await reply.write('Here it is:')
  await page.locator('.ui-chat-markdown').waitFor()
  await page.evaluate(() => {
    window.__shown = []
    window.__pictures = new Set()
    const look = () => {
      const text = document.querySelector('.ui-chat-msg[data-role="assistant"]')?.textContent ?? ''
      if (/[<>]/.test(text)) window.__shown.push(text.slice(0, 80))
      for (const el of document.querySelectorAll('.svg-picture-image')) window.__pictures.add(el)
    }
    new MutationObserver(look).observe(document.body, { subtree: true, childList: true, characterData: true })
  })
  const text = `Here it is:\n\n${penguin}`
  for (let cut = 13; cut < text.length; cut += 60) await reply.write(text.slice(0, cut))
  await reply.write(text)
  await drawn(page, 1)
  const height = await page.locator('.ui-chat-drawing').evaluate((el) => el.offsetHeight)
  await reply.write(`${text}\n\nI hope`)
  await reply.save(`${text}\n\nI hope you like it.`)
  await reply.save(`${text}\n\nI hope you like it.`)
  await page.getByText('I hope you like it.').waitFor()
  await drawn(page, 1)
  const after = await page.evaluate(() => ({ shown: window.__shown, pictures: window.__pictures.size }))
  assert.deepEqual(after, { shown: [], pictures: 1 })
  assert.equal(await page.locator('.ui-chat-drawing').evaluate((el) => el.offsetHeight), height)
})

scenario('a hostile drawing in a reply runs nothing and requests nothing', async (s) => {
  const { page } = s
  const heard = []
  const listener = createServer((request, response) => {
    heard.push(request.url)
    response.end()
  })
  await new Promise((ok) => listener.listen(0, '127.0.0.1', ok))
  try {
    const outside = `http://127.0.0.1:${listener.address().port}`
    const hostile = `<svg viewBox="0 0 9 9" onload="window.top.ran = true"><title>Trap</title>
<script>window.top.ran = true</script><script href="${outside}/script"/><image href="${outside}/image" width="9" height="9"/>
<style>@import "${outside}/sheet"; rect { fill: url(${outside}/fill) }</style><rect width="9" height="9"/>
<foreignObject width="9" height="9"><img xmlns="http://www.w3.org/1999/xhtml" src="${outside}/html" onerror="window.top.ran = true"/></foreignObject></svg>`
    await openReply(s, `${hostile}\n\n${F}svg\n${hostile}\n${F}`)
    await drawn(page, 2)
    await page.getByRole('button', { name: 'Expand the drawing' }).first().click()
    await page.getByRole('dialog', { name: 'Trap' }).getByRole('img').waitFor()
    await page.waitForTimeout(300)
    assert.deepEqual(heard, [])
    assert.equal(await page.evaluate(() => window.ran), undefined)
  } finally {
    listener.close()
  }
})

scenario('a drawing that moves stands still when the browser asks for reduced motion', async (s) => {
  const { page } = s
  await openReply(
    s,
    '<svg viewBox="0 0 9 9"><rect width="9" height="9"><animate attributeName="x" to="9" dur="1s"/></rect></svg>',
  )
  const picture = page.locator('.ui-chat-drawing .svg-picture-image')
  const moves = async () => atob((await picture.getAttribute('src')).split(',')[1]).includes('animate')
  await drawn(page, 1)
  assert.equal(await moves(), true)
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.waitForFunction(() => {
    const src = document.querySelector('.ui-chat-drawing .svg-picture-image')?.src
    return src && !atob(src.split(',')[1]).includes('animate')
  })
  await drawn(page, 1)
})

scenario('a long reply of heavy drawings draws only those near the screen', async (s) => {
  const { page } = s
  const heavy = (n) =>
    `<svg viewBox="0 0 400 400"><title>Heavy ${n}</title>${`<circle cx="${n}" cy="9" r="5"/>`.repeat(1900)}</svg>`
  await openReply(s, Array.from({ length: 40 }, (_, n) => heavy(n)).join('\n\n'))
  await page.getByRole('img', { name: 'Heavy 39' }).waitFor()
  assert.equal(await page.locator('.ui-chat-drawing').count(), 40)
  assert.ok((await page.locator('.svg-picture-image').count()) < 10)
  await page.locator('.ui-chat-transcript').evaluate((el) => el.scrollTo(0, 0))
  await page.getByRole('img', { name: 'Heavy 0', exact: true }).waitFor()
  assert.ok((await page.locator('.svg-picture-image').count()) < 10)
})
