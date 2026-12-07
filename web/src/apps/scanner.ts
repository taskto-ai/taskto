export type Detected = { rawValue: string; format?: string }

export type Detector = {
  detect(source: ImageBitmapSource, signal?: AbortSignal): Promise<Detected[]>
}

export type Scanner = { detector: Detector; native: boolean }

type DetectorConstructor = {
  new (options?: { formats?: string[] }): Detector
  getSupportedFormats?: () => Promise<string[]>
}

export function canUseCamera(): boolean {
  return (
    typeof navigator !== 'undefined' &&
    typeof navigator.mediaDevices?.getUserMedia === 'function' &&
    (typeof window === 'undefined' || window.isSecureContext !== false)
  )
}

export const NATIVE_STALL_MS = 4000

async function bundledDetector(formats: string[]): Promise<Detector> {
  const { BarcodeDetector } = await import('./zxing')
  const options = (formats.length > 0 ? { formats } : undefined) as ConstructorParameters<typeof BarcodeDetector>[0]
  return new BarcodeDetector(options) as Detector
}

export const BUNDLED_FAILURES = 3

export class DetectorGaveUp extends Error {
  constructor(readonly cause: unknown) {
    super(cause instanceof Error ? cause.message : String(cause))
  }
}

function withBundledFallback(primary: Detector, formats: string[]): Detector {
  let bundled: Promise<Detector> | undefined
  let switched = false
  let firstFrame: number | undefined
  let bundledFailures = 0
  const load = () => {
    bundled ??= bundledDetector(formats).catch((e) => {
      bundled = undefined
      throw e
    })
    return bundled
  }
  const runBundled = async (fallback: Detector, source: ImageBitmapSource, signal?: AbortSignal) => {
    if (signal?.aborted) return []
    try {
      const found = await fallback.detect(source, signal)
      bundledFailures = 0
      return found
    } catch (e) {
      bundledFailures++
      if (bundledFailures >= BUNDLED_FAILURES) throw new DetectorGaveUp(e)
      throw e
    }
  }
  return {
    async detect(source, signal) {
      if (switched) return runBundled(await load(), source, signal)
      firstFrame ??= Date.now()
      let found: Detected[]
      try {
        found = await primary.detect(source)
      } catch (e) {
        let fallback: Detector
        try {
          fallback = await load()
        } catch {
          throw e
        }
        switched = true
        return runBundled(fallback, source, signal)
      }
      if (found.some((d) => d.rawValue) || Date.now() - firstFrame < NATIVE_STALL_MS || signal?.aborted) return found
      try {
        return await runBundled(await load(), source, signal)
      } catch {
        return found
      }
    },
  }
}

export async function createDetector(formats: string[] = []): Promise<Scanner> {
  const native = (globalThis as { BarcodeDetector?: DetectorConstructor }).BarcodeDetector
  if (native) {
    try {
      const supported = (await native.getSupportedFormats?.()) ?? []
      const usable = formats.length === 0 ? supported : formats.filter((f) => supported.includes(f))
      if (formats.length === 0 || usable.length === formats.length) {
        const own = new native(usable.length > 0 ? { formats: usable } : undefined)
        return { detector: withBundledFallback(own, formats), native: true }
      }
    } catch {}
  }
  return { detector: await bundledDetector(formats), native: false }
}

export const START_FAILURES = 3

export class DecoderError extends Error {
  constructor(readonly cause: unknown) {
    super(cause instanceof Error ? cause.message : String(cause))
  }
}

function isFatal(e: unknown): boolean {
  return (
    e instanceof DetectorGaveUp ||
    (e instanceof DOMException && (e.name === 'NotSupportedError' || e.name === 'SecurityError'))
  )
}

export type ScanSession = { result: Promise<Detected | null>; stop: () => void }

export function scan(video: HTMLVideoElement, detector: Detector, every = 200): ScanSession {
  const aborter = new AbortController()
  let stopped = false
  let timer: ReturnType<typeof setTimeout> | undefined
  let finish: (d: Detected | null) => void = () => {}
  let fail: (e: unknown) => void = () => {}
  const result = new Promise<Detected | null>((resolve, reject) => {
    finish = resolve
    fail = reject
  })
  let worked = false
  let failures = 0
  const tick = async () => {
    if (stopped) return
    try {
      if (video.readyState >= 2) {
        const found = await detector.detect(video, aborter.signal)
        worked = true
        failures = 0
        const first = found.find((d) => d.rawValue)
        if (first && !stopped) {
          stopped = true
          finish(first)
          return
        }
      }
    } catch (e) {
      failures++
      if (!stopped && (isFatal(e) || (!worked && failures >= START_FAILURES))) {
        stopped = true
        fail(new DecoderError(e))
        return
      }
    }
    if (!stopped) timer = setTimeout(tick, every)
  }
  timer = setTimeout(tick, 0)
  return {
    result,
    stop: () => {
      aborter.abort()
      if (!stopped) {
        stopped = true
        finish(null)
      }
      if (timer) clearTimeout(timer)
    },
  }
}
