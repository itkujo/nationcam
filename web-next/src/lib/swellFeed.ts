import type { WeatherFetch } from '@/lib/baseMap'
import { WEATHER_ORIGIN } from '@/lib/baseMap'

/** The sea of now, from our weather service (DAN-658): GFS-Wave's forecast for
 *  the hour nearest the present (AGENTS.md, "Swell"). */
export interface SwellNow {
  /** Names these very pixels. */
  id: string
  /** The model: GFS-Wave. */
  source: string
  /** The time the forecast is for. */
  valid: string
  /** Past this it is no longer the sea of now. */
  good_until: string
  grid: SeaGrid
}

/**
 * Where a sea picture lies. A grey PNG, north up, four planes on top of each
 * other: wave height, period, and the way the waves travel as the east and
 * north parts of an arrow of length one. Byte 0 is no value: land, and waters
 * the model does not cover.
 */
export type SeaGrid = {
  /** Degrees, the outer edges of the pixels. `west` may be past 180. */
  bounds: { west: number; south: number; east: number; north: number }
  /** Of one plane. */
  width_px: number
  height_px: number
}

/** The planes, from top to bottom, as the service must describe them. */
export const SEA_PLANES = [
  { name: 'height', zero: 1, step: 0.1 },
  { name: 'period', zero: 1, step: 0.1 },
  { name: 'east', zero: 128, step: 1 / 127 },
  { name: 'north', zero: 128, step: 1 / 127 },
] as const
export const NO_SEA = 0

/** What `GET /swell/now` answers. */
interface SwellAnswer {
  data: Array<SwellNow>
  values: {
    no_value: number
    planes: Array<{ name: string; zero: number; step: number }>
  }
}

/** The pictures there are. Throws when there is none for now (503), or the
 *  service is older than the sea (404), or describes pictures differently. */
export async function fetchSwell(ask: WeatherFetch): Promise<Array<SwellNow>> {
  const res = await ask(
    `${WEATHER_ORIGIN}/swell/now`,
    AbortSignal.timeout(15_000),
  )
  if (!res.ok) throw new Error(`swell: ${res.status}`)
  const { data, values } = (await res.json()) as SwellAnswer
  const same =
    values.no_value === NO_SEA &&
    values.planes.length === SEA_PLANES.length &&
    SEA_PLANES.every(
      (p, i) =>
        values.planes[i].name === p.name &&
        values.planes[i].zero === p.zero &&
        Math.abs(values.planes[i].step - p.step) < 1e-9,
    )
  if (!same) throw new Error('swell: pictures this page cannot read')
  return data
}

/** The picture itself. */
export async function fetchSwellPicture(
  ask: WeatherFetch,
  swell: SwellNow,
  signal?: AbortSignal,
): Promise<Blob> {
  const res = await ask(
    `${WEATHER_ORIGIN}/swell/pictures/${encodeURIComponent(swell.id)}`,
    signal,
  )
  if (!res.ok) throw new Error(`swell picture: ${res.status}`)
  return res.blob()
}

/** Still the sea of now at `now` (milliseconds)? */
export const isCurrent = (swell: SwellNow, now: number): boolean =>
  now < Date.parse(swell.good_until)

/** The first picture that is current and has the site inside its box. Whether
 *  there is sea near the site is only known from the picture (`seaNear`). */
export function swellFor(
  list: Array<SwellNow>,
  site: { lat: number; lng: number },
  now: number,
): SwellNow | null {
  return (
    list.find((s) => isCurrent(s, now) && cellAt(s.grid, site) !== null) ?? null
  )
}

/** The sea within this many miles of a site is the site's sea. Further, the
 *  site is inland, or on water the model does not cover. */
export const NEAR_MILES = 30

/** The sea at one place, read off a picture. */
export type SeaReading = {
  heightM: number
  periodS: number
  /** Degrees from north the waves come from, as people say it. */
  fromDeg: number
  /** How far the model's point is from the site. */
  miles: number
}

/**
 * The model's nearest point with a value to the site, no further than
 * `NEAR_MILES`, or null when there is none: then the site is offered no swell.
 * `bytes` are the picture's grey values, row after row, the planes on top of
 * each other.
 */
export function seaNear(
  bytes: ArrayLike<number>,
  grid: SeaGrid,
  site: { lat: number; lng: number },
): SeaReading | null {
  const at = cellAt(grid, site)
  if (!at) return null
  const { width_px: w, height_px: h, bounds: b } = grid
  const stepX = (b.east - b.west) / w
  const stepY = (b.north - b.south) / h
  // Far enough each way for the miles asked, at this latitude.
  const reachY = Math.ceil(NEAR_MILES / 69 / stepY) + 1
  const cos = Math.max(Math.cos((site.lat * Math.PI) / 180), 0.05)
  const reachX = Math.ceil(NEAR_MILES / (69 * cos) / stepX) + 1
  let best: SeaReading | null = null
  for (let y = at.y - reachY; y <= at.y + reachY; y++) {
    if (y < 0 || y >= h) continue
    for (let x = at.x - reachX; x <= at.x + reachX; x++) {
      if (x < 0 || x >= w) continue
      const height = bytes[y * w + x]
      if (height === NO_SEA) continue
      const lat = b.north - (y + 0.5) * stepY
      const lng = b.west + (x + 0.5) * stepX
      const miles = distanceMi(site.lat, site.lng, lat, lng)
      if (miles > NEAR_MILES || (best && miles >= best.miles)) continue
      const plane = (p: number) => bytes[(p * h + y) * w + x]
      const value = (p: number) =>
        (plane(p) - SEA_PLANES[p].zero) * SEA_PLANES[p].step
      const travels = (Math.atan2(value(2), value(3)) * 180) / Math.PI
      best = {
        heightM: value(0),
        periodS: value(1),
        fromDeg: (travels + 540) % 360,
        miles,
      }
    }
  }
  return best
}

/** How far, in the model's points, the sea is carried towards the shore for
 *  the map: two, about 30 miles. */
export const FILL_CELLS = 2

/** The points around one, nearest first, out to `FILL_CELLS`. */
const AROUND: Array<[number, number]> = (() => {
  const out: Array<[number, number, number]> = []
  for (let dy = -FILL_CELLS; dy <= FILL_CELLS; dy++)
    for (let dx = -FILL_CELLS; dx <= FILL_CELLS; dx++) {
      const d = dx * dx + dy * dy
      if (d > 0 && d <= FILL_CELLS * FILL_CELLS) out.push([dx, dy, d])
    }
  return out.sort((a, b) => a[2] - b[2]).map(([dx, dy]) => [dx, dy])
})()

/**
 * The picture for the map only (DAN-660): every point with no value takes all
 * four values of the nearest modelled point within `FILL_CELLS`, so the colour
 * and the crests reach a shore that falls between the model's points. Further
 * out it stays empty: inland, and waters the model does not cover. Only what
 * the model gave is carried, never a filled point; the map's land then cuts
 * the colour off at the shore. The reading under the map (`seaNear`) is taken
 * from the picture as it came, never from this.
 */
export function fillShore(
  bytes: ArrayLike<number>,
  grid: Pick<SeaGrid, 'width_px' | 'height_px'>,
): Uint8Array {
  const { width_px: w, height_px: h } = grid
  const out = Uint8Array.from(bytes)
  const planes = SEA_PLANES.length
  for (let y = 0; y < h; y++)
    for (let x = 0; x < w; x++) {
      if (bytes[y * w + x] !== NO_SEA) continue
      for (const [dx, dy] of AROUND) {
        const sx = x + dx
        const sy = y + dy
        if (sx < 0 || sx >= w || sy < 0 || sy >= h) continue
        if (bytes[sy * w + sx] === NO_SEA) continue
        for (let p = 0; p < planes; p++)
          out[(p * h + y) * w + x] = bytes[(p * h + sy) * w + sx]
        break
      }
    }
  return out
}

/** Miles between two places, on a sphere (as `lightning.DistanceMi`). */
export function distanceMi(
  lat1: number,
  lng1: number,
  lat2: number,
  lng2: number,
) {
  const rad = Math.PI / 180
  const a =
    Math.sin(((lat2 - lat1) * rad) / 2) ** 2 +
    Math.cos(lat1 * rad) *
      Math.cos(lat2 * rad) *
      Math.sin(((lng2 - lng1) * rad) / 2) ** 2
  return 2 * 3958.8 * Math.asin(Math.min(1, Math.sqrt(a)))
}

/** The pixel a place is in, or null outside the picture. */
function cellAt(
  grid: SeaGrid,
  { lat, lng }: { lat: number; lng: number },
): { x: number; y: number } | null {
  const b = grid.bounds
  const across = ((((lng - b.west) % 360) + 360) % 360) / (b.east - b.west)
  const down = (b.north - lat) / (b.north - b.south)
  if (across >= 1 || down < 0 || down >= 1) return null
  return {
    x: Math.floor(across * grid.width_px),
    y: Math.floor(down * grid.height_px),
  }
}

const POINTS = [
  'N',
  'NNE',
  'NE',
  'ENE',
  'E',
  'ESE',
  'SE',
  'SSE',
  'S',
  'SSW',
  'SW',
  'WSW',
  'W',
  'WNW',
  'NW',
  'NNW',
]

/** "WNW" for 292.5 degrees. */
export const compass = (deg: number): string =>
  POINTS[Math.round((((deg % 360) + 360) % 360) / 22.5) % 16]

export const FEET_PER_M = 3.28084

/** The reading in words, as a model forecast: "4.5 ft every 9 s from the
 *  ESE". Heights to the half foot, periods to the second. */
export function seaWords(r: SeaReading): string {
  const feet = Math.round(r.heightM * FEET_PER_M * 2) / 2
  return `${feet.toFixed(feet < 10 ? 1 : 0)} ft every ${Math.round(r.periodS)} s from the ${compass(r.fromDeg)}`
}
