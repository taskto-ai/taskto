import { defineDoc, defineExtension, section } from '@earendil-works/pi-durable'

export const Today = defineDoc({
  kind: 'taskto.today',
  version: 1,
  scope: 'conversation',
  history: 'latest',
  fork: 'current',
  initial: () => ({ date: '' }),
  checkpointWhen: () => true,
})

const DATE = /^\d{4}-\d{2}-\d{2}$/

function dayOf(date: string): Date | undefined {
  const day = new Date(`${date}T00:00:00Z`)
  return DATE.test(date) && !Number.isNaN(day.getTime()) && day.toISOString().startsWith(date) ? day : undefined
}

export function validToday(value: unknown): value is string {
  return typeof value === 'string' && (value === '' || dayOf(value) !== undefined)
}

export function todayInstructions(date: string): string {
  const day = dayOf(date)
  if (!day) return ''
  const weekday = new Intl.DateTimeFormat('en', { weekday: 'long', timeZone: 'UTC' }).format(day)
  return `The user's last message was sent on ${weekday}, ${date}, in their time zone. Count days such as "today", "tomorrow" and "next Monday" from that date, without asking for it.`
}

export const TodaySection = defineExtension({
  name: 'taskto-today',
  sections: [
    section('today', async (input, context) => {
      const doc = await input.read.snapshot(Today, input.conversationId, context)
      return todayInstructions(doc?.date ?? '')
    }),
  ],
})
