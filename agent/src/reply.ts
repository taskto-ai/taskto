import { defineExtension, section } from '@earendil-works/pi-durable'

const REPLY_INSTRUCTIONS = 'Put a drawing in the reply itself, as SVG in an `svg` code fence.'

export const ReplySection = defineExtension({
  name: 'taskto-reply',
  sections: [section('reply', () => REPLY_INSTRUCTIONS)],
})
