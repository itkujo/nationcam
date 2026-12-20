import { describe, expect, it } from 'vitest'
import {
  coverage,
  fractionAt,
  fractionOf,
  hourMarks,
  minutesOf,
  nearestIndex,
} from './archiveTimeline'

/** A day of stills every `step` minutes from midnight. */
function day(step: number): Array<number> {
  return Array.from({ length: 1440 / step }, (_, i) => i * step)
}

describe('archive timeline positions', () => {
  it('maps times and pointer positions onto the day', () => {
    expect(minutesOf('14:15')).toBe(855)
    expect(fractionOf('12:00')).toBe(0.5)
    expect(fractionAt(150, 100, 200)).toBe(0.25)
    expect(fractionAt(50, 100, 200)).toBe(0)
    expect(fractionAt(999, 100, 200)).toBe(1)
    expect(fractionAt(10, 0, 0)).toBe(0)
  })

  it('finds the nearest still, ties to the earlier', () => {
    const quarter = day(15)
    expect(nearestIndex(quarter, 0)).toBe(0)
    expect(nearestIndex(quarter, 1)).toBe(95)
    // 07:07 is nearer 07:00 than 07:15.
    expect(nearestIndex(quarter, 427 / 1440)).toBe(28)
    // 07:07:30 is exactly between: the earlier one.
    expect(nearestIndex(quarter, 427.5 / 1440)).toBe(28)
    expect(nearestIndex([], 0.5)).toBe(-1)
    expect(nearestIndex([600], 0)).toBe(0)
  })

  it('reaches every still of a 1-minute day', () => {
    const minute = day(1)
    for (const i of [0, 1, 719, 1438, 1439]) {
      expect(nearestIndex(minute, i / 1440)).toBe(i)
    }
  })

  it('shows gaps where the camera was not photographed', () => {
    // 15-minute stills 06:00–09:00, then 12:00–12:30.
    const m = [
      ...Array.from({ length: 13 }, (_, i) => 360 + i * 15),
      720,
      735,
      750,
    ]
    const c = coverage(m)
    expect(c).toHaveLength(2)
    expect(c[0][0]).toBeCloseTo(360 / 1440)
    expect(c[0][1]).toBeCloseTo(540 / 1440)
    expect(c[1][0]).toBeCloseTo(720 / 1440)
    // One missed capture on a 15-minute day is not a gap…
    expect(coverage([0, 15, 45, 60])).toHaveLength(1)
    // …on a 1-minute day it is.
    expect(coverage([0, 1, 2, 5, 6])).toHaveLength(2)
  })

  it('draws a lone still wide enough to see', () => {
    const [[a, b]] = coverage([720])
    expect(b - a).toBeCloseTo(0.004)
    expect(coverage([])).toEqual([])
  })

  it('marks every hour and labels every six', () => {
    const marks = hourMarks()
    expect(marks).toHaveLength(25)
    expect(marks.filter((m) => m.label).map((m) => m.label)).toEqual([
      '12a',
      '6a',
      '12p',
      '6p',
      '12a',
    ])
  })
})
