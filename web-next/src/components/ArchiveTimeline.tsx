import { useMemo, useRef } from 'react'
import {
  coverage,
  fractionAt,
  fractionOf,
  hourMarks,
  minutesOf,
  nearestIndex,
} from '@/lib/archiveTimeline'

const MARKS = hourMarks()

/**
 * The member archive's timeline (DAN-589): the open day from midnight to
 * midnight, the stretches that have stills drawn on it, hour ticks, and a
 * handle on the selected still. Dragging anywhere on it (mouse, pen or
 * finger) selects the still nearest the pointer on every move; the viewer
 * reports the start and end of a drag so it can hold image requests back
 * until the drag rests (`useSettled`). Keys are the viewer's: the timeline is
 * a focusable slider whose arrow keys bubble to the strip, so focus here and
 * focus on the strip step the same way.
 */
export default function ArchiveTimeline({
  times,
  index,
  onSelect,
  onScrubStart,
  onScrubEnd,
  label,
  valueText,
}: {
  /** Each still's "HH:MM", ascending. */
  times: ReadonlyArray<string>
  index: number
  onSelect: (index: number) => void
  onScrubStart: () => void
  onScrubEnd: () => void
  /** Accessible name, e.g. "Timeline of Sat, Sep 26". */
  label: string
  /** The selected still read out, e.g. "2:15 PM, 41 of 96". */
  valueText: string
}) {
  const trackRef = useRef<HTMLDivElement>(null)
  const dragging = useRef(false)
  const minutes = useMemo(() => times.map(minutesOf), [times])
  const stretches = useMemo(() => coverage(minutes), [minutes])
  const at = fractionOf(times[index] ?? '00:00')

  function selectAt(clientX: number) {
    const track = trackRef.current
    if (!track) return
    const box = track.getBoundingClientRect()
    const i = nearestIndex(minutes, fractionAt(clientX, box.left, box.width))
    if (i >= 0 && i !== index) onSelect(i)
  }

  function onPointerDown(event: React.PointerEvent<HTMLDivElement>) {
    if (event.button !== 0) return
    event.currentTarget.setPointerCapture(event.pointerId)
    event.currentTarget.focus({ preventScroll: true })
    dragging.current = true
    onScrubStart()
    selectAt(event.clientX)
  }

  function onPointerMove(event: React.PointerEvent<HTMLDivElement>) {
    if (dragging.current) selectAt(event.clientX)
  }

  function endDrag() {
    if (!dragging.current) return
    dragging.current = false
    onScrubEnd()
  }

  return (
    <div className="select-none">
      <div
        ref={trackRef}
        role="slider"
        tabIndex={0}
        aria-label={label}
        aria-valuemin={1}
        aria-valuemax={times.length}
        aria-valuenow={index + 1}
        aria-valuetext={valueText}
        data-testid="archive-timeline"
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={endDrag}
        onPointerCancel={endDrag}
        onLostPointerCapture={endDrag}
        // The page must not pan while a finger drags along the day.
        style={{ touchAction: 'none' }}
        className="relative h-11 cursor-pointer rounded-[2px] focus:outline-none focus-visible:ring-2 focus-visible:ring-accent"
      >
        {/* The day, with the stretches that have stills; gaps stay dark. */}
        <div className="absolute inset-x-0 top-1/2 h-2 -translate-y-1/2 rounded-[2px] bg-surface1">
          {stretches.map(([from, to]) => (
            <span
              key={from}
              aria-hidden="true"
              className="absolute inset-y-0 rounded-[2px] bg-overlay1"
              style={{ left: `${from * 100}%`, width: `${(to - from) * 100}%` }}
            />
          ))}
        </div>
        {/* Hour ticks. */}
        {MARKS.map((mark) => (
          <span
            key={mark.fraction}
            aria-hidden="true"
            className={`absolute bottom-0 w-px bg-overlay0 ${mark.label ? 'h-2' : 'h-1'}`}
            style={{ left: `${mark.fraction * 100}%` }}
          />
        ))}
        {/* The handle. */}
        <span
          aria-hidden="true"
          className="absolute top-1/2 h-6 w-3 -translate-x-1/2 -translate-y-1/2 rounded-[2px] border-2 border-accent bg-base shadow"
          style={{ left: `${at * 100}%` }}
        />
      </div>
      <div
        aria-hidden="true"
        className="num relative mt-1 h-4 text-[10px] text-subtext1"
      >
        {MARKS.filter((m) => m.label).map((mark, i, all) => (
          <span
            key={mark.fraction}
            className="absolute"
            style={
              i === 0
                ? { left: 0 }
                : i === all.length - 1
                  ? { right: 0 }
                  : {
                      left: `${mark.fraction * 100}%`,
                      transform: 'translateX(-50%)',
                    }
            }
          >
            {mark.label}
          </span>
        ))}
      </div>
    </div>
  )
}
