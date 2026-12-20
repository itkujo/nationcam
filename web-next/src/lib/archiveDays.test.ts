import { describe, expect, it } from 'vitest'
import {
  NO_SELECTION,
  adjacentDay,
  archiveReducer,
  monthLabel,
  monthRange,
  monthWeeks,
  shiftMonth,
} from './archiveDays'

// Newest first, as the API lists them, with gaps (no stills on the 2nd, 4th).
const DAYS = ['2026-12-05', '2026-12-03', '2026-12-01', '2026-11-28']

describe('adjacentDay', () => {
  it('moves to the nearest day with stills, skipping days without', () => {
    expect(adjacentDay(DAYS, '2026-12-03', -1)).toBe('2026-12-01')
    expect(adjacentDay(DAYS, '2026-12-03', 1)).toBe('2026-12-05')
    expect(adjacentDay(DAYS, '2026-12-01', -1)).toBe('2026-11-28')
  })

  it('is null at either end', () => {
    expect(adjacentDay(DAYS, '2026-12-05', 1)).toBeNull()
    expect(adjacentDay(DAYS, '2026-11-28', -1)).toBeNull()
    expect(adjacentDay([], '2026-11-28', -1)).toBeNull()
  })

  it('works from a day that is not listed', () => {
    expect(adjacentDay(DAYS, '2026-12-04', -1)).toBe('2026-12-03')
    expect(adjacentDay(DAYS, '2026-12-04', 1)).toBe('2026-12-05')
  })
})

describe('archiveReducer', () => {
  it('opens the newest day when the list arrives', () => {
    expect(archiveReducer(NO_SELECTION, { type: 'days', days: DAYS })).toEqual({
      day: '2026-12-05',
      time: null,
    })
    expect(archiveReducer(NO_SELECTION, { type: 'days', days: [] })).toEqual(
      NO_SELECTION,
    )
  })

  it('keeps an open day that is still listed', () => {
    const s = { day: '2026-12-01', time: '10:00' }
    expect(archiveReducer(s, { type: 'days', days: DAYS })).toBe(s)
  })

  it('steps a day and opens it at its last still; stays put at the ends', () => {
    const s = { day: '2026-12-03', time: '10:00' }
    expect(
      archiveReducer(s, { type: 'step', days: DAYS, direction: -1 }),
    ).toEqual({ day: '2026-12-01', time: null })
    const newest = { day: '2026-12-05', time: '10:00' }
    expect(
      archiveReducer(newest, { type: 'step', days: DAYS, direction: 1 }),
    ).toBe(newest)
  })

  it('records the selected time and opens a picked day', () => {
    const s = archiveReducer(
      { day: '2026-12-03', time: null },
      { type: 'time', time: '13:45' },
    )
    expect(s).toEqual({ day: '2026-12-03', time: '13:45' })
    expect(archiveReducer(s, { type: 'open', day: '2026-12-03' })).toBe(s)
    expect(archiveReducer(s, { type: 'open', day: '2026-11-28' })).toEqual({
      day: '2026-11-28',
      time: null,
    })
  })
})

describe('calendar', () => {
  it('lays a month out in Sunday-first weeks', () => {
    // December 2026 starts on a Tuesday and has 31 days.
    const weeks = monthWeeks('2026-12')
    expect(weeks[0]).toEqual([
      null,
      null,
      '2026-12-01',
      '2026-12-02',
      '2026-12-03',
      '2026-12-04',
      '2026-12-05',
    ])
    expect(weeks.at(-1)).toEqual([
      '2026-12-27',
      '2026-12-28',
      '2026-12-29',
      '2026-12-30',
      '2026-12-31',
      null,
      null,
    ])
    expect(weeks.every((w) => w.length === 7)).toBe(true)
    // February in a leap year.
    expect(monthWeeks('2028-02').flat().filter(Boolean)).toHaveLength(29)
  })

  it('moves between months across years', () => {
    expect(shiftMonth('2026-12', 1)).toBe('2027-01')
    expect(shiftMonth('2027-01', -1)).toBe('2026-12')
    expect(shiftMonth('2026-03', -14)).toBe('2025-01')
    expect(monthLabel('2026-12')).toBe('December 2026')
  })

  it('bounds the months to those with stills', () => {
    expect(monthRange(DAYS)).toEqual({ first: '2026-11', last: '2026-12' })
    expect(monthRange([])).toBeNull()
  })
})
