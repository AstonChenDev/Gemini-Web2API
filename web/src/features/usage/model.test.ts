import { describe, expect, it } from 'vitest'

import { successRate } from './model'

describe('usage success rates', () => {
  it('counts capacity rejections only in the inclusive rate', () => {
    const stats = { requests: 10, succeeded: 6, canceled: 1, capacity_rejected: 2 }

    expect(successRate(stats, true)).toBeCloseTo(6 / 9)
    expect(successRate(stats)).toBeCloseTo(6 / 7)
  })

  it('has no exclusive rate when every request was rejected for capacity or cancelled', () => {
    const stats = { requests: 4, succeeded: 0, canceled: 1, capacity_rejected: 3 }

    expect(successRate(stats, true)).toBe(0)
    expect(successRate(stats)).toBeNull()
  })

  it('uses the same denominator for both rates when capacity data is absent', () => {
    const stats = { requests: 5, succeeded: 3, canceled: 1 }

    expect(successRate(stats, true)).toBe(3 / 4)
    expect(successRate(stats)).toBe(3 / 4)
  })
})
