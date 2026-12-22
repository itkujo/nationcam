import { legendGradient, radarPalette } from '@/lib/radarMap'

/** The colours of wave height (DAN-658), for the map and its legend alike.
 *  Calm water has a colour; land and waters the model does not cover have
 *  none. Dark enough that the light crests stay easy to see. */

/** Straight between the marks; the last one's colour above it. */
export const SWELL_SCALE = [
  { ft: 0, color: '#1d3550', opacity: 0.5 },
  { ft: 2, color: '#1f5f84', opacity: 0.6 },
  { ft: 4, color: '#22817f', opacity: 0.68 },
  { ft: 6, color: '#3a8f55', opacity: 0.74 },
  { ft: 9, color: '#a08a2e', opacity: 0.78 },
  { ft: 12, color: '#bb5f2a', opacity: 0.82 },
  { ft: 16, color: '#a8323f', opacity: 0.86 },
  { ft: 25, color: '#7d3a96', opacity: 0.88 },
]

// The radar's sums colour any scale of numbers; its own are called dbz.
const marks = SWELL_SCALE.map(({ ft, ...look }) => ({ dbz: ft, ...look }))

/** The height the palette ends at, in feet. */
export const PALETTE_FT = 32

/** 256 colours for 0 to `PALETTE_FT`. The first stands for nothing at all and
 *  is not to be used. */
export const swellPalette = (): Uint8Array =>
  radarPalette(marks, { floor_dbz: 0, step_dbz: PALETTE_FT / 255 })

/** The legend's bar, over the map's own ground. */
export const swellGradient = (): string => legendGradient(marks)

/**
 * How crests move on the map, from the waves' period: their speed and the
 * room between two, both in pixels of the page. Real waves travel at about
 * 1.56 m/s for each second of period, and are that many times the period
 * apart in metres; neither can be drawn true at any zoom, so both are kept in
 * proportion to the period: longer swell is faster and further apart.
 * `crestLayer.ts` does the same sums: change both together.
 */
export const CREST = {
  /** Pixels a second for each m/s the waves travel. */
  pxPerMs: 3,
  /** Pixels between two crests for each second of period. */
  spacingPerS: 2.4,
  /** The period is held between these, in seconds. */
  shortest: 3,
  longest: 20,
}

export function crestMotion(periodS: number): {
  speedPx: number
  spacingPx: number
} {
  const t = Math.min(Math.max(periodS, CREST.shortest), CREST.longest)
  return {
    speedPx: ((9.81 * t) / (2 * Math.PI)) * CREST.pxPerMs,
    spacingPx: t * CREST.spacingPerS,
  }
}
