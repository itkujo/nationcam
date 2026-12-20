/* ════════════════════════════════════════════════
   Which archived stills a viewer asks for, and which
   one it shows (DAN-634). Pure, unit-tested; used by
   `SnapshotStrip` (public and member) and
   `ArchiveLightbox`.

   The rule the owner asked for: the picture on screen
   stays until the next one has loaded and decoded;
   the neighbours either side are fetched ahead; while
   a drag is moving the small (320) copy is shown, and
   the 640 replaces it once the drag rests. A picture
   is never shown under another still's time except
   while its replacement loads, marked as such, and a
   still that failed shows the failure, never the
   previous picture.
   ════════════════════════════════════════════════ */

import { archiveStill } from '@/lib/stills'

/** While a drag moves, its position's small copy is asked for at most this
 *  often, so a fast drag across 1,440 stills costs a request every 100 ms,
 *  not one per still passed. */
export const DRAG_THUMB_MS = 100

export interface WantOptions {
  /** The day's frame URLs, in order. */
  urls: ReadonlyArray<string>
  /** Where the selection rests (the drag's settled position): its 640, the
   *  neighbours' 640s and the thumbnails around it are fetched. */
  settled: number
  /** Where a moving drag is (throttled), or null: its 320 is fetched. */
  head: number | null
  /** The selected frame's full-size path, when wanted (a paused still on a
   *  wide screen, the lightbox). */
  full?: string | null
  /** 640s this many behind and ahead of `settled`. */
  behind: number
  ahead: number
  /** 320s this many either side of `settled`. */
  thumbRadius: number
  /** The path on screen now: kept until its replacement is ready. */
  held: string | null
}

/** The paths wanted now, most needed first, each once. Never more than
 *  `3 + behind + ahead + 2 * thumbRadius + 1`, however long the day. */
export function wantedPaths(o: WantOptions): Array<string> {
  const last = o.urls.length - 1
  const out: Array<string> = []
  if (last < 0) return out
  const at = (i: number) => Math.min(Math.max(i, 0), last)
  if (o.head != null) out.push(archiveStill(o.urls[at(o.head)], 320))
  if (o.full) out.push(o.full)
  const s = at(o.settled)
  out.push(archiveStill(o.urls[s], 640))
  for (
    let i = Math.max(0, s - o.behind);
    i <= Math.min(s + o.ahead, last);
    i++
  ) {
    if (i !== s) out.push(archiveStill(o.urls[i], 640))
  }
  for (
    let i = Math.max(0, s - o.thumbRadius);
    i <= Math.min(s + o.thumbRadius, last);
    i++
  ) {
    out.push(archiveStill(o.urls[i], 320))
  }
  if (o.held) out.push(o.held)
  return [...new Set(out)]
}

/** What may be shown for a frame, best first: the full size when wanted,
 *  then the 640, then the 320. */
export function previewCandidates(url: string, full = false): Array<string> {
  const sized = [archiveStill(url, 640), archiveStill(url, 320)]
  return full ? [url, ...sized] : sized
}

export interface Preview {
  /** The path to show, or null for nothing yet (the first load). */
  path: string | null
  /** `path` is an earlier still, held while the selected one loads. */
  stale: boolean
  /** The selected still could not be loaded: show that, not a picture. */
  failed: boolean
}

/**
 * The picture to show for the selected frame: the best of `candidates` that
 * is ready; else, if its 640 failed, the failure; else the picture already
 * on screen (`held`), marked stale; else nothing.
 */
export function pickPreview(
  candidates: ReadonlyArray<string>,
  ready: ReadonlyMap<string, string>,
  failed: ReadonlySet<string>,
  held: string | null,
): Preview {
  const best = candidates.find((p) => ready.has(p))
  if (best) return { path: best, stale: false, failed: false }
  const primary = candidates.find((p) => p.endsWith('?w=640')) ?? candidates[0]
  if (failed.has(primary)) return { path: null, stale: false, failed: true }
  if (held && ready.has(held)) {
    return { path: held, stale: !candidates.includes(held), failed: false }
  }
  return { path: null, stale: false, failed: false }
}
