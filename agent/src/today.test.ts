import { describe, expect, it } from 'vitest'
import { todayInstructions, validToday } from './today.js'

describe('validToday', () => {
  it.each(['', '2027-01-01', '2028-02-29'])('accepts %j', (date) => {
    expect(validToday(date)).toBe(true)
  })

  it.each(['2027-02-29', '2027-13-01', '2027-1-1', '2027-01-01T10:00', ' 2027-01-01', 'tomorrow', undefined, null, 5])(
    'refuses %j',
    (date) => {
      expect(validToday(date)).toBe(false)
    },
  )
})

describe('todayInstructions', () => {
  it('names the weekday and the date', () => {
    expect(todayInstructions('2027-01-01')).toContain('Friday, 2027-01-01')
    expect(todayInstructions('2028-02-29')).toContain('Tuesday, 2028-02-29')
  })

  it('says nothing when the day is unknown', () => {
    expect(todayInstructions('')).toBeUndefined()
  })
})
