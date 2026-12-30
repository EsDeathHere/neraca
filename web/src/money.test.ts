import { describe, expect, it } from 'vitest'
import { formatMoney, parseMoney } from './money'

describe('money', () => {
  it('formats by currency exponent', () => {
    expect(formatMoney(1250000, 'IDR')).toBe('1,250,000')
    expect(formatMoney(125050, 'USD')).toBe('1,250.50')
  })
  it('parses user input to minor units', () => {
    expect(parseMoney('1,250,000', 'IDR')).toBe(1250000)
    expect(parseMoney('1250.5', 'USD')).toBe(125050)
    expect(parseMoney('12.345', 'USD')).toBeNull()
    expect(parseMoney('10.5', 'IDR')).toBeNull()
    expect(parseMoney('0', 'IDR')).toBeNull()
    expect(parseMoney('-5', 'IDR')).toBeNull()
  })
})
