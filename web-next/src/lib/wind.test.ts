import { readFileSync } from 'node:fs'
import { inflateSync } from 'node:zlib'
import { describe, expect, it } from 'vitest'
import type { WindGrid } from '@/lib/wind'
import { mercator } from '@/lib/radarMap'
import {
  MOST_PARTICLES,
  PIXELS_PER_MS,
  crowdedShare,
  particleCount,
  spawnArea,
  windAt,
  windScale,
} from '@/lib/wind'

/** The pixels of a grey 8-bit PNG. */
function greyPng(file: URL) {
  const png = readFileSync(file)
  const width = png.readUInt32BE(16)
  const height = png.readUInt32BE(20)
  expect([...png.subarray(24, 29)]).toEqual([8, 0, 0, 0, 0])
  const parts: Array<Buffer> = []
  for (let at = 8; at < png.length; at += 12 + png.readUInt32BE(at))
    if (png.toString('latin1', at + 4, at + 8) === 'IDAT')
      parts.push(png.subarray(at + 8, at + 8 + png.readUInt32BE(at)))
  const raw = inflateSync(Buffer.concat(parts))
  const out = new Uint8Array(width * height)
  for (let y = 0; y < height; y++) {
    const filter = raw[y * (width + 1)]
    for (let x = 0; x < width; x++) {
      const a = x ? out[y * width + x - 1] : 0
      const b = y ? out[(y - 1) * width + x] : 0
      const c = x && y ? out[(y - 1) * width + x - 1] : 0
      const [pa, pb, pc] = [b - c, a - c, a + b - 2 * c].map(Math.abs)
      const paeth = pa <= pb && pa <= pc ? a : pb <= pc ? b : c
      out[y * width + x] =
        raw[y * (width + 1) + 1 + x] +
        [0, a, b, Math.floor((a + b) / 2), paeth][filter]
    }
  }
  return { width, height, out }
}

// Two by two pixels, a degree each: U on top of V.
const small: WindGrid = {
  bounds: { west: -100, south: 30, east: -98, north: 32 },
  width_px: 2,
  height_px: 2,
  step_ms: 0.5,
}

describe('windAt', () => {
  it('reads U to the east and V to the north, the north on top', () => {
    const bytes = [148, 128, 128, 108, 128, 138, 118, 128]
    expect(windAt(bytes, small, -99.5, 31.5)).toEqual({ u: 10, v: 0 })
    expect(windAt(bytes, small, -98.5, 31.5)).toEqual({ u: 0, v: 5 })
    expect(windAt(bytes, small, -99.5, 30.5)).toEqual({ u: 0, v: -5 })
    expect(windAt(bytes, small, -98.5, 30.5)).toEqual({ u: -10, v: 0 })
    expect(windAt(bytes, small, -99, 31)).toEqual({ u: 0, v: 0 })
  })

  it('never blends "no value" into the wind', () => {
    const bytes = [148, 0, 148, 0, 128, 0, 128, 0]
    // Nearer the values: their wind, unchanged. Nearer the gap: none.
    expect(windAt(bytes, small, -99.1, 31)).toEqual({ u: 10, v: 0 })
    expect(windAt(bytes, small, -98.9, 31)).toBeNull()
    expect(windAt(bytes, small, -98.5, 31)).toBeNull()
  })

  it('has nothing outside the grid', () => {
    const bytes = new Array(8).fill(148)
    for (const [lng, lat] of [
      [-100.1, 31],
      [-97.9, 31],
      [-99, 32.1],
      [-99, 29.9],
    ])
      expect(windAt(bytes, small, lng, lat)).toBeNull()
  })

  it('reads a grid over the date line from either side', () => {
    const pacific = {
      ...small,
      bounds: { west: 179, south: 30, east: 181, north: 32 },
    }
    const bytes = [148, 108, 148, 108, 128, 128, 128, 128]
    expect(windAt(bytes, pacific, 179.5, 31)).toEqual({ u: 10, v: 0 })
    expect(windAt(bytes, pacific, -179.5, 31)).toEqual({ u: -10, v: 0 })
    expect(windAt(bytes, pacific, 180.5, 31)).toEqual({ u: -10, v: 0 })
  })

  // HRRR's analysis for 2026-12-21 07:00 UTC, made by weather/trial/trial.py
  // (`hrrr_592x256.png` of workflow run 50761858784).
  it('reads the recorded sample', () => {
    const file = new URL(
      '../components/weather/windSample.png',
      import.meta.url,
    )
    const { width, height, out } = greyPng(file)
    expect([width, height]).toEqual([592, 256 * 3])
    const grid: WindGrid = {
      bounds: {
        west: -134.0625,
        south: 20.9375,
        east: -60.0625,
        north: 52.9375,
      },
      width_px: 592,
      height_px: 256,
      step_ms: 0.5,
    }
    // Off Oregon it blew hard from the north-west that night. The grid's
    // south-western corner is outside the model.
    const coast = windAt(out, grid, -126, 43)!
    expect(Math.hypot(coast.u, coast.v)).toBeGreaterThan(10)
    expect(coast.u).toBeGreaterThan(0)
    expect(coast.v).toBeLessThan(0)
    expect(windAt(out, grid, -133.9, 21.1)).toBeNull()
  })
})

describe('where particles live', () => {
  it('is the view and a little around it', () => {
    const view = { west: -100, south: 25, east: -90, north: 35 }
    const [x, y, w, h] = spawnArea(view)
    const [left, top] = mercator(-100, 35)
    const [right, bottom] = mercator(-90, 25)
    expect(w).toBeCloseTo((right - left) * 1.1, 12)
    expect(h).toBeCloseTo((bottom - top) * 1.1, 12)
    expect(x + w / 2).toBeCloseTo((left + right) / 2, 12)
    expect(y + h / 2).toBeCloseTo((top + bottom) / 2, 12)
  })

  it('holds as many for a map of the same size, up to a limit', () => {
    expect(particleCount(800, 600)).toBe(2 * particleCount(400, 600))
    expect(particleCount(10_000, 10_000)).toBe(MOST_PARTICLES)
    expect(particleCount(0, 0)).toBe(0)
  })

  it('thins out what a zoom out has crowded', () => {
    expect(crowdedShare(1024, 1024)).toBe(0)
    expect(crowdedShare(1024, 2048)).toBe(0)
    // Half the scale: what filled the view now fills a quarter of it.
    expect(crowdedShare(2048, 1024)).toBe(0.75)
  })
})

it('moves as many pixels at every zoom', () => {
  for (const world of [512, 512 * 2 ** 14])
    expect(10 * windScale(world) * world).toBeCloseTo(10 * PIXELS_PER_MS, 9)
})
