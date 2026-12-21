import type { RadarFrame, SiteRadar } from '@/lib/types'
import { RING_MILES, strikePoint } from '@/lib/siteHistory'

/** What the site page's radar card draws (DAN-641): pure, so it is tested
 *  without a browser. The pictures and their colours are the API's. */

/** How long a picture of the loop stays, and the newest at its end. */
export const STEP_MS = 450
export const HOLD_MS = 1800

/**
 * Which pictures to fetch: the newest always; the rest of the loop only once
 * someone asks to play it.
 */
export function wantedFrames(
  frames: ReadonlyArray<RadarFrame>,
  loop: boolean,
): Array<string> {
  return (loop ? frames : frames.slice(-1)).map((f) => f.url)
}

/** How the loop stands: how many of its pictures are ready, and whether every
 *  one has either arrived or failed, so that it can run without gaps. */
export function loopProgress(
  frames: ReadonlyArray<RadarFrame>,
  urls: ReadonlyMap<string, string>,
  failed: ReadonlySet<string>,
): { ready: Array<RadarFrame>; settled: boolean } {
  const ready = frames.filter((f) => urls.has(f.url))
  return {
    ready,
    settled: frames.every((f) => urls.has(f.url) || failed.has(f.url)),
  }
}

/** The picture after `current` in the loop, back to the first after the last
 *  (or when `current` has dropped off the list), and how long to wait before
 *  showing it. Null when there is nothing to move between. */
export function nextFrame(
  ready: ReadonlyArray<RadarFrame>,
  current: string,
): { frame: RadarFrame; waitMs: number } | null {
  if (ready.length < 2) return null
  const i = ready.findIndex((f) => f.url === current)
  const last = i === ready.length - 1
  return {
    frame: ready[last ? 0 : i + 1],
    waitMs: last ? HOLD_MS : STEP_MS,
  }
}

/** The 10 and 30 mile rings in the picture's own pixels, each with the place
 *  for its label (north-east, just outside the ring). */
export function radarRings(
  p: SiteRadar['picture'],
): Array<{ miles: number; r: number; labelX: number; labelY: number }> {
  return RING_MILES.map((miles) => {
    const r = miles / p.miles_per_pixel
    const at = strikePoint({ distance_mi: miles, bearing_deg: 45 }, r, miles)!
    return {
      miles,
      r,
      labelX: p.site_x + at.x + 5,
      labelY: p.site_y + at.y - 5,
    }
  })
}
