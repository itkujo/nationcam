import { describe, expect, it } from 'vitest'
import type { SeaGrid, SwellNow } from '@/lib/swellFeed'
import {
  FILL_CELLS,
  NEAR_MILES,
  compass,
  fetchSwell,
  fillShore,
  seaNear,
  seaWords,
  swellFor,
} from '@/lib/swellFeed'
import {
  CREST,
  PALETTE_FT,
  SWELL_SCALE,
  crestMotion,
  swellGradient,
  swellPalette,
} from '@/lib/swellScale'

// The service's own grid: quarter degrees from 140 E to 60 W, 15 S to 75 N.
const grid: SeaGrid = {
  bounds: { west: 139.875, south: -15.125, east: 299.875, north: 75.125 },
  width_px: 640,
  height_px: 361,
}

/** A picture with no sea anywhere but where `put` says. */
function picture(
  put: Array<{
    lat: number
    lng: number
    bytes: [number, number, number, number]
  }>,
) {
  const { width_px: w, height_px: h } = grid
  const bytes = new Uint8Array(4 * w * h)
  for (const { lat, lng, bytes: b } of put) {
    const x = Math.floor((((lng + 360) % 360) - grid.bounds.west) / 0.25)
    const y = Math.floor((grid.bounds.north - lat) / 0.25)
    b.forEach((v, p) => (bytes[(p * h + y) * w + x] = v))
  }
  return bytes
}

// Byte for height 1.5 m, period 9 s, travelling west (from the east).
const fromEast: [number, number, number, number] = [16, 91, 1, 128]

describe('the sea near a site', () => {
  const galveston = { lat: 29.3, lng: -94.8 }

  it('reads the nearest point with a value', () => {
    const near = seaNear(
      picture([{ lat: 29.0, lng: -94.5, bytes: fromEast }]),
      grid,
      galveston,
    )
    expect(near).not.toBeNull()
    expect(near!.heightM).toBeCloseTo(1.5)
    expect(near!.periodS).toBeCloseTo(9)
    expect(near!.fromDeg).toBeCloseTo(90, 0)
    expect(near!.miles).toBeLessThan(NEAR_MILES)
    expect(seaWords(near!)).toBe('5.0 ft every 9 s from the E')
  })

  it('takes the nearer of two', () => {
    const near = seaNear(
      picture([
        { lat: 29.0, lng: -94.5, bytes: fromEast },
        { lat: 29.25, lng: -94.75, bytes: [31, 141, 128, 255] },
      ]),
      grid,
      galveston,
    )
    expect(near!.heightM).toBeCloseTo(3)
    expect(near!.fromDeg).toBeCloseTo(180, 0) // travels north
  })

  it('offers nothing inland, nor past the miles asked', () => {
    // Denver, and a sea point 45 miles from the site.
    expect(seaNear(picture([]), grid, { lat: 39.7, lng: -105 })).toBeNull()
    expect(
      seaNear(
        picture([{ lat: 29.3, lng: -94.0, bytes: fromEast }]),
        grid,
        galveston,
      ),
    ).toBeNull()
    // Outside the picture altogether.
    expect(seaNear(picture([]), grid, { lat: 51.5, lng: 0 })).toBeNull()
  })

  it('picks a current picture with the site in its box', () => {
    const swell: SwellNow = {
      id: 'gfswave-1',
      source: 'GFS-Wave',
      valid: '2026-12-21T12:00:00Z',
      good_until: '2026-12-22T00:00:00Z',
      grid,
    }
    const noon = Date.parse('2026-12-21T12:00:00Z')
    expect(swellFor([swell], galveston, noon)).toBe(swell)
    expect(swellFor([swell], galveston, noon + 12 * 3600_000)).toBeNull()
    expect(swellFor([swell], { lat: 51.5, lng: 0 }, noon)).toBeNull()
  })
})

describe('reading the feed', () => {
  const asked: Array<string> = []
  const answer =
    (planes: Array<{ name: string; zero: number; step: number }>) =>
    (url: string) => {
      asked.push(url)
      return Promise.resolve(
        Response.json({ data: [{ id: 'x' }], values: { no_value: 0, planes } }),
      )
    }
  const planes = [
    { name: 'height', zero: 1, step: 0.1 },
    { name: 'period', zero: 1, step: 0.1 },
    { name: 'east', zero: 128, step: 0.007874015748031496 },
    { name: 'north', zero: 128, step: 0.007874015748031496 },
  ]

  it('takes pictures it can read', async () => {
    expect(await fetchSwell(answer(planes))).toEqual([{ id: 'x' }])
    expect(asked).toEqual(['https://weather.nationcam.com/swell/now'])
  })

  it('refuses pictures described otherwise, and a service without', async () => {
    await expect(fetchSwell(answer(planes.slice(0, 3)))).rejects.toThrow()
    await expect(
      fetchSwell(answer([planes[1], planes[0], planes[2], planes[3]])),
    ).rejects.toThrow()
    await expect(
      fetchSwell(() => Promise.resolve(new Response('', { status: 404 }))),
    ).rejects.toThrow('404')
  })
})

describe('words', () => {
  it('names sixteen points', () => {
    expect(compass(0)).toBe('N')
    expect(compass(359)).toBe('N')
    expect(compass(292.5)).toBe('WNW')
    expect(compass(-90)).toBe('W')
  })
})

describe('the colours of the sea', () => {
  it('gives the map the legend’s colour for each height', () => {
    const palette = swellPalette()
    for (const { ft, color, opacity } of SWELL_SCALE.slice(1)) {
      const v = Math.round((ft / PALETTE_FT) * 255)
      const [r, g, b, a] = palette.subarray(v * 4, v * 4 + 4)
      expect(Math.abs(a / 255 - opacity)).toBeLessThan(0.02)
      const hex = [1, 3, 5].map((i) => parseInt(color.slice(i, i + 2), 16))
      ;[r, g, b].forEach((c, i) =>
        expect(Math.abs((c / a) * 255 - hex[i])).toBeLessThan(6),
      )
    }
    expect(palette[1 * 4 + 3]).toBeGreaterThan(100) // calm water has a colour
    expect(palette[3]).toBe(0) // no value has none
    expect(swellGradient()).toMatch(/^linear-gradient\(to right, rgba\(29, 53/)
  })
})

describe('crests', () => {
  it('go faster and further apart with a longer period', () => {
    const short = crestMotion(5)
    const long = crestMotion(14)
    expect(long.speedPx).toBeGreaterThan(short.speedPx)
    expect(long.spacingPx).toBeGreaterThan(short.spacingPx)
    expect(crestMotion(10).speedPx).toBeCloseTo(
      ((9.81 * 10) / (2 * Math.PI)) * CREST.pxPerMs,
    )
    expect(crestMotion(0)).toEqual(crestMotion(CREST.shortest))
    expect(crestMotion(40)).toEqual(crestMotion(CREST.longest))
  })
})

describe('filling to the shore', () => {
  // A hand-made 9 by 5 picture: the model has sea in its first two columns,
  // land everywhere else. Each plane of a sea point holds its own number.
  const w = 9
  const h = 5
  const small = { width_px: w, height_px: h }
  const sea = (x: number) => x < 2
  const made = () => {
    const bytes = new Uint8Array(4 * w * h)
    for (let y = 0; y < h; y++)
      for (let x = 0; x < w; x++)
        if (sea(x))
          for (let p = 0; p < 4; p++)
            bytes[(p * h + y) * w + x] =
              10 * (y + 1) + x + (100 * (p > 0 ? p : 0)) / 2
    return bytes
  }
  const at = (b: Uint8Array, x: number, y: number, p = 0) =>
    b[(p * h + y) * w + x]

  it('carries the nearest modelled sea two points inland, and no further', () => {
    const bytes = made()
    const filled = fillShore(bytes, small)
    expect(FILL_CELLS).toBe(2)
    for (let y = 0; y < h; y++) {
      // The model's own points are left as they are.
      for (const x of [0, 1]) expect(at(filled, x, y)).toBe(at(bytes, x, y))
      // One and two points in: the nearest sea point straight across.
      for (const x of [2, 3])
        for (let p = 0; p < 4; p++)
          expect(at(filled, x, y, p)).toBe(at(bytes, 1, y, p))
      // Three and more: clear.
      for (let x = 4; x < w; x++)
        for (let p = 0; p < 4; p++) expect(at(filled, x, y, p)).toBe(0)
    }
    // The picture as it came is not touched: the reading comes from it.
    expect(bytes).toEqual(made())
  })

  it('carries only what the model gave, never a filled point', () => {
    const bytes = new Uint8Array(4 * w * h)
    bytes[2 * w + 0] = 50 // one sea point, at the left edge, row 2
    const filled = fillShore(bytes, small)
    const reached: Array<string> = []
    for (let y = 0; y < h; y++)
      for (let x = 0; x < w; x++)
        if (at(filled, x, y)) reached.push(`${x},${y}`)
    // Within two points of it, by distance: a round patch, not a square.
    expect(reached.sort()).toEqual(
      ['0,0', '0,1', '0,2', '0,3', '0,4', '1,1', '1,2', '1,3', '2,2'].sort(),
    )
  })

  it('leaves water the model does not cover clear', () => {
    // No sea anywhere (a lake, a bay the model lacks): nothing is drawn.
    const none = new Uint8Array(4 * w * h)
    expect(fillShore(none, small)).toEqual(none)
  })

  it('leaves the picture the reading comes from as it was', () => {
    // Galveston's sea one point offshore; a site 3 points inland still sees
    // the model's own point, at the same distance, through the picture as it came.
    const bytes = picture([{ lat: 29.1, lng: -94.6, bytes: fromEast }])
    const inland = { lat: 29.1, lng: -94.6 + 0.25 * 3 }
    const before = seaNear(bytes, grid, inland)
    fillShore(bytes, grid)
    expect(seaNear(bytes, grid, inland)).toEqual(before)
  })
})
