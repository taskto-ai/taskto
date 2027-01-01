import { expect, test } from 'vitest'

test('the maskable app icon keeps the whole mark inside the safe circle', async () => {
  const icon = new Image()
  icon.src = '/icons/icon-maskable-512.png'
  await icon.decode()
  expect([icon.naturalWidth, icon.naturalHeight]).toEqual([512, 512])

  const size = icon.naturalWidth
  const context = new OffscreenCanvas(size, size).getContext('2d')
  if (!context) throw new Error('No canvas context')
  context.drawImage(icon, 0, 0)
  const pixels = new Uint32Array(context.getImageData(0, 0, size, size).data.buffer)
  const background = pixels[0]
  let radius = 0
  for (let i = 0; i < pixels.length; i++) {
    if (pixels[i] === background) continue
    const x = (i % size) + 0.5 - size / 2
    const y = Math.floor(i / size) + 0.5 - size / 2
    radius = Math.max(radius, Math.hypot(x, y))
  }
  expect(radius).toBeGreaterThan(0)
  expect(radius).toBeLessThanOrEqual(size * 0.4)
})
