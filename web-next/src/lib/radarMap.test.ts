import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import {
  FADE_MS,
  REST_MS,
  areaMesh,
  legendGradient,
  loopAt,
  mercator,
  placeAt,
  quietValue,
  radarColor,
  radarPalette,
  ringShapes,
  viewAround,
} from '@/lib/radarMap'

// The API's own scale, read from its source, so this stays about the colours
// people see.
const scale = [
  ...readFileSync('../api/internal/radar/mapview.go', 'utf8').matchAll(
    /\{(\d+), "(#[0-9a-f]{6})", ([\d.]+)\}/g,
  ),
].map((m) => ({ dbz: Number(m[1]), color: m[2], opacity: Number(m[3]) }))
const grid = { floor_dbz: -32, step_dbz: 0.5 }
const valueOf = (dbz: number) => (dbz - grid.floor_dbz) / grid.step_dbz

const hex = ([r, g, b]: ReadonlyArray<number>) =>
  '#' +
  [r, g, b].map((v) => Math.round(v).toString(16).padStart(2, '0')).join('')

describe('the colours', () => {
  it('reads the whole scale of the API', () => {
    expect(scale.length).toBe(14)
    expect(scale[0]).toEqual({ dbz: 5, color: '#3d6f96', opacity: 0 })
  })

  it('gives each mark its own colour and blends between marks', () => {
    for (const s of scale.slice(1)) {
      const c = radarColor(scale, s.dbz)
      expect(hex(c)).toBe(s.color)
      expect(c[3]).toBeCloseTo(s.opacity)
    }
    const [a, b] = [radarColor(scale, 40), radarColor(scale, 45)]
    const mid = radarColor(scale, 42.5)
    for (const i of [0, 1, 2, 3]) expect(mid[i]).toBeCloseTo((a[i] + b[i]) / 2)
  })

  it('draws nothing for no echo, and the last colour past the end', () => {
    for (const dbz of [-32, 0, 5, Number.NaN])
      expect(radarColor(scale, dbz)[3]).toBe(0)
    expect(radarColor(scale, 95)).toEqual(radarColor(scale, 70))
    expect(radarColor([], 40)[3]).toBe(0)
  })

  // What the graphics card paints for a strength is what the legend shows for
  // it: opacity multiplied in on one side, written out on the other.
  it('paints the legend’s colours on the map', () => {
    const palette = radarPalette(scale, grid)
    expect([...palette.slice(0, 4)]).toEqual([0, 0, 0, 0])
    const stops = [
      ...legendGradient(scale).matchAll(
        /rgba\((\d+), (\d+), (\d+), ([\d.]+)\) ([\d.]+)%/g,
      ),
    ].map((m) => m.slice(1).map(Number))
    expect(stops).toHaveLength(scale.length)
    scale.forEach((s, i) => {
      const [r, g, b, a, at] = stops[i]
      expect(at).toBeCloseTo(((s.dbz - 5) / 65) * 100, 1)
      const px = palette.slice(valueOf(s.dbz) * 4, valueOf(s.dbz) * 4 + 4)
      expect([...px]).toEqual([r * a, g * a, b * a, 255 * a].map(Math.round))
    })
    // Heavier is never fainter.
    for (let v = 1; v < 255; v++)
      expect(palette[(v + 1) * 4 + 3]).toBeGreaterThanOrEqual(
        palette[v * 4 + 3],
      )
  })

  it('smooths rain towards the point where drawing starts', () => {
    expect(quietValue(scale, grid)).toBe(valueOf(5))
    expect(quietValue([], grid)).toBe(0)
  })
})

describe('loopAt', () => {
  it('fades from each picture into the next and rests on the newest', () => {
    expect(loopAt(0, 4)).toEqual({ from: 0, to: 1, mix: 0 })
    expect(loopAt(FADE_MS * 1.5, 4)).toEqual({ from: 1, to: 2, mix: 0.5 })
    const end = FADE_MS * 3
    for (const ms of [end, end + REST_MS - 1])
      expect(loopAt(ms, 4)).toEqual({ from: 3, to: 3, mix: 0 })
    expect(loopAt(end + REST_MS, 4)).toEqual({ from: 0, to: 1, mix: 0 })
    expect(loopAt(5000, 1)).toEqual({ from: 0, to: 0, mix: 0 })
    expect(loopAt(5000, 0).from).toBe(0)
  })
})

describe('places on the map', () => {
  const site = { lat: 29.3, lng: -94.8 }
  // The haversine the API uses for strikes.
  const miles = (lng: number, lat: number) => {
    const r = Math.PI / 180
    const h =
      Math.sin(((lat - site.lat) * r) / 2) ** 2 +
      Math.cos(site.lat * r) *
        Math.cos(lat * r) *
        Math.sin(((lng - site.lng) * r) / 2) ** 2
    return 2 * 3958.7613 * Math.asin(Math.sqrt(h))
  }

  it('puts every point of a ring at its distance', () => {
    const { features } = ringShapes(site)
    const lines = features.filter((f) => f.geometry.type === 'LineString')
    expect(lines.map((f) => f.properties.miles)).toEqual([10, 30])
    for (const f of lines)
      for (const [lng, lat] of f.geometry.coordinates as Array<
        [number, number]
      >)
        expect(miles(lng, lat)).toBeCloseTo(f.properties.miles, 6)
    expect(features.filter((f) => f.geometry.type === 'Point').length).toBe(2)
  })

  it('knows its directions', () => {
    const [e] = placeAt(site, 10, 90)
    const [, n] = placeAt(site, 10, 0)
    expect(e).toBeGreaterThan(site.lng)
    expect(n).toBeGreaterThan(site.lat)
    const [w, s, e2, n2] = viewAround(site, 48)
    expect(w).toBeLessThan(site.lng)
    expect(s).toBeLessThan(site.lat)
    expect(e2).toBeGreaterThan(site.lng)
    expect(n2).toBeGreaterThan(site.lat)
  })

  it('lays the picture on the map row by row', () => {
    const b = { south: 26, west: -99, north: 33, east: -90 }
    const rows = 64
    const m = areaMesh(b, rows)
    expect(m).toHaveLength((rows + 1) * 8)
    for (let i = 0; i <= rows; i++) {
      const [x, y, u, v, x2, y2, u2, v2] = m.slice(i * 8, i * 8 + 8)
      const want = mercator(-99, 33 - (7 * i) / rows)
      expect(x).toBeCloseTo(want[0], 6)
      expect(y).toBeCloseTo(want[1], 6)
      expect([u, v, u2, v2]).toEqual([0, i / rows, 1, i / rows])
      expect(x2).toBeCloseTo((180 - 90) / 360, 6)
      expect(y2).toBe(y)
    }
    expect(mercator(0, 0)).toEqual([0.5, 0.5])
  })
})
