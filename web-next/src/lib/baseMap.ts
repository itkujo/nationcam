import type { RequestTransformFunction, StyleSpecification } from 'maplibre-gl'
import type { WeatherPass } from '@/lib/types'

/** NationCam's own base map (DAN-646), for any page that draws a map. The
 *  style, tiles and letters all come from our weather service (`weather/` in
 *  the repository): nobody else is asked, so nobody else learns where someone
 *  is looking. */

/** The weather service's address, the one host besides the page's own that a
 *  map may ask. `VITE_WEATHER_ORIGIN` is for development only (a service run
 *  locally); no deploy sets it. */
export const WEATHER_ORIGIN: string =
  import.meta.env.VITE_WEATHER_ORIGIN || 'https://weather.nationcam.com'

/** The credit OpenStreetMap's licence asks for, on or beside every map. */
export const MAP_CREDIT = {
  label: '© OpenStreetMap',
  href: 'https://www.openstreetmap.org/copyright',
}

/** Asks the weather service for one of its addresses. */
export type WeatherFetch = (
  url: string,
  signal?: AbortSignal,
) => Promise<Response>

/** A pass is replaced this long before it runs out. */
const RENEW_BEFORE_S = 60
/** How long to go without asking again when the API gave no pass. */
const NO_PASS_S = 60

/**
 * `fetch` for the weather service (DAN-650), for whatever a page draws from
 * it. Each request carries the pass in hand, in a header so that addresses
 * stay the same and the browser keeps the files. A pass about to run out is
 * replaced first; one that is refused (401) is replaced and the request made
 * once more, and what comes back then is the answer. `mint` gets a pass from
 * our API, or null when there is none: the service is then asked without one.
 * Nothing else goes along: no cookie, no token, no location.
 */
export function weatherFetcher(
  mint: () => Promise<WeatherPass | null>,
): WeatherFetch {
  interface Held {
    headers: Record<string, string>
    until: number
  }
  let held: Held | undefined
  // One request to the API, however many tiles wait for it.
  let minting: Promise<Held> | undefined

  const renew = async (): Promise<Held> => {
    const asked = Date.now()
    const got = await mint().catch(() => null)
    const good = got ? got.ttl_seconds - RENEW_BEFORE_S : NO_PASS_S
    held = {
      headers: got ? { [got.header]: got.pass } : {},
      until: asked + good * 1000,
    }
    minting = undefined
    return held
  }
  const pass = async (refused?: Held): Promise<Held> =>
    held && held !== refused && Date.now() < held.until
      ? held
      : (minting ??= renew())

  return async (url, signal) => {
    if (!url.startsWith(`${WEATHER_ORIGIN}/`))
      throw new Error('base map: a pass is for our weather service alone')
    const ask = ({ headers }: Held) =>
      fetch(url, { credentials: 'omit', headers, signal })
    const used = await pass()
    const res = await ask(used)
    return res.status === 401 ? ask(await pass(used)) : res
  }
}

/** The name the map library knows our weather service by (`viaFetcher`). */
export const WEATHER_PROTOCOL = 'nc-weather'

/** The map library's request hook: what is for the weather service goes to
 *  the function registered for `WEATHER_PROTOCOL`, which can renew a pass and
 *  ask again, as the library itself cannot. */
export const viaFetcher: RequestTransformFunction = (url) =>
  url.startsWith(`${WEATHER_ORIGIN}/`)
    ? { url: `${WEATHER_PROTOCOL}:/${url.slice(WEATHER_ORIGIN.length)}` }
    : undefined

/** The address `viaFetcher` was given. */
export const fromFetcher = (url: string): string =>
  WEATHER_ORIGIN + url.slice(`${WEATHER_PROTOCOL}:/`.length)

/** The service will not serve this page, a new pass or not. */
export const isRefusal = (status: number): boolean =>
  status === 401 || status === 403

/**
 * The base map's style, its addresses made whole. Throws when the service
 * cannot be reached, refuses, or has no map yet (503), and the page shows its
 * fallback.
 */
export async function fetchMapStyle(
  ask: WeatherFetch,
): Promise<StyleSpecification> {
  const url = `${WEATHER_ORIGIN}/map/style`
  const res = await ask(url, AbortSignal.timeout(15_000))
  if (!res.ok) throw new Error(`base map: ${res.status}`)
  return resolveStyle((await res.json()) as StyleSpecification, url)
}

/** The base map's layer that weather goes under, so that highways, borders
 *  and names stay readable over it. */
export function overlayBefore(style: StyleSpecification): string | undefined {
  const id = (style.metadata as Record<string, unknown> | undefined)?.[
    'nationcam:overlay-before'
  ]
  return style.layers.some((l) => l.id === id) ? (id as string) : undefined
}

/**
 * The style with its addresses made whole, which the map library needs.
 * `styleUrl` is where the style itself was read. An address that is not
 * relative, or a source that is not plain tiles, would let the browser ask
 * someone else: it throws, and the page shows its fallback.
 */
export function resolveStyle(
  style: StyleSpecification,
  styleUrl: string,
): StyleSpecification {
  const dir = styleUrl.slice(0, styleUrl.lastIndexOf('/') + 1)
  const whole = (path: string | undefined): string => {
    if (!path || !/^[a-z][a-z0-9-]*\/[^:\\]*$/.test(path) || /\.\./.test(path))
      throw new Error('base map: an address in the style is not our own')
    return dir + path
  }
  const sources: StyleSpecification['sources'] = {}
  for (const [name, source] of Object.entries(style.sources)) {
    if (source.type !== 'vector' || source.url || !source.tiles)
      throw new Error('base map: a source in the style is not our own')
    sources[name] = { ...source, tiles: source.tiles.map(whole) }
  }
  if (style.sprite) throw new Error('base map: the style has a sprite')
  return { ...style, glyphs: whole(style.glyphs), sources }
}
