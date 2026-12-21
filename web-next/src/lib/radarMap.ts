import type { SiteRadarMap } from '@/lib/types'
import { RING_MILES } from '@/lib/siteHistory'

/** What the radar map draws (DAN-646): pure, so it is tested without a
 *  browser. The strengths and their colours are the API's. */

type Scale = SiteRadarMap['scale']

/** How long one picture takes to become the next (an hour, some thirty of
 *  them, in five seconds), and how long the newest stays before the loop
 *  starts over. */
export const FADE_MS = 170
export const REST_MS = 1600

/**
 * The colour of an echo of `dbz`: red, green, blue (0 to 255) and opacity
 * (0 to 1). Straight between the scale's marks, nothing below the first, the
 * last one above it. The map's pixels and the legend both come from here, so
 * they cannot say different things.
 */
export function radarColor(
  scale: Scale,
  dbz: number,
): [number, number, number, number] {
  if (scale.length === 0 || !(dbz > scale[0].dbz)) return [0, 0, 0, 0]
  const rgb = (hex: string) =>
    [1, 3, 5].map((i) => Number.parseInt(hex.slice(i, i + 2), 16))
  const next = scale.findIndex((s) => s.dbz >= dbz)
  const hi = next < 0 ? scale[scale.length - 1] : scale[next]
  const lo = next < 0 ? hi : scale[next - 1]
  const t = next < 0 ? 1 : (dbz - lo.dbz) / (hi.dbz - lo.dbz)
  const a = rgb(lo.color)
  const b = rgb(hi.color)
  const mix = (x: number, y: number) => x + (y - x) * t
  return [
    mix(a[0], b[0]),
    mix(a[1], b[1]),
    mix(a[2], b[2]),
    mix(lo.opacity, hi.opacity),
  ]
}

/** The colour of each of the 256 values a pixel of a frame can have, with
 *  the opacity already multiplied in, as the graphics card wants it. */
export function radarPalette(
  scale: Scale,
  grid: Pick<SiteRadarMap['grid'], 'floor_dbz' | 'step_dbz'>,
): Uint8Array {
  const out = new Uint8Array(256 * 4)
  for (let v = 1; v < 256; v++) {
    const [r, g, b, a] = radarColor(scale, grid.floor_dbz + v * grid.step_dbz)
    out.set([r * a, g * a, b * a, 255 * a].map(Math.round), v * 4)
  }
  return out
}

/** The value a frame's pixel would have at the scale's first mark, where
 *  drawing starts. "No echo" counts as this when neighbours are smoothed, so
 *  rain keeps its full width instead of shrinking towards nothing. */
export function quietValue(
  scale: Scale,
  grid: Pick<SiteRadarMap['grid'], 'floor_dbz' | 'step_dbz'>,
): number {
  return scale.length === 0
    ? 0
    : (scale[0].dbz - grid.floor_dbz) / grid.step_dbz
}

/** The legend's bar: the map's own colours over the map's own ground. */
export function legendGradient(scale: Scale): string {
  const first = scale[0].dbz
  const span = scale[scale.length - 1].dbz - first
  const stops = scale.map((s) => {
    const [r, g, b, a] =
      s.dbz === first
        ? [...hexParts(s.color), s.opacity]
        : radarColor(scale, s.dbz)
    const at = ((s.dbz - first) / span) * 100
    return `rgba(${Math.round(r)}, ${Math.round(g)}, ${Math.round(b)}, ${a}) ${at.toFixed(1)}%`
  })
  return `linear-gradient(to right, ${stops.join(', ')})`
}

function hexParts(hex: string): [number, number, number] {
  return [1, 3, 5].map((i) => Number.parseInt(hex.slice(i, i + 2), 16)) as [
    number,
    number,
    number,
  ]
}

/** Where a running loop is after `ms`: the picture it comes from, the one it
 *  turns into and how far along that is. It rests on the newest. */
export function loopAt(
  ms: number,
  count: number,
): { from: number; to: number; mix: number } {
  if (count < 2) return { from: 0, to: 0, mix: 0 }
  const run = (count - 1) * FADE_MS
  const t = ms % (run + REST_MS)
  if (t >= run) return { from: count - 1, to: count - 1, mix: 0 }
  const from = Math.floor(t / FADE_MS)
  return { from, to: from + 1, mix: t / FADE_MS - from }
}

const RAD = Math.PI / 180
// The sphere the API measures strikes on (lightning.DistanceMi).
const EARTH_MI = 3958.7613

/** The place `miles` from another in a direction (degrees clockwise from
 *  north), as [longitude, latitude]. */
export function placeAt(
  from: { lat: number; lng: number },
  miles: number,
  bearing: number,
): [number, number] {
  const d = miles / EARTH_MI
  const lat = from.lat * RAD
  const north = Math.asin(
    Math.sin(lat) * Math.cos(d) +
      Math.cos(lat) * Math.sin(d) * Math.cos(bearing * RAD),
  )
  const east = Math.atan2(
    Math.sin(bearing * RAD) * Math.sin(d) * Math.cos(lat),
    Math.cos(d) - Math.sin(lat) * Math.sin(north),
  )
  return [from.lng + east / RAD, north / RAD]
}

/** The 10 and 30 mile rings as shapes on the map, and a point on each for its
 *  label, so that they grow and shrink with it. */
export function ringShapes(site: { lat: number; lng: number }) {
  return {
    type: 'FeatureCollection' as const,
    features: RING_MILES.flatMap((miles) => [
      {
        type: 'Feature' as const,
        properties: { miles },
        geometry: {
          type: 'LineString' as const,
          coordinates: Array.from({ length: 181 }, (_, i) =>
            placeAt(site, miles, i * 2),
          ),
        },
      },
      {
        type: 'Feature' as const,
        properties: { miles, label: `${miles} mi` },
        geometry: {
          type: 'Point' as const,
          coordinates: placeAt(site, miles, 135),
        },
      },
    ]),
  }
}

/** The square on the map a view of the site opens on: `miles` to each side,
 *  as [west, south, east, north]. */
export function viewAround(
  site: { lat: number; lng: number },
  miles: number,
): [number, number, number, number] {
  return [
    placeAt(site, miles, 270)[0],
    placeAt(site, miles, 180)[1],
    placeAt(site, miles, 90)[0],
    placeAt(site, miles, 0)[1],
  ]
}

/** Web Mercator, 0 to 1 from the north-west corner of the world. */
export function mercator(lng: number, lat: number): [number, number] {
  return [
    (lng + 180) / 360,
    (1 - Math.asinh(Math.tan(lat * RAD)) / Math.PI) / 2,
  ]
}

/**
 * The corners of `rows` strips over an area, two to a row: where each is on
 * the map (x, y) and in the picture (u, v). The picture is even in latitude
 * and the map is not, so one rectangle would put the rain in the middle up to
 * twenty miles off; strips this thin put it within a fraction of a pixel.
 */
export function areaMesh(
  b: SiteRadarMap['grid']['bounds'],
  rows = 64,
): Float32Array {
  const out = new Float32Array((rows + 1) * 8)
  for (let i = 0; i <= rows; i++) {
    const v = i / rows
    const lat = b.north + (b.south - b.north) * v
    const [west, y] = mercator(b.west, lat)
    const [east] = mercator(b.east, lat)
    out.set([west, y, 0, v, east, y, 1, v], i * 8)
  }
  return out
}
