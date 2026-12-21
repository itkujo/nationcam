import { describe, expect, it } from 'vitest'
import type { WindNow } from '@/lib/windFeed'
import { fetchWind, fetchWindPicture, windFor } from '@/lib/windFeed'

// As the weather service answers (weather/server_test.go).
const answer = {
  data: [
    {
      id: 'hrrr-2026122116-70d4e633',
      source: 'HRRR',
      run: '2026-12-21T15:00:00Z',
      valid: '2026-12-21T16:00:00Z',
      good_until: '2026-12-21T19:00:00Z',
      outline: [
        [238, 21.6],
        [250, 23.8],
        [262.5, 24.6],
        [275, 23.8],
        [287, 21.6],
        [290.6, 34],
        [297, 47],
        [287, 50.2],
        [262.5, 52.2],
        [238, 50.2],
        [228, 47],
        [234.4, 34],
      ],
      grid: {
        bounds: {
          west: 225.96875,
          south: 20.96875,
          east: 299.96875,
          north: 52.96875,
        },
        width_px: 1184,
        height_px: 512,
      },
    },
    {
      id: 'gfs-2026122116-04ac77bb',
      source: 'GFS',
      run: '2026-12-21T12:00:00Z',
      valid: '2026-12-21T16:00:00Z',
      good_until: '2026-12-22T04:00:00Z',
      outline: [
        [140, -15],
        [299.75, -15],
        [299.75, 75],
        [140, 75],
      ],
      grid: {
        bounds: { west: 139.875, south: -15.125, east: 299.875, north: 75.125 },
        width_px: 640,
        height_px: 361,
      },
    },
  ],
  values: {
    no_value: 0,
    step_ms: 0.5,
    planes: [
      { name: 'u', zero: 128 },
      { name: 'v', zero: 128 },
      { name: 'gust', zero: 1 },
    ],
  },
}
const asked: Array<string> = []
const service = (body: unknown, status?: number) => (url: string) => {
  asked.push(url)
  return Promise.resolve(Response.json(body, { status }))
}
const at = Date.parse('2026-12-21T16:10:00Z')
const name = (list: Array<WindNow>, lat: number, lng: number, now = at) =>
  windFor(list, { lat, lng }, now)?.source

describe('the wind feed', () => {
  it('reads what the weather service says', async () => {
    const list = await fetchWind(service(answer))
    expect(list.map((w) => w.source)).toEqual(['HRRR', 'GFS'])
    expect(list[1].grid).toEqual({ ...answer.data[1].grid, step_ms: 0.5 })
    await fetchWindPicture(service({}), list[0])
    expect(asked).toEqual([
      'https://weather.nationcam.com/wind/now',
      'https://weather.nationcam.com/wind/pictures/hrrr-2026122116-70d4e633',
    ])
  })

  it('is no wind when there is none, or it cannot be read', async () => {
    await expect(fetchWind(service('', 503))).rejects.toThrow('503')
    await expect(fetchWind(service('', 404))).rejects.toThrow('404')
    const other = structuredClone(answer)
    other.values.planes[1].zero = 127
    await expect(fetchWind(service(other))).rejects.toThrow('cannot read')
    const wind = (await fetchWind(service(answer)))[0]
    await expect(fetchWindPicture(service('', 404), wind)).rejects.toThrow()
  })

  it('is HRRR in the lower 48 and GFS elsewhere', async () => {
    const list = await fetchWind(service(answer))
    for (const [place, lat, lng, want] of [
      ['New Orleans', 29.95, -90.07, 'HRRR'],
      ['Key West', 24.55, -81.8, 'HRRR'],
      ['Brownsville', 25.9, -97.5, 'HRRR'],
      ['San Diego', 32.7, -117.2, 'HRRR'],
      ['Cape Flattery', 48.38, -124.7, 'HRRR'],
      ['Northwest Angle', 49.35, -95.1, 'HRRR'],
      ['Madawaska, Maine', 47.36, -68.3, 'HRRR'],
      ['Honolulu', 21.3, -157.86, 'GFS'],
      ['Anchorage', 61.2, -149.9, 'GFS'],
      ['San Juan', 18.45, -66.1, 'GFS'],
      ['Guam', 13.45, 144.8, 'GFS'],
      ['Pago Pago', -14.3, -170.7, 'GFS'],
      ['London', 51.5, -0.1, undefined],
    ] as const)
      expect([place, name(list, lat, lng)]).toEqual([place, want])
  })

  it('never offers one past its time', async () => {
    const list = await fetchWind(service(answer))
    expect(name(list, 30, -90, Date.parse('2026-12-21T19:00:00Z'))).toBe('GFS')
    expect(name(list, 30, -90, Date.parse('2026-12-22T04:00:00Z'))).toBe(
      undefined,
    )
  })
})
