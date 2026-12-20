/* ════════════════════════════════════════════════
   The member archive's timeline (DAN-589): one day,
   midnight to midnight on the archive's clock, with
   a handle on the selected still. Positions are
   fractions of the day (0 = 00:00, 1 = 24:00). Pure,
   unit-tested; `ArchiveTimeline.tsx` draws it.
   ════════════════════════════════════════════════ */

export const DAY_MINUTES = 24 * 60

/** "14:15" → 855 (minutes since midnight). */
export function minutesOf(time: string): number {
  const [h, m] = time.split(':').map(Number)
  return h * 60 + m
}

/** Where a time sits on the day, 0..1. */
export function fractionOf(time: string): number {
  return minutesOf(time) / DAY_MINUTES
}

/** A pointer at `x` over a track starting at `left` and `width` wide → 0..1. */
export function fractionAt(x: number, left: number, width: number): number {
  if (width <= 0) return 0
  return Math.min(1, Math.max(0, (x - left) / width))
}

/**
 * The index of the still nearest a position on the day. `minutes` is each
 * still's time in minutes, ascending (the order the archive lists them).
 * Binary search: a 1,440-still day is dragged across on every pointer move.
 * Ties go to the earlier still. -1 with no stills.
 */
export function nearestIndex(
  minutes: ReadonlyArray<number>,
  fraction: number,
): number {
  if (minutes.length === 0) return -1
  const target = fraction * DAY_MINUTES
  let lo = 0
  let hi = minutes.length - 1
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (minutes[mid] < target) lo = mid + 1
    else hi = mid
  }
  if (lo > 0 && target - minutes[lo - 1] <= minutes[lo] - target) return lo - 1
  return lo
}

/**
 * The stretches of the day that have stills, as [from, to] fractions, so the
 * track shows where the camera was not photographed. Two stills further
 * apart than `maxGap` minutes start a new stretch; `maxGap` is twice the
 * day's usual spacing (its median gap), at least 2 minutes, so one missed
 * capture is a visible gap on a 1-minute day and not on a 15-minute one. A
 * stretch is drawn at least `minWidth` wide.
 */
export function coverage(
  minutes: ReadonlyArray<number>,
  minWidth = 0.004,
): Array<[number, number]> {
  if (minutes.length === 0) return []
  const gaps: Array<number> = []
  for (let i = 1; i < minutes.length; i++)
    gaps.push(minutes[i] - minutes[i - 1])
  const sorted = [...gaps].sort((a, b) => a - b)
  const median = sorted.length > 0 ? sorted[sorted.length >> 1] : 15
  const maxGap = Math.max(2, median * 2)

  const out: Array<[number, number]> = []
  let from = minutes[0]
  let to = minutes[0]
  const close = () => {
    let a = from / DAY_MINUTES
    let b = to / DAY_MINUTES
    if (b - a < minWidth) {
      const mid = (a + b) / 2
      a = Math.max(0, mid - minWidth / 2)
      b = Math.min(1, mid + minWidth / 2)
    }
    out.push([a, b])
  }
  for (let i = 1; i < minutes.length; i++) {
    if (minutes[i] - to > maxGap) {
      close()
      from = minutes[i]
    }
    to = minutes[i]
  }
  close()
  return out
}

/** Hour marks on the track: every hour a tick, every six a label. */
export function hourMarks(): Array<{
  fraction: number
  label: string | null
}> {
  const out: Array<{ fraction: number; label: string | null }> = []
  for (let h = 0; h <= 24; h++) {
    let label: string | null = null
    if (h % 6 === 0) {
      const hour12 = h % 12 === 0 ? 12 : h % 12
      label = `${hour12}${h % 24 < 12 ? 'a' : 'p'}`
    }
    out.push({ fraction: h / 24, label })
  }
  return out
}
