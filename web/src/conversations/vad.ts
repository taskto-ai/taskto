export type VoiceEnd = 'silence' | 'limit'

export class VoiceActivity {
  private elapsed = 0
  private silence = 0
  private heard = false
  private ended: VoiceEnd | undefined

  constructor(
    private readonly threshold = 0.02,
    private readonly silenceSeconds = 1.2,
    private readonly maxSeconds = 120,
  ) {}

  push(frame: Float32Array, sampleRate: number): VoiceEnd | undefined {
    if (this.ended || frame.length === 0 || sampleRate <= 0) return this.ended
    const duration = frame.length / sampleRate
    this.elapsed += duration
    let energy = 0
    for (const sample of frame) energy += sample * sample
    if (Math.sqrt(energy / frame.length) >= this.threshold) {
      this.heard = true
      this.silence = 0
    } else if (this.heard) {
      this.silence += duration
    }
    if (this.elapsed >= this.maxSeconds) this.ended = 'limit'
    else if (this.heard && this.silence >= this.silenceSeconds) this.ended = 'silence'
    return this.ended
  }
}
