import { type DrawableSvg, drawableSvg, MAX_SVG_BYTES, type SvgSource } from './drawableSvg'

export interface DrawSvgOptions {
  signal: AbortSignal
  still?: boolean
  maxBytes?: number
}

const waiting = new Set<() => void>()
let running = false

const pause = () => new Promise<void>((resolve) => setTimeout(resolve))

async function run() {
  if (running) return
  running = true
  while (waiting.size > 0) {
    await pause()
    const [next] = waiting
    if (next) {
      waiting.delete(next)
      next()
    }
  }
  running = false
}

export function drawSvg(
  source: SvgSource,
  { signal, still = false, maxBytes = MAX_SVG_BYTES }: DrawSvgOptions,
): Promise<DrawableSvg | null> {
  return new Promise((resolve, reject) => {
    if (signal.aborted) return reject(signal.reason)
    const drop = () => {
      waiting.delete(draw)
      reject(signal.reason)
    }
    const draw = () => {
      signal.removeEventListener('abort', drop)
      resolve(drawableSvg(source, maxBytes, still))
    }
    signal.addEventListener('abort', drop, { once: true })
    waiting.add(draw)
    void run()
  })
}
