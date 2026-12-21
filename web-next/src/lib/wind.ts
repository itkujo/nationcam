import { mercator } from '@/lib/radarMap'

/** The sums behind the flowing wind (DAN-651): pure, so they are tested
 *  without a browser. The drawing is `components/weather/windLayer.ts`. */

/**
 * Where a wind picture lies. The picture is the encoding of
 * `docs/weather-decoder-trial.md`: a grey PNG, north up, its value planes on
 * top of each other: U (towards the east), V (towards the north) and then any
 * others, which are not read here.
 */
export type WindGrid = {
  /** Degrees, the outer edges of the pixels (as the radar's): half a step
   *  beyond the outermost points of the model. `east` is always more than
   *  `west`: a grid over the date line goes past 180. */
  bounds: { west: number; south: number; east: number; north: number }
  /** Of one plane, not of the whole picture. */
  width_px: number
  height_px: number
  /** What one step of a byte is worth, in metres per second. */
  step_ms: number
}

/** The byte that says "no value", and the one that says "0 m/s". */
export const NO_WIND = 0
export const WIND_ZERO = 128

/**
 * The wind at a place in m/s, or null where the model has none. The four
 * values around the place are blended without the empty ones; where those
 * weigh more than half, there is no wind. The layer's shader does the same
 * sums: change both together.
 */
export function windAt(
  bytes: ArrayLike<number>,
  grid: WindGrid,
  lng: number,
  lat: number,
): { u: number; v: number } | null {
  const { bounds: b, width_px: w, height_px: h, step_ms } = grid
  // How far east of the western edge, the short way round the world.
  const across = ((((lng - b.west) % 360) + 360) % 360) / (b.east - b.west)
  const down = (b.north - lat) / (b.north - b.south)
  if (across > 1 || down < 0 || down > 1) return null
  const x = across * w - 0.5
  const y = down * h - 0.5
  const [x0, y0] = [Math.floor(x), Math.floor(y)]
  let [u, v, weight] = [0, 0, 0]
  for (const dy of [0, 1])
    for (const dx of [0, 1]) {
      const col = Math.min(Math.max(x0 + dx, 0), w - 1)
      const row = Math.min(Math.max(y0 + dy, 0), h - 1)
      const east = bytes[row * w + col]
      const north = bytes[(row + h) * w + col]
      if (east === NO_WIND || north === NO_WIND) continue
      const part = Math.abs(1 - dx - (x - x0)) * Math.abs(1 - dy - (y - y0))
      u += (east - WIND_ZERO) * step_ms * part
      v += (north - WIND_ZERO) * step_ms * part
      weight += part
    }
  return weight < 0.5 ? null : { u: u / weight, v: v / weight }
}

/** How much wider and higher than the view the particles' area is, so that
 *  trails also come in from outside. */
const ROOM = 0.05

/** The area particles live in, as [x, y, width, height] in Mercator: what the
 *  map shows and a little more. */
export function spawnArea(view: {
  west: number
  south: number
  east: number
  north: number
}): [number, number, number, number] {
  const [x, y] = mercator(view.west, view.north)
  const [right, bottom] = mercator(view.east, view.south)
  const [w, h] = [right - x, bottom - y]
  return [x - w * ROOM, y - h * ROOM, w * (1 + 2 * ROOM), h * (1 + 2 * ROOM)]
}

/** One particle to so many square pixels of the map, and never more than
 *  this many. */
const PIXELS_EACH = 320
export const MOST_PARTICLES = 6000

/** How many particles a map of this size gets. They all live in the view, so
 *  it looks as dense at any zoom. */
export function particleCount(width: number, height: number): number {
  return Math.min(Math.round((width * height) / PIXELS_EACH), MOST_PARTICLES)
}

/** Pixels a second on the screen for each m/s, at any zoom: at true speed
 *  nothing would seem to move. A trail shows a fixed time, so its length
 *  says how strong the wind is. */
export const PIXELS_PER_MS = 5

/** The same as a part of the world, for a map whose whole world is
 *  `worldSize` pixels wide. */
export function windScale(worldSize: number): number {
  return PIXELS_PER_MS / worldSize
}

/** The share of particles to start again elsewhere when the map zooms out,
 *  because those there were stand crowded in the middle. */
export function crowdedShare(worldBefore: number, worldNow: number): number {
  return Math.max(0, 1 - (worldNow / worldBefore) ** 2)
}
