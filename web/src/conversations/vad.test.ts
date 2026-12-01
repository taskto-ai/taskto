import { describe, expect, it } from 'vitest'
import { VoiceActivity } from './vad'

const frame = (value: number, samples = 100) => new Float32Array(samples).fill(value)

describe('voice activity', () => {
  it('waits for speech, then stops after sustained silence', () => {
    const vad = new VoiceActivity()
    for (let i = 0; i < 20; i++) expect(vad.push(frame(0), 1000)).toBeUndefined()
    expect(vad.push(frame(0.1), 1000)).toBeUndefined()
    for (let i = 0; i < 11; i++) expect(vad.push(frame(0), 1000)).toBeUndefined()
    expect(vad.push(frame(0), 1000)).toBe('silence')
    expect(vad.push(frame(0.1), 1000)).toBe('silence')
  })

  it('resets the silence interval when speech resumes', () => {
    const vad = new VoiceActivity()
    vad.push(frame(0.1), 1000)
    for (let i = 0; i < 10; i++) vad.push(frame(0), 1000)
    vad.push(frame(0.1), 1000)
    for (let i = 0; i < 11; i++) expect(vad.push(frame(0), 1000)).toBeUndefined()
    expect(vad.push(frame(0), 1000)).toBe('silence')
  })

  it('stops at the maximum even when no speech is heard', () => {
    const vad = new VoiceActivity()
    expect(vad.push(frame(0, 119000), 1000)).toBeUndefined()
    expect(vad.push(frame(0, 1000), 1000)).toBe('limit')
  })
})
