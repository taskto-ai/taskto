// @vitest-environment jsdom

import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, test } from 'vitest'
import { Meter, meterTone } from './Meter'

afterEach(cleanup)

describe('meterTone', () => {
  test('is normal below 90%, a warning from 90% and danger when full', () => {
    expect(meterTone({ value: 89, max: 100 })).toBe('normal')
    expect(meterTone({ value: 90, max: 100 })).toBe('warning')
    expect(meterTone({ value: 99, max: 100 })).toBe('warning')
    expect(meterTone({ value: 100, max: 100 })).toBe('danger')
  })

  test('takes its own thresholds', () => {
    expect(meterTone({ value: 70, max: 100, warnAt: 0.7, dangerAt: 0.95 })).toBe('warning')
    expect(meterTone({ value: 95, max: 100, warnAt: 0.7, dangerAt: 0.95 })).toBe('danger')
  })

  test('a given tone is a floor the figure can only raise', () => {
    expect(meterTone({ value: 10, max: 100, tone: 'warning' })).toBe('warning')
    expect(meterTone({ value: 100, max: 100, tone: 'warning' })).toBe('danger')
  })

  test('a steady meter keeps its tone whatever the figure', () => {
    expect(meterTone({ value: 100, max: 100, steady: true })).toBe('normal')
    expect(meterTone({ value: 0, max: 0, steady: true })).toBe('normal')
  })

  test('an empty range is normal', () => {
    expect(meterTone({ value: 5, max: 0 })).toBe('normal')
  })
})

describe('Meter', () => {
  test('is a native progress with its value, max and label', () => {
    render(<Meter value={92} max={100} label="Disk used" />)
    const bar = screen.getByRole('progressbar', { name: 'Disk used' })
    expect(bar.tagName).toBe('PROGRESS')
    expect(bar.getAttribute('value')).toBe('92')
    expect(bar.getAttribute('max')).toBe('100')
    expect(bar.getAttribute('data-tone')).toBe('warning')
  })

  test('a download stays in the normal tone when finished', () => {
    render(<Meter steady value={1} max={1} label="Model" className="mine" />)
    const bar = screen.getByRole('progressbar', { name: 'Model' })
    expect(bar.getAttribute('data-tone')).toBe('normal')
    expect(bar.className).toBe('ui-meter mine')
  })
})
