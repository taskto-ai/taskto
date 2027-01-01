import { defineExtension, section } from '@earendil-works/pi-durable'

const REPLY_INSTRUCTIONS =
  'When a drawing explains something better than words, put it in the reply itself, as SVG in an `svg` code fence; most replies need none. When numbers are clearer seen than read, put them there too, as JSON in a `taskto-view` code fence, one view in each: {"type":"chart","title":"Sales","variant":"bar","unit":"€","x":["2026-01","2026-02"],"series":[{"name":"Store","values":[12,9.5]}]}. A chart is a line, bar or area. {"type":"table"} takes title, columns and rows of text, numbers or null; {"type":"stats"} takes title and items of label, value and unit. Only literal values and these fields work. Numbers are formatted for the person, so write a year or a code as text.'

export const ReplySection = defineExtension({
  name: 'taskto-reply',
  sections: [section('reply', () => REPLY_INSTRUCTIONS)],
})
