import { legendGradient, radarPalette } from '@/lib/radarMap'

/** The colours of wind speed (DAN-652), for the map and its legend alike.
 *  Dark enough that the bright trails stay easy to see over them. */

export const MPH_PER_MS = 2.236936

/** Straight between the marks; the last one's colour above it. */
export const WIND_SCALE = [
  { mph: 0, color: '#27435f', opacity: 0.5 },
  { mph: 10, color: '#1f6f86', opacity: 0.62 },
  { mph: 20, color: '#2f8a63', opacity: 0.7 },
  { mph: 30, color: '#a08a2e', opacity: 0.76 },
  { mph: 40, color: '#bb5f2a', opacity: 0.8 },
  { mph: 55, color: '#a8323f', opacity: 0.84 },
  { mph: 75, color: '#7d3a96', opacity: 0.88 },
]

// The radar's sums colour any scale of numbers; its own are called dbz.
const marks = WIND_SCALE.map(({ mph, ...look }) => ({ dbz: mph, ...look }))

/** The speed the palette ends at, in m/s (143 mph). */
export const PALETTE_MS = 64

/** 256 colours for 0 to `PALETTE_MS`. The first stands for nothing at all and
 *  is not to be used: calm has a colour, no value has none. */
export const windPalette = (): Uint8Array =>
  radarPalette(marks, {
    floor_dbz: 0,
    step_dbz: (PALETTE_MS * MPH_PER_MS) / 255,
  })

/** The legend's bar, over the map's own ground. */
export const windGradient = (): string => legendGradient(marks)
