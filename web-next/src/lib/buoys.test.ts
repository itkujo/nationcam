import { describe, expect, it } from 'vitest'
import type { Buoy } from '@/lib/buoys'
import {
  BUOY_MILES,
  buoysNear,
  fetchBuoys,
  measuredLine,
  nearestWith,
  waterWords,
  waveWords,
  windWords,
} from '@/lib/buoys'
import { WEATHER_ORIGIN } from '@/lib/baseMap'

// Santa Cruz, and three buoys of the recorded NDBC file (weather/buoys/testdata).
const santaCruz = { lat: 36.9741, lng: -122.0308 }
const at = Date.parse('2026-12-22T07:10:00Z')
const monterey: Buoy = {
  id: '46042',
  name: 'MONTEREY - 27NM WNW of Monterey, CA',
  lat: 36.787,
  lon: -122.408,
  time: '2026-12-22T06:40:00Z',
  wind_mph: 31.3,
  gust_mph: 40.3,
  wind_from_deg: 340,
  wind_from: 'NNW',
  water_temp_f: 64.9,
}
const canyon: Buoy = {
  id: '46236',
  lat: 36.759,
  lon: -121.95,
  time: '2026-12-22T06:30:00Z',
  wave_height_ft: 11.5,
  wave_period_s: 13,
  wave_from_deg: 291,
  wave_from: 'WNW',
}
const farAway: Buoy = { ...canyon, id: '42040', lat: 29.2, lon: -88.2 }

describe('buoys near a site', () => {
  it('keeps those within 100 miles, nearest first', () => {
    const near = buoysNear([monterey, farAway, canyon], santaCruz, at)
    expect(near.map((b) => b.id)).toEqual(['46236', '46042'])
    expect(Math.round(near[0].miles)).toBe(16)
    expect(Math.round(near[1].miles)).toBe(25)
    expect(near.every((b) => b.miles <= BUOY_MILES)).toBe(true)
  })

  it('drops a reading older than two hours', () => {
    expect(
      buoysNear([monterey], santaCruz, Date.parse('2026-12-22T08:40:00Z')),
    ).toHaveLength(1)
    expect(
      buoysNear([monterey], santaCruz, Date.parse('2026-12-22T08:41:00Z')),
    ).toHaveLength(0)
    expect(
      buoysNear([{ ...monterey, time: 'yesterday' }], santaCruz, at),
    ).toHaveLength(0)
  })

  it('an inland site has none', () => {
    expect(
      buoysNear([monterey, canyon, farAway], { lat: 39.74, lng: -104.99 }, at),
    ).toEqual([])
  })

  it('the nearest that measured what the view shows', () => {
    const near = buoysNear([monterey, canyon], santaCruz, at)
    expect(nearestWith(near, 'waves')?.id).toBe('46236')
    // The nearest buoy reported no wind: the next one that did.
    expect(nearestWith(near, 'wind')?.id).toBe('46042')
    expect(nearestWith(buoysNear([canyon], santaCruz, at), 'wind')).toBeNull()
  })
})

describe('words', () => {
  it('say only what was measured, coming from', () => {
    expect(waveWords(canyon)).toBe('11.5 ft every 13 s from the WNW')
    expect(windWords(monterey)).toBe('31 mph from the NNW, gusts 40 mph')
    expect(waterWords(monterey)).toBe('64.9 °F')
    // Absent is never zero.
    expect(waveWords(monterey)).toBeNull()
    expect(windWords(canyon)).toBeNull()
    expect(waterWords(canyon)).toBeNull()
    expect(waveWords({ ...canyon, wave_period_s: undefined })).toBe(
      '11.5 ft from the WNW',
    )
    expect(waveWords({ ...canyon, wave_height_ft: 0 })).toBe(
      '0.0 ft every 13 s from the WNW',
    )
    expect(
      windWords({ ...monterey, gust_mph: undefined, wind_from: undefined }),
    ).toBe('31 mph')
  })

  it('the line under the map names the buoy, its distance and its time with the zone', () => {
    const [b] = buoysNear([canyon], santaCruz, at)
    expect(measuredLine(b, 'waves', 'America/Los_Angeles')).toBe(
      'Measured at buoy 46236, 16 mi from the site, Dec 21, 10:30 PM PST: 11.5 ft every 13 s from the WNW',
    )
    const [m] = buoysNear([monterey], { lat: 36.787, lng: -122.408 }, at)
    expect(measuredLine(m, 'wind', 'America/Los_Angeles')).toBe(
      'Measured at buoy 46042, at the site, Dec 21, 10:40 PM PST: 31 mph from the NNW, gusts 40 mph',
    )
  })
})

describe('fetchBuoys', () => {
  const answer = (status: number, body: unknown) => (url: string) => {
    expect(url).toBe(`${WEATHER_ORIGIN}/buoys/now`)
    return Promise.resolve(new Response(JSON.stringify(body), { status }))
  }
  it('reads the list', async () => {
    expect(await fetchBuoys(answer(200, { data: [canyon] }))).toEqual([canyon])
  })
  it('throws for none (503), an older service (404) or no list', async () => {
    await expect(fetchBuoys(answer(503, {}))).rejects.toThrow()
    await expect(fetchBuoys(answer(404, {}))).rejects.toThrow()
    await expect(fetchBuoys(answer(200, {}))).rejects.toThrow()
  })
})
