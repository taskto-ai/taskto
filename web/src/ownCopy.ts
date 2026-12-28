export function ownCopy(text: string, from = 0, end = text.length): string {
  const middle = (from + end) >> 1
  return [text.slice(from, middle), text.slice(middle, end)].join('')
}
