import { useCallback, useEffect, useReducer, useState } from 'react'
import { ChevronLeft, ChevronRight, Loader2 } from 'lucide-react'
import type { Frame } from '@/lib/types'
import type { DayDirection } from '@/lib/archiveDays'
import { NO_SELECTION, adjacentDay, archiveReducer } from '@/lib/archiveDays'
import { useAuth } from '@/hooks/useAuth'
import {
  fetchPrivateFrameDays,
  fetchPrivateFrames,
  fetchStampedFrame,
} from '@/lib/api'
import ArchiveCalendar from '@/components/ArchiveCalendar'
import ArchiveLightbox from '@/components/ArchiveLightbox'
import SnapshotStrip from '@/components/SnapshotStrip'
import { WorkspaceSection } from '@/components/owner/Workspace'

/** "2026-09-26" → "Sat, Sep 26" (UTC so the calendar date never shifts). */
function dayLabel(date: string): string {
  return new Date(`${date}T00:00:00Z`).toLocaleDateString('en-US', {
    weekday: 'short',
    month: 'short',
    day: 'numeric',
    timeZone: 'UTC',
  })
}

/**
 * The member camera page's snapshot archive (DAN-589): the day bar
 * (previous / next day with stills, and the calendar) over the still viewer
 * (`SnapshotStrip` in member mode, with its timeline). The open day and the
 * selected still's time live in one reducer here (`archiveReducer`), which
 * the day buttons, the calendar, the viewer's day keys and the viewer itself
 * all go through. "Full size" opens the day's stills in the shared
 * `ArchiveLightbox` over the page; its Download saves the stamped photo
 * (`fetchStampedFrame`, with the bearer).
 */
export default function MemberArchive({
  videoId,
  title,
  every,
}: {
  videoId: number
  title: string
  /** "Photo every N min", from the camera's capture interval. */
  every: string
}) {
  const { getToken } = useAuth()
  const [days, setDays] = useState<Array<string> | null>(null)
  // The open day and the selected still's time: the one place the archive's
  // selection lives (`archiveReducer`), for the day buttons, the calendar,
  // the day keys and the viewer alike.
  const [selection, dispatch] = useReducer(archiveReducer, NO_SELECTION)
  const day = selection.day
  // The frames of `loaded.day`. While another day's listing is on its way
  // the previous day stays on screen, so stepping days does not make the
  // page jump.
  const [loaded, setLoaded] = useState<{
    day: string
    frames: Array<Frame>
  } | null>(null)
  // A day stepped from the keyboard: the next viewer takes focus.
  const [keyStep, setKeyStep] = useState(false)
  // The still open in the lightbox: its day's frames and its place in them.
  const [open, setOpen] = useState<{
    frames: Array<Frame>
    day: string
    index: number
  } | null>(null)
  const download = useCallback(
    async (frame: Frame) => fetchStampedFrame(frame.url, await getToken()),
    [getToken],
  )

  // Days with stills, newest first; the newest one opens by default.
  useEffect(() => {
    const run = { cancelled: false }
    ;(async () => {
      const token = await getToken()
      const list = await fetchPrivateFrameDays(videoId, token)
      if (run.cancelled) return
      setDays(list)
      dispatch({ type: 'days', days: list })
    })()
    return () => {
      run.cancelled = true
    }
  }, [videoId])

  useEffect(() => {
    if (!day) return
    const run = { cancelled: false }
    ;(async () => {
      const token = await getToken()
      // With each still's recorded conditions, shown under the picture.
      const res = await fetchPrivateFrames(videoId, day, token, true)
      if (run.cancelled) return
      setLoaded({ day, frames: res.frames })
    })()
    return () => {
      run.cancelled = true
    }
  }, [videoId, day])

  const step = useCallback(
    (direction: DayDirection, fromKeyboard = false) => {
      if (!days) return
      setKeyStep(fromKeyboard)
      dispatch({ type: 'step', days, direction })
    },
    [days],
  )
  const stepFromKeys = useCallback(
    (direction: DayDirection) => step(direction, true),
    [step],
  )
  const onTimeChange = useCallback(
    (time: string) => dispatch({ type: 'time', time }),
    [],
  )

  const earlier = days && day ? adjacentDay(days, day, -1) : null
  const later = days && day ? adjacentDay(days, day, 1) : null
  const loadingDay = day != null && loaded?.day !== day

  return (
    <WorkspaceSection
      id="camera-archive"
      title="Snapshot archive"
      note={`${every}. Scrub or play through a day; only your team can see them.`}
      actions={
        days &&
        days.length > 0 &&
        day && (
          <div
            role="group"
            aria-label="Day"
            className="flex items-center gap-1"
          >
            <button
              type="button"
              onClick={() => step(-1)}
              disabled={!earlier}
              aria-label={
                earlier
                  ? `Previous day with photos, ${dayLabel(earlier)}`
                  : 'No earlier day with photos'
              }
              className="flex h-9 w-9 items-center justify-center rounded-[2px] border border-border bg-surface0 text-text transition-colors hover:bg-surface1 disabled:opacity-40 disabled:hover:bg-surface0"
            >
              <ChevronLeft size={16} />
            </button>
            <ArchiveCalendar
              days={days}
              day={day}
              label={dayLabel(day)}
              onPick={(d) => {
                setKeyStep(false)
                dispatch({ type: 'open', day: d })
              }}
            />
            <button
              type="button"
              onClick={() => step(1)}
              disabled={!later}
              aria-label={
                later
                  ? `Next day with photos, ${dayLabel(later)}`
                  : 'No later day with photos'
              }
              className="flex h-9 w-9 items-center justify-center rounded-[2px] border border-border bg-surface0 text-text transition-colors hover:bg-surface1 disabled:opacity-40 disabled:hover:bg-surface0"
            >
              <ChevronRight size={16} />
            </button>
          </div>
        )
      }
    >
      {days === null ? (
        <p className="text-subtext0">Loading…</p>
      ) : days.length === 0 ? (
        <p className="text-subtext0">
          No archived stills yet — check back once the camera has been running a
          while.
        </p>
      ) : (
        <>
          {loadingDay && day && (
            <p
              role="status"
              className="mb-2 inline-flex items-center gap-1.5 text-xs text-subtext1"
            >
              <Loader2 size={12} className="animate-spin" /> Loading{' '}
              {dayLabel(day)}…
            </p>
          )}
          {!loaded ? (
            <p className="text-subtext0">Loading…</p>
          ) : loaded.frames.length === 0 ? (
            <p className="text-subtext0">
              No stills were captured on {dayLabel(loaded.day)}.
            </p>
          ) : (
            // Keyed by day: a new day starts the viewer again, at the time
            // the selection says (its last still unless one is set).
            <div
              className={
                loadingDay ? 'pointer-events-none opacity-60' : undefined
              }
            >
              <SnapshotStrip
                key={loaded.day}
                sublocationName={title}
                frames={loaded.frames}
                onOpen={(_, index) =>
                  setOpen({ frames: loaded.frames, day: loaded.day, index })
                }
                member={{
                  getToken,
                  dayLabel: dayLabel(loaded.day),
                  initialTime:
                    loaded.day === selection.day ? selection.time : null,
                  onTimeChange: loadingDay ? undefined : onTimeChange,
                  onStepDay: stepFromKeys,
                  autoFocus: keyStep,
                }}
              />
            </div>
          )}
        </>
      )}
      {open && (
        <ArchiveLightbox
          frames={open.frames}
          index={open.index}
          onIndex={(index) => setOpen({ ...open, index })}
          onClose={() => setOpen(null)}
          title={title}
          dayLabel={dayLabel(open.day)}
          source={{ getToken }}
          download={download}
        />
      )}
    </WorkspaceSection>
  )
}
