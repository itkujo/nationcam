import { readFileSync } from 'node:fs'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { StyleSpecification } from 'maplibre-gl'
import {
  WEATHER_ORIGIN,
  fetchMapStyle,
  overlayBefore,
  resolveStyle,
} from '@/lib/baseMap'

const AT = 'https://weather.nationcam.com/map/style'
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
    const got = await fetchMapStyle()
    expect(fetched).toHaveBeenCalledTimes(1)
    const [url, init] = fetched.mock.calls[0]
    expect(url).toBe(AT)
    expect(init).toMatchObject({ credentials: 'omit' })
    expect(init!.headers).toBeUndefined()
    const base = got.sources.base as { tiles: Array<string> }
    for (const asked of [got.glyphs!, ...base.tiles])
      expect(asked.startsWith(`${WEATHER_ORIGIN}/map/`), asked).toBe(true)
  })

  it('fails when there is no map yet, or no service', async () => {
    vi.stubGlobal('fetch', () =>
      Promise.resolve(new Response('not here yet', { status: 503 })),
    )
    await expect(fetchMapStyle()).rejects.toThrow(/503/)
    vi.stubGlobal('fetch', () => Promise.reject(new TypeError('unreachable')))
    await expect(fetchMapStyle()).rejects.toThrow('unreachable')
  })
})
