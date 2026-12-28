import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { api, scenario, setUp } from '../support.mjs'

const png = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
)
const webm = Buffer.from(
  'GkXfo59ChoEBQveBAULygQRC84EIQoKEd2VibUKHgQRChYECGFOAZwEAAAAAAAG3EU2bdLlNu4tTq4QVSalmU6yBbk27i1OrhBZUrmtTrIGTTbuLU6uEH0O2dVOsgdRNu4xTq4QcU7trU6yCAaXsrgAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAVSalmoCrXsYMPQkBEiYRDSKl5TYCGQ2hyb21lV0GGQ2hyb21lFlSua7yuuteBAXPFh3ZU1AHWs72DgQFV7oEBhoVWX1ZQOOCdsIEQuoEQU8CBAVWwkFWxgQFVuYECVbqBDVW7gQEfQ7Z1AQAAAAAAAMXngQCgzqGjgQAAABACAJ0BKhAAEAAABwiFhYiZhIgBJBAAYGsA/v+6/0B1oaampO6BAaWfEAIAnQEqEAAQAAAHCIWFiJmEiAEkEABgawD+/7qDAKC3oZaBAGkA0QEAABAJIADAAMLBf6AAQAAAdaGZppfugQGlktEBAAAQCSAAwADCwX+gAEAAAPuBAKC3oZaBAMgA0QEAABAJIADAAMLBf6AAQAAAdaGZppfugQGlktEBAAAQCSAAwADCwX+gAEAAAPuBaRxTu2uNu4uzgQC3hveBAfGB1A==',
  'base64',
)

function pdf() {
  const objects = [
    '<< /Type /Catalog /Pages 2 0 R >>',
    '<< /Type /Pages /Count 2 /Kids [3 0 R 4 0 R] >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 180 240] /Contents 5 0 R >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 240 180] /Contents 5 0 R >>',
  ]
  const drawing = '1 0 0 rg 0 0 240 240 re f\n'
  objects.push(`<< /Length ${drawing.length} >>\nstream\n${drawing}endstream`)
  let file = '%PDF-1.4\n'
  const offsets = []
  for (const [index, object] of objects.entries()) {
    offsets.push(file.length)
    file += `${index + 1} 0 obj\n${object}\nendobj\n`
  }
  const xref = file.length
  file += `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`
  for (const offset of offsets) file += `${String(offset).padStart(10, '0')} 00000 n \n`
  file += `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`
  return Buffer.from(file)
}

function wave() {
  const bytes = Buffer.alloc(44 + 800)
  bytes.write('RIFF')
  bytes.writeUInt32LE(bytes.length - 8, 4)
  bytes.write('WAVEfmt ', 8)
  bytes.writeUInt32LE(16, 16)
  bytes.writeUInt16LE(1, 20)
  bytes.writeUInt16LE(1, 22)
  bytes.writeUInt32LE(8000, 24)
  bytes.writeUInt32LE(8000, 28)
  bytes.writeUInt16LE(1, 32)
  bytes.writeUInt16LE(8, 34)
  bytes.write('data', 36)
  bytes.writeUInt32LE(800, 40)
  bytes.fill(128, 44)
  return bytes
}

async function seed(s, files) {
  await setUp(s)
  const { spaces } = await api(s.context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((candidate) => candidate.kind === 'private')
  const base = `/api/workspaces/1/spaces/${space.id}/docs`
  for (const [name, data] of Object.entries(files)) {
    const path = name.split('/').map(encodeURIComponent).join('/')
    const reply = await s.context.request.put(`${base}/${path}`, {
      headers: { 'Content-Type': 'application/octet-stream' },
      data,
    })
    assert.equal(reply.status(), 201, `${name}: ${await reply.text()}`)
  }
}

scenario('a private attachment PNG opens in My files and only Download saves the file', async (s) => {
  const { page } = s
  await seed(s, { 'attachments/2026-12-07/Screenshot (2).PNG': png })
  const downloads = []
  page.on('download', (download) => downloads.push(download))
  await page.goto('/w/1/files')
  await page.getByRole('button', { name: 'Chat uploads', exact: true }).click()
  await page.getByRole('button', { name: '2026-12-07', exact: true }).click()
  await page.getByRole('link', { name: 'Screenshot (2).PNG', exact: true }).click()
  const preview = page.getByRole('img', { name: 'Preview of Screenshot (2).PNG' })
  await preview.waitFor()
  assert.equal(await preview.evaluate((img) => img.naturalWidth), 1)
  assert.deepEqual(downloads, [])
  const downloaded = page.waitForEvent('download')
  await page.getByRole('link', { name: 'Download', exact: true }).click()
  assert.equal((await downloaded).suggestedFilename(), 'Screenshot (2).PNG')
})

scenario(
  'Files & Docs renders PDF pages, UTF-8 text and media, with file details for unsupported content',
  async (s) => {
    const { page } = s
    const inert = '<img src="/file-preview-external" onerror="window.previewExecuted = true">'
    await seed(s, {
      'report.pdf': pdf(),
      'report.txt': Buffer.from(inert),
      'recording.wav': wave(),
      'clip.webm': webm,
      'example.html': Buffer.from(
        `<h1>Overview</h1>${inert}<script>parent.previewExecuted = true</script><a href="report.txt">Read report</a><a href="../outside">Outside</a>`,
      ),
      'broken.png': Buffer.from('invalid PNG'),
    })
    await page.goto('/w/1/knowledge')
    const tree = page.getByRole('list', { name: 'Documents' })
    const open = async (label) => {
      const back = page.getByRole('button', { name: 'Back to the documents' })
      if (await back.isVisible()) await back.click()
      await tree.getByRole('button', { name: label }).click()
    }
    const requested = []
    const downloads = []
    page.on('request', (request) => requested.push(request.url()))
    page.on('download', (download) => downloads.push(download))

    await open(/^report\.pdf/)
    const canvas = page.getByRole('img', { name: 'Preview of report.pdf' })
    await canvas.waitFor()
    assert.deepEqual(
      await canvas.evaluate((el) => [...el.getContext('2d').getImageData(1, 1, 1, 1).data]),
      [255, 0, 0, 255],
    )
    await page.getByRole('button', { name: 'Next page' }).click()
    await page.getByText('Page 2 of 2', { exact: true }).waitFor()
    await canvas.waitFor()
    assert.equal(await canvas.evaluate((el) => el.width > el.height), true)
    assert.equal(
      await canvas.evaluate((el) => {
        const view = el.getBoundingClientRect()
        return view.left >= 0 && view.right <= window.innerWidth
      }),
      true,
    )

    await open(/^report\.txt/)
    await page.getByText(inert, { exact: true }).waitFor()
    await open(/^recording\.wav/)
    await page.waitForFunction(() => document.querySelector('audio[controls]')?.readyState >= 1)
    await open(/^clip\.webm/)
    await page.waitForFunction(() => document.querySelector('video[controls]')?.videoWidth === 16)
    await open(/^example\.html/)
    const details = page.getByRole('region', { name: 'Preview of example.html' })
    const frame = details.locator('iframe')
    await frame.contentFrame().getByRole('heading', { name: 'Overview' }).waitFor()
    assert.equal(await frame.getAttribute('sandbox'), 'allow-same-origin')
    assert.equal(await frame.contentFrame().locator('img,script').count(), 0)
    assert.equal(await frame.contentFrame().getByRole('link').count(), 1)
    await details.getByRole('link', { name: 'Download', exact: true }).waitFor()
    assert.equal(
      requested.some((url) => url.includes('/file-preview-external')),
      false,
    )
    assert.equal(await page.evaluate(() => window.previewExecuted), undefined)
    await frame.contentFrame().getByRole('link', { name: 'Read report' }).click()
    await page.getByText(inert, { exact: true }).waitFor()

    await open(/^broken\.png/)
    await page.getByText('This file can’t be previewed; download it to open it.').waitFor()
    assert.deepEqual(downloads, [])
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)

scenario('Files & Docs drops files into a folder, keeps the original and filters the numbered copy', async (s) => {
  const { page, context } = s
  await seed(s, { 'Café/plan.md': Buffer.from('Original') })
  await page.goto('/w/1/knowledge')
  const folder = page.getByRole('list', { name: 'Documents' }).getByRole('button', { name: /^Café/ })
  const transfer = await page.evaluateHandle(() => {
    const data = new DataTransfer()
    data.items.add(new File(['Replacement'], 'plan.md'))
    data.items.add(new File(['fixture'], '.env'))
    return data
  })
  await folder.dispatchEvent('dragover', { dataTransfer: transfer })
  await folder.dispatchEvent('drop', { dataTransfer: transfer })
  await transfer.dispose()
  await page.getByText(/Skipped .env/).waitFor()
  await page.getByRole('searchbox', { name: 'Find files and folders, or search inside them' }).fill('plan cafe')
  await page.getByRole('button', { name: /^plan \(2\)\.md/ }).click()
  await page.getByText('Replacement', { exact: true }).waitFor()
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const base = `/api/workspaces/1/spaces/${spaces.find((space) => space.kind === 'private').id}/docs`
  assert.equal((await api(context, 'GET', `${base}/Caf%C3%A9/plan.md`)).content, 'Original')
  assert.deepEqual((await api(context, 'GET', base)).docs.map((doc) => doc.path).sort(), [
    'Café/plan (2).md',
    'Café/plan.md',
  ])
})

for (const [label, viewport, touch] of [
  ['desktop', { width: 1440, height: 900 }, false],
  ['phone', { width: 390, height: 844 }, true],
]) {
  scenario(
    `the Files & Docs box narrows the list, keeps a long query inside it and searches on Enter (${label})`,
    async (s) => {
      const { page } = s
      await seed(s, {
        'planning/Launch map.whiteboard.json': Buffer.from('{"version":1,"shapes":[]}'),
        'planning/launch.txt': Buffer.from('The orchard opens in spring.'),
        'other.txt': Buffer.from('Nothing here.'),
      })
      const searches = []
      page.on('request', (request) => request.url().includes('/search') && searches.push(request.url()))
      await page.goto('/w/1/knowledge')
      const box = page.getByRole('searchbox', { name: 'Find files and folders, or search inside them' })
      const tree = page.getByRole('list', { name: 'Documents' })
      await box.fill('launch')
      await page
        .locator('.kb-side')
        .getByRole('button', { name: /^Launch map/ })
        .waitFor()
      await tree.getByRole('button', { name: /^launch\.txt/ }).waitFor()
      await tree.getByRole('button', { name: /^other\.txt/ }).waitFor({ state: 'detached' })

      await box.fill('a very long query '.repeat(20))
      const row = page.getByRole('button', { name: /^Search inside files for/ })
      const [field, cut] = [await box.boundingBox(), await row.boundingBox()]
      assert.ok(cut.x + cut.width <= field.x + field.width + 0.5, `the row is ${cut.width}px, the box ${field.width}px`)
      assert.equal(await page.locator('.kb-side').evaluate((el) => el.scrollWidth <= el.clientWidth), true)
      assert.equal(
        await row.locator('.ui-button-label').evaluate((el) => {
          return el.scrollWidth > el.clientWidth && getComputedStyle(el).textOverflow === 'ellipsis'
        }),
        true,
      )
      if (touch) assert.ok(cut.height >= 44, `the row is ${cut.height}px high`)
      assert.deepEqual(searches, [])

      await box.fill('orchard')
      await box.press('Enter')
      await page.getByRole('heading', { name: /^Results for/ }).waitFor()
      assert.ok(searches.length > 0)
    },
    { viewport, touch },
  )
}

const penguin = readFileSync(new URL('../testdata/penguin.svg', import.meta.url), 'utf8')

const openFile = async (page, name) => {
  const back = page.getByRole('button', { name: 'Back to the documents' })
  if (await back.isVisible()) await back.click()
  await page.getByRole('list', { name: 'Documents' }).getByRole('button', { name }).click()
}

const pixel = (image, x, y) =>
  image.evaluate(
    (img, [across, down]) => {
      const canvas = document.createElement('canvas')
      canvas.width = img.naturalWidth
      canvas.height = img.naturalHeight
      const context = canvas.getContext('2d')
      context.drawImage(img, 0, 0)
      return [...context.getImageData(canvas.width * across, canvas.height * down, 1, 1).data]
    },
    [x, y],
  )

for (const [label, options] of [
  ['desktop', { viewport: { width: 1440, height: 900 } }],
  ['phone', { viewport: { width: 390, height: 844 }, touch: true }],
]) {
  scenario(
    `Files & Docs shows an SVG as a picture and keeps Download beside it (${label})`,
    async (s) => {
      const { page } = s
      await seed(s, {
        'penguin.svg': Buffer.from(penguin),
        'bare.svg': Buffer.from(penguin.replace(' xmlns="http://www.w3.org/2000/svg"', '')),
        'broken.svg': Buffer.from(penguin.slice(0, 900)),
      })
      await page.goto('/w/1/knowledge')
      for (const name of ['penguin.svg', 'bare.svg']) {
        await openFile(page, new RegExp(`^${name.replace('.', '\\.')}`))
        const image = page.getByRole('img', { name: `Preview of ${name}` })
        await image.waitFor()
        assert.match(await image.getAttribute('src'), /^data:image\/svg\+xml;base64,/)
        assert.deepEqual(await pixel(image, 0.5, 0.625), [255, 255, 255, 255])
        assert.deepEqual(await pixel(image, 172 / 400, 170 / 480), [16, 21, 31, 255])
        const box = await image.boundingBox()
        assert.ok(box.x >= 0 && box.x + box.width <= options.viewport.width, `the picture is ${box.width}px wide`)
        assert.ok(box.width > 200 && Math.abs(box.width / box.height - 400 / 480) < 0.02)
      }
      const downloaded = page.waitForEvent('download')
      await page.getByRole('link', { name: 'Download', exact: true }).click()
      assert.equal((await downloaded).suggestedFilename(), 'bare.svg')

      await openFile(page, /^broken\.svg/)
      await page.getByText('This file can’t be previewed; download it to open it.').waitFor()
      await page.getByRole('link', { name: 'Download', exact: true }).waitFor()
    },
    options,
  )
}

const FETCHED = ['/image.png', '/html.png', '/frame', '/import.css', '/set.png', '/srcset.png', '/link.css']

scenario(
  'an SVG with a script, a handler, a foreignObject and remote pictures runs and requests nothing',
  async (s) => {
    const { page, context } = s
    const hits = []
    const outside = createServer((request, response) => {
      hits.push(request.url)
      response.writeHead(204, { 'Access-Control-Allow-Origin': '*' }).end()
    })
    await new Promise((resolve) => outside.listen(0, '127.0.0.1', resolve))
    try {
      const remote = `http://127.0.0.1:${outside.address().port}`
      const act = (name) => `top.svgRan = '${name}'; fetch('${remote}/${name}')`
      const hostile = `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 40 20" onload="${act('load')}">
      <style>@import url(${remote}/import.css); @font-face { font-family: far; src: url("${remote}/font.woff2") } text { font-family: far } #plain { mask-image: url(${remote}/mask.png) }</style>
      <script>${act('script')}</script>
      <rect width="40" height="20" fill="#00ff00"/>
      <rect id="plain" width="1" height="1"/>
      <image href="${remote}/image.png" width="5" height="5" onerror="${act('error')}"/>
      <image xlink:href="${remote}/xlink.png" width="5" height="5"/>
      <image width="5" height="5"><set attributeName="href" to="${remote}/set.png"/></image>
      <rect width="5" height="5" fill="url(${remote}/paint.svg#a)" style="mask: url('${remote}/style.svg#a')"/>
      <text y="15">far</text>
      <foreignObject width="10" height="10"><div xmlns="http://www.w3.org/1999/xhtml">
        <img src="${remote}/html.png" onerror="${act('html-error')}"/>
        <iframe src="${remote}/frame"></iframe>
        <img srcset="${remote}/srcset.png 1x"/>
        <link rel="stylesheet" href="${remote}/link.css"/>
      </div></foreignObject>
    </svg>`

      const control = await context.newPage()
      await control.setContent(hostile)
      await control.waitForFunction(() => window.svgRan)
      for (let tries = 0; tries < 100 && !FETCHED.every((url) => hits.includes(url)); tries++)
        await control.waitForTimeout(50)
      for (const url of ['/load', ...FETCHED])
        assert.ok(hits.includes(url), `inline, the fixture asks for ${url}: ${hits}`)
      await control.close()

      await seed(s, { 'hostile.svg': Buffer.from(hostile) })
      await page.goto('/w/1/knowledge')
      hits.length = 0
      const requested = []
      const opened = []
      page.on('request', (request) => requested.push(request.url()))
      context.on('page', (other) => opened.push(other.url()))
      await openFile(page, /^hostile\.svg/)
      const image = page.getByRole('img', { name: 'Preview of hostile.svg' })
      await image.waitFor()
      assert.deepEqual(await pixel(image, 0.75, 0.75), [0, 255, 0, 255])
      await image.click()
      await page.waitForTimeout(500)
      assert.deepEqual(hits, [])
      assert.deepEqual(
        requested.filter((url) => url.startsWith(remote) || url.startsWith('blob:')),
        [],
      )
      assert.deepEqual(opened, [])
      assert.equal(await page.evaluate(() => window.svgRan), undefined)

      const address = await image.getAttribute('src')
      const picture = Buffer.from(address.slice(address.indexOf(',') + 1), 'base64').toString()
      assert.ok(!picture.includes(remote), `the picture names an outside address: ${picture}`)
      const alone = await context.newPage()
      const asked = []
      alone.on('request', (request) => asked.push(request.url()))
      await alone.goto(address)
      assert.equal(await alone.evaluate(() => document.documentElement.localName), 'svg')
      await alone.waitForTimeout(500)
      assert.deepEqual(hits, [])
      assert.deepEqual(
        asked.filter((url) => !url.startsWith('data:')),
        [],
      )
      assert.equal(await alone.evaluate(() => window.svgRan), undefined)
      await alone.close()

      assert.equal(await page.locator('#plain, foreignObject, a[href^="blob:"], a[href^="data:"]').count(), 0)
    } finally {
      outside.closeAllConnections()
      await new Promise((resolve) => outside.close(resolve))
    }
  },
)

const RED_THEN_BLUE = {
  'moving.gif':
    'R0lGODlhMAAgAPAAAP8AAAAAACH/C05FVFNDQVBFMi4wAwEAAAAh+QQACgAAACwAAAAAMAAgAAACJoSPqcvtD6OctNqLs968+w+G4kiW5omm6sq27gvH8kzX9o3n+l0AACH5BAAKAAAALAAAAAAwACAAgAAA/wAAAAImhI+py+0Po5y02ouz3rz7D4biSJbmiabqyrbuC8fyTNf2jef6XQAAOw==',
  'moving.webp':
    'UklGRoQAAABXRUJQVlA4WAoAAAACAAAALwAAHwAAQU5JTQYAAAD/////AABBTk1GKAAAAAAAAAAAAC8AAB8AAGQAAAJWUDhMDwAAAC8vwAcABxD9j/4HIqL/AQBBTk1GKAAAAAAAAAAAAC8AAB8AAGQAAABWUDhMDwAAAC8vwAcABxDR//4HIqL/AQA=',
}
const AVIF =
  'AAAAIGZ0eXBhdmlmAAAAAGF2aWZtaWYxbWlhZk1BMUEAAADrbWV0YQAAAAAAAAAhaGRscgAAAAAAAAAAcGljdAAAAAAAAAAAAAAAAAAAAAAOcGl0bQAAAAAAAQAAAB5pbG9jAAAAAEQAAAEAAQAAAAEAAAETAAAAJgAAAChpaW5mAAAAAAABAAAAGmluZmUCAAAAAAEAAGF2MDFDb2xvcgAAAABqaXBycAAAAEtpcGNvAAAAFGlzcGUAAAAAAAAAMAAAACAAAAAQcGl4aQAAAAADCAgIAAAADGF2MUOBIAAAAAAAE2NvbHJuY2x4AAEAAgAGgAAAABdpcG1hAAAAAAAAAAEAAQQBAoMEAAAALm1kYXQSAAoJOBUv+wgIEDSAMhcQAACyhCKsMUvub6GkC/3yAPRdI9l7hA=='
const STILL_NOTE = 'Shown still because your device is set to reduce motion. Download it to see it move.'

for (const reducedMotion of ['no-preference', 'reduce']) {
  const moves = reducedMotion === 'no-preference'
  scenario(
    moves
      ? 'Files & Docs draws and plays a GIF and a WebP, and an AVIF stays a download whatever its name'
      : 'Files & Docs shows the first frame of a GIF and a WebP to a person who asked for less motion',
    async (s) => {
      const { page } = s
      const files = Object.fromEntries(
        Object.entries(RED_THEN_BLUE).map(([name, data]) => [name, Buffer.from(data, 'base64')]),
      )
      const avif = Buffer.from(AVIF, 'base64')
      await seed(s, { ...files, 'photo.avif': avif, 'renamed.webp': avif })
      await page.goto('/w/1/knowledge')
      for (const name of Object.keys(files)) {
        await openFile(page, new RegExp(`^${name.replace('.', '\\.')}`))
        const image = page.getByRole('img', { name: `Preview of ${name}` })
        await image.waitFor()
        assert.deepEqual(await image.evaluate((img) => [img.naturalWidth, img.naturalHeight]), [48, 32])
        assert.deepEqual(await pixel(image, 0.5, 0.5), [255, 0, 0, 255])
        const looks = new Set()
        for (let shot = 0; shot < 12 && !(moves && looks.size > 1); shot++) {
          looks.add((await image.screenshot()).toString('base64'))
          await page.waitForTimeout(60 + 17 * shot)
        }
        assert.equal(looks.size, moves ? 2 : 1, `${name} was seen in ${looks.size} ways`)
        assert.equal(await page.getByText(STILL_NOTE).count(), moves ? 0 : 1)
        await page.getByRole('link', { name: 'Download', exact: true }).waitFor()
      }
      if (!moves) return
      for (const name of [/^photo\.avif/, /^renamed\.webp/]) {
        await openFile(page, name)
        await page.getByText('This file can’t be previewed; download it to open it.').waitFor()
        await page.getByRole('link', { name: 'Download', exact: true }).waitFor()
      }
    },
    { contextOptions: { reducedMotion } },
  )
}

scenario('a moving picture stops and starts with the reduced motion setting, from one download', async (s) => {
  const { page } = s
  await seed(s, { 'moving.gif': Buffer.from(RED_THEN_BLUE['moving.gif'], 'base64') })
  await page.goto('/w/1/knowledge')
  const downloads = []
  page.on('request', (request) => {
    if (/moving\.gif\?.*raw=true/.test(request.url())) downloads.push(request.url())
  })
  await openFile(page, /^moving\.gif/)
  const image = page.getByRole('img', { name: 'Preview of moving.gif' })
  const looks = async (enough) => {
    const seen = new Set()
    for (let shot = 0; shot < 12 && seen.size < enough; shot++) {
      seen.add((await image.screenshot()).toString('base64'))
      await page.waitForTimeout(60 + 17 * shot)
    }
    return seen.size
  }
  assert.equal(await looks(2), 2)
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.getByText(STILL_NOTE).waitFor()
  assert.equal(await looks(3), 1)
  assert.deepEqual(await pixel(image, 0.5, 0.5), [255, 0, 0, 255])
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  await page.getByText(STILL_NOTE).waitFor({ state: 'detached' })
  assert.equal(await looks(2), 2)
  assert.equal(downloads.length, 1, `the file was asked for ${downloads.length} times`)
})
