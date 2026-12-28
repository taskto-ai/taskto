export const MAX_FRAMES = 1000
export const MAX_ANIMATION_PIXELS = 100_000_000

export function drawableFrames(width: number, height: number, frames: number): boolean {
  return frames === 1 || (frames > 1 && width * height * frames <= MAX_ANIMATION_PIXELS)
}
