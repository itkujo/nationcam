/* ════════════════════════════════════════════════
   Which day of the member archive is open, and how
   to move between days (DAN-589): the day buttons,
   the calendar and the day keys all go through
   `archiveReducer`, the one place the day/time
   selection lives (the same-time lock and compare
   views extend it). Days are "YYYY-MM-DD" on the
   archive's clock, as `fetchPrivateFrameDays` gives
   them. Pure, unit-tested.
   ════════════════════════════════════════════════ */

/** -1 = an earlier day, +1 = a later one. */
export type DayDirection = -1 | 1

/**
 * The nearest day with stills before (-1) or after (+1) `current`, or null
 * at that end. `days` is the archive's day list in any order. `current` need
 * not be in it.
 */
export function adjacentDay(
  days: ReadonlyArray<string>,
  current: string,
  direction: DayDirection,
): string | null {
  let best: string | null = null
  for (const day of days) {
    if (direction < 0 ? day >= current : day <= current) continue
    if (best === null || (direction < 0 ? day > best : day < best)) {
      best = day
    }
  }
  return best
}

/* ──── The selection ──── */

export interface ArchiveSelection {
  /** The open day, null while the day list is loading or empty. */
  day: string | null
  /** "HH:MM" of the selected still on that day; null = the day's last still. */
  time: string | null
}

export type ArchiveAction =
  /** The day list arrived: open the newest day (or keep one still listed). */
  | { type: 'days'; days: ReadonlyArray<string> }
  /** Open a day (the calendar, or a step). Opens at its last still. */
  | { type: 'open'; day: string }
  /** Step to the nearest day with stills; nothing at either end. */
  | { type: 'step'; days: ReadonlyArray<string>; direction: DayDirection }
  /** The viewer moved to another still of the open day. */
  | { type: 'time'; time: string }

export const NO_SELECTION: ArchiveSelection = { day: null, time: null }

export function archiveReducer(
  state: ArchiveSelection,
  action: ArchiveAction,
): ArchiveSelection {
  switch (action.type) {
    case 'days': {
      if (state.day && action.days.includes(state.day)) return state
      const newest = [...action.days].sort().at(-1) ?? null
      return { day: newest, time: null }
    }
    case 'open':
      return action.day === state.day ? state : { day: action.day, time: null }
    case 'step': {
      if (!state.day) return state
      const day = adjacentDay(action.days, state.day, action.direction)
      return day ? { day, time: null } : state
    }
    case 'time':
      return action.time === state.time
        ? state
        : { ...state, time: action.time }
  }
}

/* ──── The calendar ──── */

/** "2026-09" of a day. */
export function monthOf(day: string): string {
  return day.slice(0, 7)
}

/** "2026-09" moved by `delta` months. */
export function shiftMonth(month: string, delta: number): string {
  const [y, m] = month.split('-').map(Number)
  const index = y * 12 + (m - 1) + delta
  const year = Math.floor(index / 12)
  return `${year}-${String((index % 12) + 1).padStart(2, '0')}`
}

/** "2026-09" → "September 2026". */
export function monthLabel(month: string): string {
  return new Date(`${month}-01T00:00:00Z`).toLocaleDateString('en-US', {
    month: 'long',
    year: 'numeric',
    timeZone: 'UTC',
  })
}

/**
 * A month as calendar weeks, Sunday first: each cell is a "YYYY-MM-DD" day
 * of the month or null for the blanks before the 1st and after the last day.
 */
export function monthWeeks(month: string): Array<Array<string | null>> {
  const [y, m] = month.split('-').map(Number)
  const first = new Date(Date.UTC(y, m - 1, 1)).getUTCDay()
  const length = new Date(Date.UTC(y, m, 0)).getUTCDate()
  const cells: Array<string | null> = Array.from({ length: first }, () => null)
  for (let d = 1; d <= length; d++) {
    cells.push(`${month}-${String(d).padStart(2, '0')}`)
  }
  while (cells.length % 7 !== 0) cells.push(null)
  const weeks: Array<Array<string | null>> = []
  for (let i = 0; i < cells.length; i += 7) weeks.push(cells.slice(i, i + 7))
  return weeks
}

/** The first and last month that hold a day with stills; null with none. */
export function monthRange(
  days: ReadonlyArray<string>,
): { first: string; last: string } | null {
  if (days.length === 0) return null
  let first = days[0]
  let last = days[0]
  for (const d of days) {
    if (d < first) first = d
    if (d > last) last = d
  }
  return { first: monthOf(first), last: monthOf(last) }
}
