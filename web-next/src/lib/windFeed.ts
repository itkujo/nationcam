import type { WeatherFetch } from '@/lib/baseMap'
import type { WindGrid } from '@/lib/wind'
import { WEATHER_ORIGIN } from '@/lib/baseMap'
import { NO_WIND, WIND_ZERO } from '@/lib/wind'

/** The wind of now, from our weather service (DAN-652): which model's picture
 *  there is, for what time, and how to read it (AGENTS.md, "Wind"). */
export interface WindNow {
  /** Names these very pixels. */
  id: string
  /** The model: HRRR or GFS. */
  source: string
  /** The time the forecast is for. */
  valid: string
  /** Past this it is no longer the wind of now. */
  good_until: string
  /** Corners around the area where every place has a value, [longitude,
   *  latitude], longitudes from 0 to 360. */
  outline: Array<[number, number]>
  grid: WindGrid
}

/** What `GET /wind/now` answers. */
interface WindAnswer {
  data: Array<Omit<WindNow, 'grid'> & { grid: Omit<WindGrid, 'step_ms'> }>
  values: {
    no_value: number
    step_ms: number
    planes: Array<{ name: string; zero: number }>
  }
}

/** The pictures there are, the better model first. Throws when there is none
 *  for now (503), or the service is older than the wind (404). */
export async function fetchWind(ask: WeatherFetch): Promise<Array<WindNow>> {
  const res = await ask(
    `${WEATHER_ORIGIN}/wind/now`,
    AbortSignal.timeout(15_000),
  )
  if (!res.ok) throw new Error(`wind: ${res.status}`)
  const { data, values } = (await res.json()) as WindAnswer
  const [u, v] = values.planes
  // What the layers' sums are made for.
  if (
    values.no_value !== NO_WIND ||
    u.name !== 'u' ||
    v.name !== 'v' ||
    u.zero !== WIND_ZERO ||
    v.zero !== WIND_ZERO
  )
    throw new Error('wind: pictures this page cannot read')
  return data.map((w) => ({
    ...w,
    grid: { ...w.grid, step_ms: values.step_ms },
  }))
}

/** The picture itself. */
export async function fetchWindPicture(
  ask: WeatherFetch,
  wind: WindNow,
  signal?: AbortSignal,
): Promise<Blob> {
  const res = await ask(
    `${WEATHER_ORIGIN}/wind/pictures/${encodeURIComponent(wind.id)}`,
    signal,
  )
  if (!res.ok) throw new Error(`wind picture: ${res.status}`)
  return res.blob()
}

/** Still the wind of now at `now` (milliseconds)? */
export const isCurrent = (wind: WindNow, now: number): boolean =>
  now < Date.parse(wind.good_until)

/** The first model that has the site inside its area and is still current. */
export function windFor(
  list: Array<WindNow>,
  site: { lat: number; lng: number },
  now: number,
): WindNow | null {
  return (
    list.find((w) => isCurrent(w, now) && surrounds(w.outline, site)) ?? null
  )
}

/** Whether an outline has the place inside: then it has an odd number of its
 *  edges to the north. */
function surrounds(
  outline: WindNow['outline'],
  { lat, lng }: { lat: number; lng: number },
): boolean {
  const x = (lng + 360) % 360
  let inside = false
  outline.forEach(([ax, ay], i) => {
    const [bx, by] = outline[(i + 1) % outline.length]
    if (ax > x !== bx > x && lat < ay + ((by - ay) * (x - ax)) / (bx - ax))
      inside = !inside
  })
  return inside
}
