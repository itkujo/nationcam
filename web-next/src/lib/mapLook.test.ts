import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import type { StyleSpecification } from 'maplibre-gl'
import type { LookChange } from '@/lib/mapLook'
import { applyLook, mapLook } from '@/lib/mapLook'

// The style the weather service serves (its addresses do not matter here).
const style = JSON.parse(
  readFileSync('../weather/basemap/style.json', 'utf8'),
) as StyleSpecification
const order = (id: string | undefined) =>
  style.layers.findIndex((l) => l.id === id)
const set = (changes: Array<LookChange>, layer: string, property: string) =>
  changes.find((c) => c.layer === layer && c.property === property)

describe('mapLook', () => {
  it('leaves the radar exactly as the style has it', () => {
    expect(mapLook(style, 'radar')).toEqual({
      before: 'road-highway',
      changes: [],
    })
  })

  it('puts wind under the coast, the main roads, borders and names', () => {
    const { before, changes } = mapLook(style, 'wind')
    expect(before).toBe('coast')
    for (const id of [
      'coast',
      'road-major',
      'road-highway',
      'boundary-region',
      'boundary-country',
      'label-city',
    ])
      expect(order(id)).toBeGreaterThanOrEqual(order(before))
    expect(set(changes, 'coast', 'visibility')).toMatchObject({
      value: 'visible',
      was: 'none',
    })
    expect(set(changes, 'road-major', 'line-color')).toMatchObject({
      was: '#46505f',
    })
    // The water stays under the wind as it is.
    expect(changes.some((c) => c.layer === 'water')).toBe(false)
  })

  it('gives every name a bright face and a dark edge', () => {
    const { changes } = mapLook(style, 'wind')
    const names = style.layers.filter((l) => l.type === 'symbol')
    expect(names.length).toBeGreaterThan(5)
    for (const l of names) {
      expect(set(changes, l.id, 'text-color')?.value).toBe('#f4f6f9')
      expect(set(changes, l.id, 'text-halo-color')?.value).toBe('#05070a')
      expect(set(changes, l.id, 'text-color')?.was).toBe(
        (l.paint as Record<string, unknown>)['text-color'],
      )
    }
  })

  it('puts swell under the land, which cuts it off at the shore', () => {
    const { before, changes } = mapLook(style, 'swell')
    expect(before).toBe('earth')
    expect(order('earth')).toBeLessThan(order('water'))
    // Not half see-through: the water's own squares overlap.
    expect(set(changes, 'water', 'fill-opacity')).toMatchObject({
      value: 0,
      was: undefined,
    })
    expect(set(changes, 'coast', 'visibility')?.value).toBe('visible')
    // Marine sanctuaries are land use drawn over the sea: no tint of the land
    // may cover the waves.
    for (const id of ['landuse', 'landcover'])
      expect(set(changes, id, 'fill-opacity')?.value).toBe(0)
    expect(
      mapLook(style, 'wind').changes.some((c) => c.layer === 'landuse'),
    ).toBe(false)
  })

  it('falls back to the plain place in a style without the look', () => {
    const bare = { ...style, metadata: { 'nationcam:overlay-before': 'rail' } }
    expect(mapLook(bare, 'swell')).toEqual({ before: 'rail', changes: [] })
    const odd = {
      ...style,
      metadata: {
        'nationcam:model': {
          before: { wind: 'nothing' },
          lines: { nothing: { 'line-color': '#fff' } },
        },
      },
    }
    expect(mapLook(odd, 'wind').before).toBeUndefined()
    expect(
      mapLook(odd, 'wind').changes.some((c) => c.layer === 'nothing'),
    ).toBe(false)
  })
})

describe('applyLook', () => {
  it('sets a look and puts the style back', () => {
    const calls: Array<string> = []
    const m = {
      setPaintProperty: (l: string, p: string, v: unknown) =>
        calls.push(`paint ${l} ${p} ${String(v)}`),
      setLayoutProperty: (l: string, p: string, v: unknown) =>
        calls.push(`layout ${l} ${p} ${String(v)}`),
    }
    const changes: Array<LookChange> = [
      { layer: 'coast', property: 'visibility', value: 'visible', was: 'none' },
      { layer: 'water', property: 'fill-opacity', value: 0.3, was: undefined },
    ]
    applyLook(m as never, changes)
    applyLook(m as never, changes, true)
    expect(calls).toEqual([
      'layout coast visibility visible',
      'paint water fill-opacity 0.3',
      'layout coast visibility none',
      'paint water fill-opacity undefined',
    ])
  })
})
