import { readFileSync } from 'node:fs'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { StyleSpecification } from 'maplibre-gl'
import type { WeatherPass } from '@/lib/types'
import {
  WEATHER_ORIGIN,
  WEATHER_PROTOCOL,
  fetchMapStyle,
  fromFetcher,
  isRefusal,
  overlayBefore,
  resolveStyle,
  viaFetcher,
  weatherFetcher,
} from '@/lib/baseMap'

const AT = 'https://weather.nationcam.com/map/style'
const noPass = () => weatherFetcher(() => Promise.resolve(null))
const style = (change: object = {}) =>
  ({
    version: 8,
    glyphs: 'glyphs/{fontstack}/{range}',
    sources: {
      base: { type: 'vector', tiles: ['tiles/1f0c9a2e/{z}/{x}/{y}'] },
    },
    layers: [],
    ...change,
  }) as unknown as StyleSpecification

describe('resolveStyle', () => {
  it('puts every address beside the style', () => {
    const got = resolveStyle(style(), AT)
    expect(got.glyphs).toBe(
      'https://weather.nationcam.com/map/glyphs/{fontstack}/{range}',
    )
    expect((got.sources.base as { tiles: Array<string> }).tiles).toEqual([
      'https://weather.nationcam.com/map/tiles/1f0c9a2e/{z}/{x}/{y}',
    ])
  })

  // Whoever is asked for tiles learns where the site is.
  it('refuses a style that would ask anyone else', () => {
    const tiles = (...t: Array<string>) =>
      style({ sources: { base: { type: 'vector', tiles: t } } })
    for (const bad of [
      tiles('https://tiles.example/{z}/{x}/{y}'),
      tiles('//tiles.example/{z}/{x}/{y}'),
      tiles('/api/{z}/{x}/{y}'),
      tiles('tiles/../../../x/{z}'),
      tiles('tiles\\..\\{z}'),
      tiles('tiles/{z}/{x}/{y}', 'https://tiles.example/{z}/{x}/{y}'),
      style({ glyphs: 'https://fonts.example/{fontstack}/{range}' }),
      style({ glyphs: undefined }),
      style({ sprite: 'https://sprites.example/x' }),
      style({ sprite: 'sprites/x' }),
      style({
        sources: { base: { type: 'vector', url: 'https://tiles.example' } },
      }),
      style({ sources: { base: { type: 'raster', tiles: ['tiles/{z}'] } } }),
    ])
      expect(() => resolveStyle(bad, AT)).toThrow(/base map/)
  })

  it('our own style names a layer to put weather under', () => {
    const own = JSON.parse(
      readFileSync('../weather/basemap/style.json', 'utf8'),
    ) as StyleSpecification
    const id = overlayBefore(own)
    expect(own.layers.map((l) => l.id)).toContain(id)
    // Names and highways are drawn over the weather.
    const at = own.layers.findIndex((l) => l.id === id)
    expect(own.layers.findIndex((l) => l.type === 'symbol')).toBeGreaterThan(at)
    expect(overlayBefore(style({ metadata: { x: 1 } }))).toBeUndefined()
  })
})

describe('fetchMapStyle', () => {
  afterEach(() => vi.unstubAllGlobals())

  // The rule of this map: the page's own address and this one host, nothing
  // else. The service answers our pages alone (`pages` in weather/server.go).
  it('asks our weather service and says nothing about who asks', async () => {
    expect(WEATHER_ORIGIN).toBe('https://weather.nationcam.com')
    const fetched = vi.fn((..._: Parameters<typeof fetch>) =>
      Promise.resolve(Response.json(style())),
    )
    vi.stubGlobal('fetch', fetched)
    const got = await fetchMapStyle(noPass())
    expect(fetched).toHaveBeenCalledTimes(1)
    const [url, init] = fetched.mock.calls[0]
    expect(url).toBe(AT)
    expect(init).toMatchObject({ credentials: 'omit' })
    expect(init!.headers).toEqual({})
    const base = got.sources.base as { tiles: Array<string> }
    for (const asked of [got.glyphs!, ...base.tiles])
      expect(asked.startsWith(`${WEATHER_ORIGIN}/map/`), asked).toBe(true)
  })

  it('fails when there is no map yet, or no service', async () => {
    vi.stubGlobal('fetch', () =>
      Promise.resolve(new Response('not here yet', { status: 503 })),
    )
    await expect(fetchMapStyle(noPass())).rejects.toThrow(/503/)
    vi.stubGlobal('fetch', () => Promise.reject(new TypeError('unreachable')))
    await expect(fetchMapStyle(noPass())).rejects.toThrow('unreachable')
  })

  it('fails when we stay refused', async () => {
    vi.stubGlobal('fetch', () =>
      Promise.resolve(new Response('', { status: 401 })),
    )
    await expect(fetchMapStyle(noPass())).rejects.toThrow(/401/)
  })
})

describe('weatherFetcher', () => {
  const TILE = `${WEATHER_ORIGIN}/map/tiles/1f0c9a2e/7/30/53`
  /** The passes the service takes now, and every pass it was shown. */
  let good: Set<string>
  let shown: Array<string | null>
  let minted: number
  const mint = async (): Promise<WeatherPass> => {
    const pass = `pass-${++minted}`
    await Promise.resolve()
    return { pass, header: 'X-Weather-Pass', ttl_seconds: 600 }
  }
  beforeEach(() => {
    vi.useFakeTimers({ now: 0 })
    good = new Set(['pass-1', 'pass-2'])
    shown = []
    minted = 0
    vi.stubGlobal('fetch', (url: string, init: RequestInit) => {
      expect(url).toBe(TILE) // the pass is never in the address
      const pass = new Headers(init.headers).get('X-Weather-Pass')
      shown.push(pass)
      const status = pass && good.has(pass) ? 200 : 401
      return Promise.resolve(new Response('tile', { status }))
    })
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })
  const many = async (ask: ReturnType<typeof weatherFetcher>, n = 5) =>
    (await Promise.all(Array.from({ length: n }, () => ask(TILE)))).map(
      (r) => r.status,
    )

  it('gets one pass for many requests and keeps it until it nears its end', async () => {
    const ask = weatherFetcher(mint)
    expect(await many(ask)).toEqual([200, 200, 200, 200, 200])
    vi.setSystemTime(539_999)
    await many(ask, 1)
    expect(minted).toBe(1)
    vi.setSystemTime(540_000)
    await many(ask, 2)
    expect(minted).toBe(2)
    expect(shown.slice(-3)).toEqual(['pass-1', 'pass-2', 'pass-2'])
  })

  it('gets one new pass when refused, and asks again', async () => {
    const ask = weatherFetcher(mint)
    await many(ask, 1)
    good.delete('pass-1')
    expect(await many(ask)).toEqual([200, 200, 200, 200, 200])
    expect(minted).toBe(2)
    expect(shown.filter((p) => p === 'pass-2')).toHaveLength(5)
  })

  it('gives the refusal back when a new pass is refused too', async () => {
    good.clear()
    const [status, ...rest] = await many(weatherFetcher(mint), 1)
    expect([status, rest.length, shown.length]).toEqual([401, 0, 2])
    expect([401, 403].every(isRefusal)).toBe(true)
    expect([200, 404, 429, 500, 503].some(isRefusal)).toBe(false)
  })

  it('asks without a pass when there is none, and does not nag for one', async () => {
    vi.stubGlobal('fetch', (_: string, init: RequestInit) => {
      shown.push(new Headers(init.headers).get('X-Weather-Pass'))
      return Promise.resolve(new Response('tile'))
    })
    for (const none of [
      () => Promise.resolve(null),
      () => Promise.reject(new Error('down')),
    ]) {
      const asked = vi.fn(none)
      const ask = weatherFetcher(asked)
      expect(await many(ask)).toEqual([200, 200, 200, 200, 200])
      expect(await many(ask, 1)).toEqual([200])
      expect(asked).toHaveBeenCalledTimes(1)
      vi.setSystemTime(Date.now() + 60_000)
      await many(ask, 1)
      expect(asked).toHaveBeenCalledTimes(2)
    }
    expect(shown.every((p) => p === null)).toBe(true)
  })

  it('shows a pass to nobody else', async () => {
    const ask = weatherFetcher(mint)
    for (const url of [
      'https://tiles.example/1',
      `${WEATHER_ORIGIN}.evil.example/map/style`,
      '/api/v1/x',
    ])
      await expect(ask(url)).rejects.toThrow(/our weather service alone/)
    expect(shown).toEqual([])
  })

  it('the request hook hands over the weather service and nothing else', () => {
    const params = viaFetcher(TILE, 'Tile') as { url: string }
    expect(params.url).toBe('nc-weather://map/tiles/1f0c9a2e/7/30/53')
    expect(params.url.split('://')[0]).toBe(WEATHER_PROTOCOL)
    expect(fromFetcher(params.url)).toBe(TILE)
    expect(viaFetcher('https://nationcam.com/x', 'Tile')).toBeUndefined()
    expect(
      viaFetcher(`${WEATHER_ORIGIN}.evil.example/x`, 'Tile'),
    ).toBeUndefined()
  })
})
