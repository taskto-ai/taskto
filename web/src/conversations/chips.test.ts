import { expect, test } from 'vitest'
import { CHIP_GAP, chipView, editThroughChips, withoutChip } from './chips'

const DOC = '[Quarterly plan](/w/1/knowledge/3%3Anotes%2Fplan.md)'
const CARD = '[Fix login](/w/1/boards/3%3A4%3A9)'

test('a picked document and card become chips, and the display holds only their titles', () => {
  const view = chipView(`see ${DOC} and ${CARD} now`, 1)
  expect(view.display).toBe(`see ${CHIP_GAP}Quarterly plan and ${CHIP_GAP}Fix login now`)
  expect(view.chips.map((c) => [c.kind, c.label])).toEqual([
    ['document', 'Quarterly plan'],
    ['card', 'Fix login'],
  ])
})

test.each([
  ['another workspace', '[Plan](/w/2/knowledge/3%3Aa.md)'],
  ['an image', '![Plan](/w/1/knowledge/3%3Aa.md)'],
  ['a cited passage', '[Plan](/w/1/knowledge/3%3Aa.md?v=abc)'],
  ['a board without a card', '[Launch](/w/1/boards/3%3A4)'],
  ['a document space without a path', '[Team](/w/1/knowledge/3)'],
  ['a conversation', '[Talk](/w/1/conversations/5)'],
  ['an outside address', '[Docs](https://example.com/w/1/knowledge/3%3Aa.md)'],
  ['an agent', '@[Codex](agent:cli-codex/default)'],
  ['a broken escape', '[Plan](/w/1/knowledge/3%3Aa%E0%A4%A.md)'],
])('%s stays as the text it is', (_, text) => {
  const view = chipView(`see ${text} now`, 1)
  expect(view.chips).toEqual([])
  expect(view.display).toBe(`see ${text} now`)
})

test('with no workspace nothing is a chip', () => {
  expect(chipView(DOC, null).chips).toEqual([])
})

test('places move between the text and the display on either side of a chip', () => {
  const body = `ab ${DOC} cd`
  const view = chipView(body, 1)
  const [chip] = view.chips
  expect(chip.rawStart).toBe(3)
  expect(chip.rawEnd).toBe(3 + DOC.length)
  expect(view.toDisplay(3)).toBe(chip.start)
  expect(view.toDisplay(chip.rawEnd)).toBe(chip.end)
  expect(view.toDisplay(body.length)).toBe(view.display.length)
  expect(view.toRaw(chip.start)).toBe(3)
  expect(view.toRaw(chip.end)).toBe(chip.rawEnd)
  expect(view.toRaw(view.display.length)).toBe(body.length)
  expect(view.toDisplay(2)).toBe(2)
  expect(view.toRaw(2)).toBe(2)
})

test('a place inside a chip goes to its nearer edge, and a selection grows to hold the whole chip', () => {
  const view = chipView(`ab ${DOC} cd`, 1)
  const [chip] = view.chips
  expect(view.snap(chip.start + 1, chip.start + 1)).toEqual([chip.start, chip.start])
  expect(view.snap(chip.end - 1, chip.end - 1)).toEqual([chip.end, chip.end])
  expect(view.snap(chip.start + 2, chip.end + 1)).toEqual([chip.start, chip.end + 1])
  expect(view.snap(1, chip.start + 3)).toEqual([1, chip.end])
  expect(view.snap(1, 2)).toEqual([1, 2])
  expect(view.toRaw(chip.start + 1)).toBe(chip.rawStart)
  expect(view.toDisplay(chip.rawStart + 2)).toBe(chip.start)
})

test('typing beside a chip changes only the text and keeps the chip’s link exactly', () => {
  const body = `${DOC} end`
  const view = chipView(body, 1)
  const typed = editThroughChips(body, view, `${view.display}!`, view.display.length + 1)
  expect(typed).toEqual({ body: `${DOC} end!`, caret: body.length + 1 })
  const before = editThroughChips(body, view, `x${view.display}`, 1)
  expect(before).toEqual({ body: `x${body}`, caret: 1 })
})

test('typing the letter a chip’s title begins with, just before it, does not touch the chip', () => {
  const body = `a ${DOC}`
  const view = chipView(body, 1)
  const at = 2
  const next = `${view.display.slice(0, at)}${CHIP_GAP}${view.display.slice(at)}`
  expect(editThroughChips(body, view, next, at + 1)).toEqual({
    body: `a ${CHIP_GAP}${DOC}`,
    caret: 3,
  })
})

test('an edit that cuts into a chip takes the whole chip with it', () => {
  const body = `x ${DOC} y`
  const view = chipView(body, 1)
  const [chip] = view.chips
  const cut = view.display.slice(0, chip.start + 3) + view.display.slice(chip.start + 4)
  expect(editThroughChips(body, view, cut, chip.start + 3)).toEqual({ body: 'x  y', caret: 2 })
})

test('text put inside a chip lands beside it instead', () => {
  const body = `x ${DOC}`
  const view = chipView(body, 1)
  const [chip] = view.chips
  const at = chip.start + 2
  const next = `${view.display.slice(0, at)}Z${view.display.slice(at)}`
  expect(editThroughChips(body, view, next, at + 1)).toEqual({ body: `x Z${DOC}`, caret: 3 })
})

test('an edit the caret does not explain is still found by what changed', () => {
  const body = `a ${DOC} b`
  const view = chipView(body, 1)
  const next = view.display.replace('a ', 'abc ')
  expect(editThroughChips(body, view, next, 0).body).toBe(`abc ${DOC} b`)
})

test('removing a chip leaves the text around it and puts the caret where it was', () => {
  const body = `a ${CARD} b`
  const [chip] = chipView(body, 1).chips
  expect(withoutChip(body, chip)).toEqual({ body: 'a  b', caret: 2 })
})

test('a replaced chip keeps the whole replacement, even where it ends like the chip’s title', () => {
  const view = chipView(CARD, 1)
  const [chip] = view.chips
  const next = 'Skip login'
  expect(editThroughChips(CARD, view, next, next.length, [chip.start, chip.end])).toEqual({
    body: 'Skip login',
    caret: next.length,
  })
  expect(editThroughChips(CARD, view, next, next.length).body).not.toBe('Skip login')
})

test('a selection the edit does not match is ignored and the change is found by what changed', () => {
  const body = `a ${DOC} b`
  const view = chipView(body, 1)
  const next = view.display.replace('a ', 'abc ')
  expect(editThroughChips(body, view, next, 4, [5, 9]).body).toBe(`abc ${DOC} b`)
})
