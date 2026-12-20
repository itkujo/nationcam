import {
  ChevronLeft,
  ChevronRight,
  Download,
  Loader2,
  RotateCcw,
  X,
} from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import type { Frame } from '@/lib/types'
import type { ImageSource } from '@/hooks/useArchiveImages'
import { useArchiveImages } from '@/hooks/useArchiveImages'
import {
  pickPreview,
  previewCandidates,
  wantedPaths,
} from '@/lib/archivePreview'
import { saveBlob, stillFileName } from '@/lib/stillDownload'

/** "14:15" → "2:15 PM". */
function timeLabel(time: string): string {
  const [h, m] = time.split(':').map(Number)
  const period = h >= 12 ? 'PM' : 'AM'
  const hour12 = h % 12 === 0 ? 12 : h % 12
  return `${hour12}:${String(m).padStart(2, '0')} ${period}`
}

const FOCUSABLE =
  'a[href], button:not([disabled]), input, select, textarea, [tabindex]:not([tabindex="-1"])'

/**
 * One archived still large, over the page (DAN-634): the public Archive page
 * and the member camera page both open it, instead of a new tab. Previous /
 * next step through the day's stills; Download saves the stamped photo
 * (`download` says how: the catalogue's for a public camera, the member
 * operation with the bearer for a member). Esc, the close button or a click
 * outside the picture close it, and the page under it is left exactly as it
 * was: its scroll position (the body is only locked, never scrolled), its
 * selected day and still. Focus stays inside while it is open and returns to
 * whatever opened it.
 *
 * Images load as in the strip (`useArchiveImages`, `pickPreview`): the
 * picture on screen stays until the next one is decoded, the neighbours are
 * fetched ahead, and the 640 shows while the full size arrives.
 */
export default function ArchiveLightbox({
  frames,
  index,
  onIndex,
  onClose,
  title,
  dayLabel,
  source,
  download,
}: {
  frames: Array<Frame>
  index: number
  onIndex: (index: number) => void
  onClose: () => void
  /** The camera's name: alt text, the heading and the file name. */
  title: string
  /** "Sat, Sep 26", shown beside the time. */
  dayLabel?: string
  source: ImageSource
  /** The photo to save for a frame: the stamped one, or its fallback. */
  download: (frame: Frame) => Promise<Blob>
}) {
  const frame = frames[index] as Frame | undefined
  const dialogRef = useRef<HTMLDivElement>(null)
  const closeRef = useRef<HTMLButtonElement>(null)
  const heldRef = useRef<string | null>(null)
  const [downloading, setDownloading] = useState(false)
  const [downloadFailed, setDownloadFailed] = useState(false)

  const urls = frames.map((f) => f.url)
  const paths = frame
    ? wantedPaths({
        urls,
        settled: index,
        head: null,
        full: frame.url,
        behind: 1,
        ahead: 1,
        thumbRadius: 0,
        held: heldRef.current,
      })
    : []
  const images = useArchiveImages(paths, source, 16)
  const candidates = frame ? previewCandidates(frame.url, true) : []
  const preview = pickPreview(
    candidates,
    images.urls,
    images.failed,
    heldRef.current,
  )
  if (preview.path && !preview.stale) heldRef.current = preview.path
  const primary = candidates[1]

  // Lock the page's scroll (not its position) while open; the scrollbar's
  // width is kept so nothing under the dialog moves sideways.
  useEffect(() => {
    const body = document.body
    const before = {
      overflow: body.style.overflow,
      pad: body.style.paddingRight,
    }
    const bar = window.innerWidth - document.documentElement.clientWidth
    body.style.overflow = 'hidden'
    if (bar > 0) body.style.paddingRight = `${bar}px`
    return () => {
      body.style.overflow = before.overflow
      body.style.paddingRight = before.pad
    }
  }, [])

  // Focus moves in on open and back to the opener on close.
  useEffect(() => {
    const opener = document.activeElement as HTMLElement | null
    closeRef.current?.focus({ preventScroll: true })
    return () => opener?.focus({ preventScroll: true })
  }, [])

  const step = (delta: number) => {
    const next = index + delta
    if (next >= 0 && next < frames.length) {
      setDownloadFailed(false)
      onIndex(next)
    }
  }

  function onKeyDown(e: React.KeyboardEvent<HTMLDivElement>) {
    if (e.key === 'Escape') {
      e.preventDefault()
      e.stopPropagation()
      onClose()
    } else if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
      e.preventDefault()
      e.stopPropagation()
      step(e.key === 'ArrowLeft' ? -1 : 1)
    } else if (e.key === 'Tab') {
      // Keep Tab inside the dialog.
      const items = [
        ...(dialogRef.current?.querySelectorAll<HTMLElement>(FOCUSABLE) ?? []),
      ]
      if (items.length === 0) return
      const first = items[0]
      const last = items[items.length - 1]
      const active = document.activeElement
      if (
        e.shiftKey &&
        (active === first || !dialogRef.current?.contains(active))
      ) {
        e.preventDefault()
        last.focus()
      } else if (!e.shiftKey && active === last) {
        e.preventDefault()
        first.focus()
      }
    }
  }

  async function save() {
    if (!frame) return
    setDownloading(true)
    setDownloadFailed(false)
    try {
      saveBlob(await download(frame), stillFileName(title, frame.url))
    } catch {
      setDownloadFailed(true)
    } finally {
      setDownloading(false)
    }
  }

  if (!frame) return null
  const label = `${title} still at ${timeLabel(frame.time)}${dayLabel ? `, ${dayLabel}` : ''}`
  const shown = preview.path ? images.urls.get(preview.path) : undefined
  const navBtn =
    'flex h-10 w-10 shrink-0 items-center justify-center rounded-[2px] border border-border bg-surface0 text-text transition-colors hover:bg-surface1 disabled:opacity-40 disabled:hover:bg-surface0'

  return (
    <div
      ref={dialogRef}
      role="dialog"
      aria-modal="true"
      aria-label={label}
      onKeyDown={onKeyDown}
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose()
      }}
      className="fixed inset-0 z-50 flex flex-col items-center justify-center gap-3 bg-crust/90 p-3 sm:p-6"
    >
      <button
        ref={closeRef}
        type="button"
        onClick={onClose}
        aria-label="Close"
        className="absolute top-3 right-3 z-10 flex h-10 w-10 items-center justify-center rounded-[2px] border border-border bg-surface0 text-text transition-colors hover:bg-surface1"
      >
        <X size={18} />
      </button>

      <div className="relative aspect-video w-full max-w-5xl overflow-hidden rounded-[2px] bg-black">
        {preview.failed ? (
          <div
            role="alert"
            className="flex h-full flex-col items-center justify-center gap-3 px-4 text-center"
          >
            <p className="mb-0 text-sm text-white/80">
              The {timeLabel(frame.time)} still could not be loaded.
            </p>
            <button
              type="button"
              onClick={() => images.retry(primary)}
              className="inline-flex items-center gap-1.5 rounded-[2px] border border-white/40 px-3 py-1.5 text-sm font-medium text-white hover:bg-white/10"
            >
              <RotateCcw size={14} /> Try again
            </button>
          </div>
        ) : shown ? (
          <>
            <img
              src={shown}
              alt={preview.stale ? '' : label}
              className={`h-full w-full object-contain transition-opacity ${preview.stale ? 'opacity-60' : ''}`}
            />
            {preview.stale && (
              <span className="num absolute bottom-3 left-3 inline-flex items-center gap-1.5 rounded-[2px] bg-black/70 px-2 py-1 text-xs text-white">
                <Loader2 size={12} className="animate-spin" /> Loading{' '}
                {timeLabel(frame.time)}
              </span>
            )}
          </>
        ) : (
          <div className="flex h-full items-center justify-center text-sm text-white/70">
            <Loader2 size={16} className="mr-2 animate-spin" /> Loading…
          </div>
        )}
      </div>

      <div className="flex w-full max-w-5xl flex-wrap items-center justify-between gap-3 rounded-[2px] border border-border bg-surface0 px-3 py-2">
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => step(-1)}
            disabled={index === 0}
            aria-label="Previous still"
            className={navBtn}
          >
            <ChevronLeft size={18} />
          </button>
          <button
            type="button"
            onClick={() => step(1)}
            disabled={index === frames.length - 1}
            aria-label="Next still"
            className={navBtn}
          >
            <ChevronRight size={18} />
          </button>
          <span className="flex flex-col leading-tight">
            <span className="num text-lg font-medium text-text">
              {timeLabel(frame.time)}
            </span>
            <span className="num text-xs text-subtext1">
              {dayLabel ? `${dayLabel} · ` : ''}
              {index + 1} of {frames.length}
            </span>
          </span>
        </div>
        <div className="flex items-center gap-3">
          {downloadFailed && (
            <span role="alert" className="text-xs text-subtext1">
              The download failed. Try again.
            </span>
          )}
          <button
            type="button"
            onClick={save}
            disabled={downloading}
            className="inline-flex h-10 items-center gap-1.5 rounded-[2px] bg-accent px-3 text-sm font-semibold text-on-accent transition-colors hover:bg-accent-hover disabled:opacity-60"
          >
            {downloading ? (
              <Loader2 size={16} className="animate-spin" />
            ) : (
              <Download size={16} />
            )}
            Download
          </button>
        </div>
      </div>
    </div>
  )
}
