import { APPS_CATALOG_ID } from './catalog'

export const calendarItems = [
  { id: 1, _revision: 4, title: 'Pay rent', due_date: '2026-02-15', due_time: '09:30' },
  { id: 2, _revision: 1, title: 'Fix the shelf', due_date: '2026-02-15', due_time: '15:00' },
  { id: 3, _revision: 2, title: 'Call the bank', due_date: '2026-02-15' },
  { id: 4, _revision: 3, title: 'Also early', due_date: '2026-02-15', due_time: '09:30' },
  { id: 5, _revision: 1, title: 'March visit', due_date: '2026-03-02', due_time: '11:00' },
  { id: 6, _revision: 1, title: 'No day' },
]

export function calendarSurface(items: unknown[] = calendarItems, calendar: Record<string, unknown> = {}) {
  return [
    { version: 'v0.9', createSurface: { surfaceId: 'app-1', catalogId: APPS_CATALOG_ID } },
    {
      version: 'v0.9',
      updateComponents: {
        surfaceId: 'app-1',
        components: [
          {
            id: 'root',
            component: 'Calendar',
            items: { path: '/items' },
            label: 'Tasks',
            date: 'due_date',
            time: 'due_time',
            title: 'title',
            open: 'open_task',
            ...calendar,
          },
        ],
      },
    },
    { version: 'v0.9', updateDataModel: { surfaceId: 'app-1', path: '/', value: { items, draft: {} } } },
  ]
}
