// @vitest-environment jsdom

import { renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { setPreferences, useFormat } from '../i18n'
import { decimalMoney } from './money'

afterEach(async () => {
  await setPreferences({ user: null })
})

describe('decimalMoney', () => {
  it('keeps every digit of a decimal text, with the language’s separators', async () => {
    const big = '8999999999996000075.000000525'
    const en = renderHook(() => useFormat())
    expect(decimalMoney(en.result.current, big, 'USD')).toBe('$8,999,999,999,996,000,075.000000525')
    await setPreferences({ user: 'pt-BR' })
    const pt = renderHook(() => useFormat())
    expect(decimalMoney(pt.result.current, big, 'USD')).toMatch(/8\.999\.999\.999\.996\.000\.075,000000525/)
  })

  it('keeps leading zeros of the fraction, no fraction and a sign', () => {
    const { result } = renderHook(() => useFormat())
    expect(decimalMoney(result.current, '0.000001', 'USD')).toBe('$0.000001')
    expect(decimalMoney(result.current, '12', 'USD')).toBe('$12')
    expect(decimalMoney(result.current, '12.50', 'USD')).toBe('$12.50')
    expect(decimalMoney(result.current, '-3.2', 'USD')).toBe('-$3.2')
  })

  it('shows what it can’t read as it is, never as a rounded number', () => {
    const { result } = renderHook(() => useFormat())
    expect(decimalMoney(result.current, '1e3', 'USD')).toBe('1e3 USD')
    expect(decimalMoney(result.current, '', 'USD')).toBe(' USD')
  })
})
