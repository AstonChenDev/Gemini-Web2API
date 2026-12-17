import { describe, expect, it } from 'vitest'

import { generationDraft, invalidLimit, limitRow } from '@/features/settings/generationLimits'

describe('generation limits', () => {
  const model = 'gemini-4-neon'
  const original = {
    [model]: {
      first_event_timeout: 60,
      first_text_timeout: 180,
      stream_idle_timeout: 120,
      max_account_switches: 0,
      max_regenerations: 0,
    },
  }

  it('preserves explicit zero, inheritance and reverted drafts', () => {
    const row = limitRow(model, original[model])
    expect(generationDraft(original, [row]).dirty).toBe(false)
    expect(row.max_regenerations).toBe('0')
    const next = generationDraft(original, [
      { ...row, first_event_timeout: '0', max_account_switches: '' },
      limitRow('gemini-4-carbon', { max_regenerations: 1 }),
    ])
    expect(next.invalid).toBe(false)
    expect(next.dirty).toBe(true)
    expect(next.limits[model]?.first_event_timeout).toBe(0)
    expect(next.limits[model]).not.toHaveProperty('max_account_switches')
    expect(next.limits['gemini-4-carbon']).toEqual({ max_regenerations: 1 })
    expect(generationDraft(original, []).limits).toEqual({})
    expect(generationDraft(original, []).dirty).toBe(true)
  })

  it('rejects incomplete, duplicate, malformed and overflowing values', () => {
    for (const id of ['', 'a b', 'models/name', 'NEON']) {
      expect(generationDraft({}, [limitRow(id)]).invalid).toBe(true)
    }
    expect(generationDraft({}, [limitRow(model), limitRow(model)]).issues[1]).toBe('duplicate')
    for (const value of ['-1', '1.5', '1e2', ' ', 'Infinity', '9223372037']) {
      expect(invalidLimit('first_event_timeout', value)).toBe(true)
    }
    expect(invalidLimit('stream_idle_timeout', '9223372036')).toBe(false)
    expect(invalidLimit('max_regenerations', '9007199254740992')).toBe(true)
    expect(generationDraft({}, [{ ...limitRow(model), first_text_timeout: '-1' }]).invalid).toBe(
      true,
    )
  })
})
