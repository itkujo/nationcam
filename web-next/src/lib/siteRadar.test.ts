import { describe, expect, it } from 'vitest'
import {
  HOLD_MS,
  STEP_MS,
  loopProgress,
  nextFrame,
  radarRings,
  wantedFrames,
} from './siteRadar'

const frame = (n: number) => ({
  time: `2026-12-20T1${n}:00:00Z`,
  url: `/api/v1/locations/7/radar/frames/${n}.png`,
})
const three = [frame(0), frame(1), frame(2)]

describe('the radar loop', () => {
  it('fetches the newest picture, and the hour only to play it', () => {
    expect(wantedFrames(three, false)).toEqual([three[2].url])
    expect(wantedFrames(three, true)).toEqual(three.map((f) => f.url))
    expect(wantedFrames([], false)).toEqual([])
  })

  it('waits for every picture to arrive or fail, and leaves out the failed', () => {
    const urls = new Map([[three[0].url, 'blob:0']])
    expect(loopProgress(three, urls, new Set())).toEqual({
      ready: [three[0]],
      settled: false,
    })
    urls.set(three[2].url, 'blob:2')
    expect(loopProgress(three, urls, new Set([three[1].url]))).toEqual({
      ready: [three[0], three[2]],
      settled: true,
    })
  })

  it('steps through, rests on the newest, and starts over', () => {
    expect(nextFrame(three, three[0].url)).toEqual({
      frame: three[1],
      waitMs: STEP_MS,
    })
    expect(nextFrame(three, three[2].url)).toEqual({
      frame: three[0],
      waitMs: HOLD_MS,
    })
    // The one on screen has dropped off the refreshed list.
    expect(nextFrame(three, 'gone')?.frame).toBe(three[0])
    expect(nextFrame([three[0]], three[0].url)).toBeNull()
    expect(nextFrame([], '')).toBeNull()
  })
})

describe('drawing on a picture', () => {
  it('puts the rings at their distance around the site', () => {
    const [ten, thirty] = radarRings({
      width_px: 480,
      height_px: 480,
      miles_per_pixel: 1 / 6,
      site_x: 240,
      site_y: 240,
    })
    expect(ten).toMatchObject({ miles: 10, r: 60 })
    expect(thirty).toMatchObject({ miles: 30, r: 180 })
    // North-east of the site: right and up, inside the picture.
    expect(thirty.labelX).toBeCloseTo(240 + 127.28 + 5, 1)
    expect(thirty.labelY).toBeCloseTo(240 - 127.28 - 5, 1)
  })
})
