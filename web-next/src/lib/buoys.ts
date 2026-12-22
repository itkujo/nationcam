import type { WeatherFetch } from '@/lib/baseMap'
import { WEATHER_ORIGIN } from '@/lib/baseMap'
import { distanceMi } from '@/lib/swellFeed'
import { formatAt } from '@/lib/siteHistory'

/**
 * What NOAA's buoys measured last (DAN-661), from our weather service: one
 * list for everyone, the page picks the buoys near its site. Measurements,
 * never a model: every word here says "measured", which buoy and when.
 * Units are the service's: feet, seconds, mph, degrees Fahrenheit, and
 * directions the wind and waves come FROM. A value the buoy did not report is
 * absent.
 */
export interface Buoy {
  id: string
  name?: string
  lat: number
  lon: number
  /** When it measured every value below. */
  time: string
  wave_height_ft?: number
  wave_period_s?: number
  wave_from_deg?: number
  /** "WNW" */
  wave_from?: string
  wind_mph?: number
  gust_mph?: number
  wind_from_deg?: number
  wind_from?: string
  water_temp_f?: number
}

/** A buoy within this many miles of a site is drawn on its map. */
export const BUOY_MILES = 100

/** No buoy reading is older than this (the service drops them; so does the
 *  page, should a list outlive its time). */
const MAX_AGE_MS = 2 * 60 * 60_000

/** Every buoy with a recent reading. Throws when there is none (503) or the
 *  service is older than the buoys (404): the map then draws none. */
export async function fetchBuoys(ask: WeatherFetch): Promise<Array<Buoy>> {
  const res = await ask(
    `${WEATHER_ORIGIN}/buoys/now`,
    AbortSignal.timeout(15_000),
  )
  if (!res.ok) throw new Error(`buoys: ${res.status}`)
  const { data } = (await res.json()) as { data?: Array<Buoy> }
  if (!Array.isArray(data)) throw new Error('buoys: no list')
  return data
}

export interface NearBuoy extends Buoy {
  miles: number
}

/** The buoys within `BUOY_MILES` of the site with a reading of the last two
 *  hours at `now`, nearest first. */
export function buoysNear(
  list: Array<Buoy>,
  site: { lat: number; lng: number },
  now: number,
): Array<NearBuoy> {
  const out: Array<NearBuoy> = []
  for (const b of list) {
    const at = Date.parse(b.time)
    if (!(now - at <= MAX_AGE_MS)) continue
    const miles = distanceMi(site.lat, site.lng, b.lat, b.lon)
    if (miles <= BUOY_MILES) out.push({ ...b, miles })
  }
  return out.sort((a, b) => a.miles - b.miles || a.id.localeCompare(b.id))
}

/** What a view of the map compares: the waves on Swell, the wind on Wind. */
export type Measured = 'waves' | 'wind'

/** The nearest buoy that measured what the view shows. */
export function nearestWith(
  near: Array<NearBuoy>,
  what: Measured,
): NearBuoy | null {
  return (
    near.find((b) =>
      what === 'waves'
        ? b.wave_height_ft !== undefined
        : b.wind_mph !== undefined,
    ) ?? null
  )
}

/** A measured height as the buoy gave it, to the tenth of a foot. */
function feet(ft: number): string {
  return `${ft.toFixed(1)} ft`
}

/** "9.2 ft every 14 s from the WNW"; null when no height was measured. */
export function waveWords(b: Buoy): string | null {
  if (b.wave_height_ft === undefined) return null
  let s = feet(b.wave_height_ft)
  if (b.wave_period_s !== undefined)
    s += ` every ${Math.round(b.wave_period_s)} s`
  if (b.wave_from) s += ` from the ${b.wave_from}`
  return s
}

/** "18 mph from the NNW, gusts 24 mph"; null when no wind was measured. */
export function windWords(b: Buoy): string | null {
  if (b.wind_mph === undefined) return null
  let s = `${Math.round(b.wind_mph)} mph`
  if (b.wind_from) s += ` from the ${b.wind_from}`
  if (b.gust_mph !== undefined) s += `, gusts ${Math.round(b.gust_mph)} mph`
  return s
}

/** "64.9 °F"; null when not measured. */
export function waterWords(b: Buoy): string | null {
  return b.water_temp_f === undefined ? null : `${b.water_temp_f.toFixed(1)} °F`
}

/** "27 mi from the site"; a buoy at the site is "at the site". */
export function milesWords(miles: number): string {
  return miles < 1 ? 'at the site' : `${Math.round(miles)} mi from the site`
}

/** The line under the map: "Measured at buoy 46042, 27 mi from the site,
 *  Dec 22, 5:40 PM PST: 9.0 ft every 14 s from the WNW". */
export function measuredLine(b: NearBuoy, what: Measured, zone: string) {
  const value = what === 'waves' ? waveWords(b) : windWords(b)
  return `Measured at buoy ${b.id}, ${milesWords(b.miles)}, ${formatAt(b.time, zone)}: ${value}`
}
