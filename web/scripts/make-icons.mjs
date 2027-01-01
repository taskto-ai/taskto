#!/usr/bin/env node

import { mkdirSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'
import mark from '../src/brandMark.json' with { type: 'json' }

const root = join(dirname(fileURLToPath(import.meta.url)), '..', '..')
const icons = join(root, 'web', 'public', 'icons')
const tray = join(root, 'desktop', 'tray')
const windows = join(root, 'desktop', 'packaging', 'windows')

const GREEN = '#00a86b'
const GREY = '#8a919e'
const INK = '#0b0d12'
const PAPER = '#ffffff'
const AMBER = '#ffb020'

const plane = `<path fill="${INK}" opacity=".6" d="${mark.rearFold}"/>
    <path fill="${INK}" d="${mark.keel}"/>
    <path fill="${PAPER}" d="${mark.wings}"/>`

const tile = ({
  size = 512,
  rounded = true,
  scale = 6.4,
} = {}) => `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512"${size ? ` width="${size}" height="${size}"` : ''}>
  <title>taskto.ai</title>
  <rect width="512" height="512"${rounded ? ' rx="120"' : ''} fill="${GREEN}"/>
  <g transform="translate(256 256) scale(${scale}) translate(-32 -32)">
    ${plane}
  </g>
</svg>
`

const badges = {
  attention: (on) =>
    `<path d="M45 36.5v10" stroke="${on}" stroke-width="5" stroke-linecap="round"/><circle cx="45" cy="54" r="2.9" fill="${on}"/>`,
  paused: (on) => `<path d="M40.5 38.5v13M49.5 38.5v13" stroke="${on}" stroke-width="5" stroke-linecap="round"/>`,
  working: (on) =>
    `<path d="M40 37 54 45 40 53Z" fill="${on}" stroke="${on}" stroke-width="2" stroke-linejoin="round"/>`,
}
const SLASH = 'M9 9 55 55'

function trayIcon(state) {
  const ground = state === 'offline' ? GREY : GREEN
  const badge = badges[state]
  const sign = badge
    ? `<circle cx="45" cy="45" r="21.5" fill="${ground}"/><circle cx="45" cy="45" r="19.5" fill="${PAPER}"/>
    <circle cx="45" cy="45" r="17" fill="${state === 'attention' ? AMBER : INK}"/>${badge(state === 'attention' ? INK : PAPER)}`
    : state === 'offline'
      ? `<path d="${SLASH}" stroke="${ground}" stroke-width="13" stroke-linecap="round"/><path d="${SLASH}" stroke="${INK}" stroke-width="6" stroke-linecap="round"/>`
      : ''
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64">
  <clipPath id="tile"><rect width="64" height="64" rx="15"/></clipPath>
  <g clip-path="url(#tile)">
    <rect width="64" height="64" fill="${ground}"/>
    <g transform="translate(32 32) scale(.84) translate(-32 -32)">${plane}</g>
    ${sign}
  </g>
</svg>`
}

function trayTemplate(state) {
  const badge = badges[state]
  const cut = badge
    ? '<circle cx="45" cy="45" r="21.5"/>'
    : state === 'offline'
      ? `<path d="${SLASH}" stroke="black" stroke-width="13" stroke-linecap="round"/>`
      : ''
  const sign = badge
    ? `<mask id="sign"><circle cx="45" cy="45" r="18" fill="#fff"/>${badge('black')}</mask><rect width="64" height="64" mask="url(#sign)"/>`
    : state === 'offline'
      ? `<path d="${SLASH}" stroke="black" stroke-width="6" stroke-linecap="round"/>`
      : ''
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="44" height="44">
  <mask id="plane" maskUnits="userSpaceOnUse" x="0" y="0" width="64" height="64">
    <rect width="64" height="64" fill="#fff"/>
    <path d="${mark.creases}" fill="none" stroke="black" stroke-width="2.5"/>
    ${cut}
  </mask>
  <g mask="url(#plane)"><path d="${mark.rearFold}"/><path d="${mark.keel}"/><path d="${mark.wings}"/></g>
  ${sign}
</svg>`
}

function bitmap({ size, pixels }) {
  const maskRow = Math.ceil(size / 32) * 4
  const data = Buffer.alloc(40 + size * size * 4 + maskRow * size)
  data.writeUInt32LE(40, 0)
  data.writeInt32LE(size, 4)
  data.writeInt32LE(size * 2, 8)
  data.writeUInt16LE(1, 12)
  data.writeUInt16LE(32, 14)
  data.writeUInt32LE(size * size * 4 + maskRow * size, 20)
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) {
      const from = (y * size + x) * 4
      const to = 40 + ((size - 1 - y) * size + x) * 4
      const [r, g, b, a] = pixels.slice(from, from + 4)
      data.set([b, g, r, a], to)
    }
  }
  return data
}

function ico(images) {
  const head = Buffer.alloc(6 + images.length * 16)
  head.writeUInt16LE(1, 2)
  head.writeUInt16LE(images.length, 4)
  const bitmaps = images.map(bitmap)
  let offset = head.length
  for (const [i, data] of bitmaps.entries()) {
    const at = 6 + i * 16
    head.writeUInt8(images[i].size, at)
    head.writeUInt8(images[i].size, at + 1)
    head.writeUInt16LE(1, at + 4)
    head.writeUInt16LE(32, at + 6)
    head.writeUInt32LE(data.length, at + 8)
    head.writeUInt32LE(offset, at + 12)
    offset += data.length
  }
  return Buffer.concat([head, ...bitmaps])
}

for (const dir of [icons, tray, windows]) mkdirSync(dir, { recursive: true })
writeFileSync(join(icons, 'icon.svg'), tile({ size: 0 }))

const pictures = [
  { file: join(icons, 'icon-192.png'), size: 192, svg: tile({ size: 192 }) },
  { file: join(icons, 'icon-512.png'), size: 512, svg: tile() },
  { file: join(icons, 'icon-maskable-512.png'), size: 512, svg: tile({ rounded: false, scale: 5.2 }) },
  { file: join(icons, 'apple-touch-icon.png'), size: 180, svg: tile({ size: 180, rounded: false, scale: 5.8 }) },
  ...['connected', 'working', 'paused', 'offline', 'attention'].flatMap((state) => [
    { file: join(tray, `icon-${state}.png`), size: 64, svg: trayIcon(state) },
    { file: join(tray, `template-${state}.png`), size: 44, svg: trayTemplate(state) },
  ]),
]

const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined })
try {
  const page = await browser.newPage()
  for (const { file, size, svg } of pictures) {
    await page.setViewportSize({ width: size, height: size })
    await page.setContent(`<body style="margin:0;background:transparent">${svg}</body>`)
    await page.screenshot({ path: file, omitBackground: true, clip: { x: 0, y: 0, width: size, height: size } })
  }
  const images = []
  for (const size of [64, 48, 32, 16]) {
    const pixels = await page.evaluate(
      async ({ size, svg }) => {
        const image = new Image()
        image.src = `data:image/svg+xml,${encodeURIComponent(svg)}`
        await image.decode()
        const canvas = new OffscreenCanvas(size, size)
        const context = canvas.getContext('2d')
        context.drawImage(image, 0, 0, size, size)
        return [...context.getImageData(0, 0, size, size).data]
      },
      { size, svg: tile({ size }) },
    )
    images.push({ size, pixels })
  }
  writeFileSync(join(windows, 'taskto.ico'), ico(images))
} finally {
  await browser.close()
}
