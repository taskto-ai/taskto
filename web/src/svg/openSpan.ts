const WORDS = /[^ \t\n`*_~[\]\\<](?:[^\n`*_~[\]\\<]*[^ \t\n`*_~[\]\\<])?/.source
const MARKED = ['**', '__', '~~', '*', '_'].map(
  (mark) => mark.replace(/\*/g, '\\*') + WORDS + mark.replace(/\*/g, '\\*'),
)
const CLOSED = new RegExp(`(^|[ \\t\\n(])(?:\`[^\`\\n]+\`|${MARKED.join('|')})([ \\t\\n.,:;!?)]|$)`, 'g')
const UNDECIDED = /[`*_[\]\\<]|~~/

export function mayLeaveSpanOpen(text: string): boolean {
  return UNDECIDED.test(text.replace(CLOSED, '$1$2').replace(CLOSED, '$1$2'))
}
