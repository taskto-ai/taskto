export function marksIn(source: string): number {
  let marks = 0
  for (let at = 0; at < source.length; at++) {
    const char = source[at]
    if (char === '<' || char === '=') marks++
  }
  return marks
}
