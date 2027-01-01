const QUIET_DB = -52
const LOUD_DB = -12
const PARTS = 2

export function loudness(samples: Float32Array): number {
  if (samples.length === 0) return 0
  let energy = 0
  for (const s of samples) energy += s * s
  const db = 10 * Math.log10(energy / samples.length)
  return Math.max(0, Math.min(1, (db - QUIET_DB) / (LOUD_DB - QUIET_DB)))
}

export class VoiceLevel {
  private readonly listeners = new Set<(levels: number[]) => void>()

  readonly push = (frame: Float32Array) => {
    if (this.listeners.size === 0) return
    const size = Math.ceil(frame.length / PARTS)
    const levels: number[] = []
    for (let at = 0; at < frame.length; at += size) levels.push(loudness(frame.subarray(at, at + size)))
    for (const listener of this.listeners) listener(levels)
  }

  readonly subscribe = (listener: (levels: number[]) => void) => {
    this.listeners.add(listener)
    return () => {
      this.listeners.delete(listener)
    }
  }
}
