import { CalendarDays, ChevronLeft, ChevronRight } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import {
  monthLabel,
  monthOf,
  monthRange,
  monthWeeks,
  shiftMonth,
} from '@/lib/archiveDays'

const WEEKDAYS = ['Su', 'Mo', 'Tu', 'We', 'Th', 'Fr', 'Sa']

/** The panel's width in px (`w-[17.5rem]`). */
const PANEL_WIDTH = 280

/** "2026-09-26" → "Saturday, September 26, 2026". */
function longDay(day: string): string {
  return new Date(`${day}T00:00:00Z`).toLocaleDateString('en-US', {
    weekday: 'long',
    month: 'long',
    day: 'numeric',
    year: 'numeric',
    timeZone: 'UTC',
  })
}

/**
 * The member archive's date picker (DAN-589): a button naming the open day
 * that opens a month calendar. Days with stills are marked and can be
 * picked; every other day is shown but cannot be. Months outside the first
 * and last month with stills cannot be reached. Escape or a click outside
 * closes it and gives focus back to the button.
 */
export default function ArchiveCalendar({
  days,
  day,
  label,
  onPick,
}: {
  /** Days with stills, any order. */
  days: ReadonlyArray<string>
  /** The open day. */
  day: string
  /** The open day as shown on the button, e.g. "Sat, Sep 26". */
  label: string
  onPick: (day: string) => void
}) {
  const [open, setOpen] = useState(false)
  // Which edge of the button the panel lines up with: the left one unless
  // that would run it off the right of the screen.
  const [alignRight, setAlignRight] = useState(false)
  const [month, setMonth] = useState(monthOf(day))
  const has = useMemo(() => new Set(days), [days])
  const range = useMemo(() => monthRange(days), [days])
  const rootRef = useRef<HTMLDivElement>(null)
  const buttonRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  // Opening shows the open day's month and puts focus on that day.
  useEffect(() => {
    if (!open) return
    panelRef.current
      ?.querySelector<HTMLElement>('[aria-current="date"], [data-has]')
      ?.focus()
  }, [open])

  useEffect(() => {
    if (!open) return
    const onDown = (event: PointerEvent) => {
      if (!rootRef.current?.contains(event.target as Node)) setOpen(false)
    }
    document.addEventListener('pointerdown', onDown)
    return () => document.removeEventListener('pointerdown', onDown)
  }, [open])

  function close() {
    setOpen(false)
    buttonRef.current?.focus()
  }

  function toggle() {
    if (!open) {
      setMonth(monthOf(day))
      const box = buttonRef.current?.getBoundingClientRect()
      setAlignRight(
        box != null && box.left + PANEL_WIDTH > window.innerWidth - 8,
      )
    }
    setOpen((o) => !o)
  }

  function pick(d: string) {
    setOpen(false)
    buttonRef.current?.focus()
    onPick(d)
  }

  const canBack = range != null && month > range.first
  const canForward = range != null && month < range.last

  return (
    <div ref={rootRef} className="relative">
      <button
        ref={buttonRef}
        type="button"
        onClick={toggle}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label={`Pick a day; showing ${longDay(day)}`}
        className="inline-flex h-9 items-center gap-2 rounded-[2px] border border-border bg-surface0 px-3 text-sm font-medium text-text transition-colors hover:bg-surface1"
      >
        <CalendarDays size={15} aria-hidden="true" />
        <span className="num whitespace-nowrap">{label}</span>
      </button>

      {open && (
        <div
          ref={panelRef}
          role="dialog"
          aria-label="Pick a day with photos"
          onKeyDown={(e) => {
            if (e.key === 'Escape') {
              e.preventDefault()
              e.stopPropagation()
              close()
            }
          }}
          className={`absolute top-full z-30 ${alignRight ? 'right-0' : 'left-0'} mt-2 w-[17.5rem] max-w-[calc(100vw-2rem)] rounded-[2px] border border-border bg-mantle p-3 shadow-lg`}
        >
          <div className="mb-2 flex items-center justify-between">
            <button
              type="button"
              onClick={() => setMonth((m) => shiftMonth(m, -1))}
              disabled={!canBack}
              aria-label="Previous month"
              className="flex h-8 w-8 items-center justify-center rounded-[2px] text-text transition-colors hover:bg-surface1 disabled:opacity-30 disabled:hover:bg-transparent"
            >
              <ChevronLeft size={16} />
            </button>
            <span
              className="text-sm font-semibold text-text"
              aria-live="polite"
            >
              {monthLabel(month)}
            </span>
            <button
              type="button"
              onClick={() => setMonth((m) => shiftMonth(m, 1))}
              disabled={!canForward}
              aria-label="Next month"
              className="flex h-8 w-8 items-center justify-center rounded-[2px] text-text transition-colors hover:bg-surface1 disabled:opacity-30 disabled:hover:bg-transparent"
            >
              <ChevronRight size={16} />
            </button>
          </div>
          <table className="w-full table-fixed border-collapse text-center">
            <thead>
              <tr>
                {WEEKDAYS.map((w) => (
                  <th
                    key={w}
                    scope="col"
                    className="pb-1 text-[11px] font-medium text-subtext1"
                  >
                    {w}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {monthWeeks(month).map((week, wi) => (
                <tr key={wi}>
                  {week.map((d, di) => (
                    <td key={d ?? `blank-${di}`} className="p-0.5">
                      {d == null ? null : has.has(d) ? (
                        <button
                          type="button"
                          data-has=""
                          onClick={() => pick(d)}
                          aria-current={d === day ? 'date' : undefined}
                          aria-label={`${longDay(d)}, has photos`}
                          className={`num relative flex h-9 w-full items-center justify-center rounded-[2px] text-sm font-semibold transition-colors ${
                            d === day
                              ? 'bg-accent text-on-accent'
                              : 'text-text hover:bg-surface1'
                          }`}
                        >
                          {Number(d.slice(8))}
                          {d !== day && (
                            <span
                              aria-hidden="true"
                              className="absolute bottom-1 h-1 w-1 rounded-full bg-accent"
                            />
                          )}
                        </button>
                      ) : (
                        <span
                          aria-label={`${longDay(d)}, no photos`}
                          className="num flex h-9 items-center justify-center text-sm text-overlay1"
                        >
                          {Number(d.slice(8))}
                        </span>
                      )}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
          <p className="mt-2 mb-0 flex items-center gap-1.5 text-[11px] text-subtext1">
            <span
              aria-hidden="true"
              className="inline-block h-1 w-1 rounded-full bg-accent"
            />
            Days with photos
          </p>
        </div>
      )}
    </div>
  )
}
