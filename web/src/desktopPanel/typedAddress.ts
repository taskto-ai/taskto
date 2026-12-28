const SHOWN = /^(?:http:\/\/)?(localhost|127\.0\.0\.1|\[::1\]):(\d+)(?:\/(?:v1\/?)?)?$/i

export function typedAddress(typed: string) {
  const text = typed.trim()
  const shown = SHOWN.exec(text)
  if (!shown) return text
  const host = shown[1].toLowerCase()
  return `${host === 'localhost' ? '127.0.0.1' : host}:${shown[2]}`
}
