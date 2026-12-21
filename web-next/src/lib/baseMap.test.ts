import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import type { StyleSpecification } from 'maplibre-gl'
import { overlayBefore, resolveStyle } from '@/lib/baseMap'
import { isSitePath } from '@/lib/v1/siteRoutes'

const AT = 'https://nationcam.test/_site/catalogue/map/style'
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
  it('puts every address beside the style, where the site forwards it', () => {
    const got = resolveStyle(style(), AT)
    expect(got.glyphs).toBe(
      'https://nationcam.test/_site/catalogue/map/glyphs/{fontstack}/{range}',
    )
    const base = got.sources.base as { tiles: Array<string> }
    expect(base.tiles).toEqual([
      'https://nationcam.test/_site/catalogue/map/tiles/1f0c9a2e/{z}/{x}/{y}',
    ])
    for (const url of [
      base.tiles[0]
        .replace('{z}', '13')
        .replace('{x}', '1939')
        .replace('{y}', '3398'),
      got
        .glyphs!.replace('{fontstack}', 'noto-sans-regular')
        .replace('{range}', '8192-8447'),
      AT,
    ])
      expect(
        isSitePath('GET', new URL(url).pathname.replace('/_site', '')),
        url,
      ).toBe(true)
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

  it('the API’s own style names a layer to put weather under', () => {
    const own = JSON.parse(
      readFileSync('../api/internal/basemap/style.json', 'utf8'),
    ) as StyleSpecification
    const id = overlayBefore(own)
    expect(own.layers.map((l) => l.id)).toContain(id)
    // Names and highways are drawn over the weather.
    const at = own.layers.findIndex((l) => l.id === id)
    expect(own.layers.findIndex((l) => l.type === 'symbol')).toBeGreaterThan(at)
    expect(overlayBefore(style({ metadata: { x: 1 } }))).toBeUndefined()
  })
})
