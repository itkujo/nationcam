import { describe, expect, it } from 'vitest'
import type { OwnerVideo, VideoState } from '@/lib/types'
import type { Playback } from '@/lib/wall'
import { countOnline, tileState } from '@/lib/wall'

function cam(id: number, over: Partial<OwnerVideo> = {}): OwnerVideo {
  return { video_id: id, service: 'on', ...over } as OwnerVideo
}

describe('the Overwatch online count', () => {
  // DAN-639: a private camera made by staff has no stream id, so the status
  // operation answers `unknown`, yet its tile played and was badged Live
  // while the header said "0 online".
  it('counts a tile whose player is showing pictures although its status is unknown', () => {
    const states = new Map<number, VideoState>([[1, 'unknown']])
    const playbacks = new Map<number, Playback>([[1, 'playing']])
    expect(countOnline([cam(1)], states, playbacks, [1])).toBe(1)
  })

  it('counts exactly the tiles badged Live or Online', () => {
    const cameras = [cam(1), cam(2), cam(3), cam(4), cam(5), cam(6)]
    const states = new Map<number, VideoState>([
      [1, 'live'], // Online
      [2, 'offline'],
      [3, 'unknown'],
      [4, 'paused'],
      [5, 'live'], // player started but nothing comes through: Unavailable
      [6, 'live'], // frozen
    ])
    const playbacks = new Map<number, Playback>([[5, 'failed']])
    cameras[5] = cam(6, { service: 'frozen' })
    const live = [5]
    expect(countOnline(cameras, states, playbacks, live)).toBe(1)
    // The header agrees with the tiles one by one.
    const badges = cameras.map((c) =>
      tileState({
        frozen: c.service === 'frozen',
        isLive: live.includes(c.video_id),
        playback: playbacks.get(c.video_id) ?? 'connecting',
        state: states.get(c.video_id),
      }),
    )
    expect(badges).toEqual([
      'live',
      'offline',
      'unknown',
      'paused',
      'unavailable',
      'frozen',
    ])
  })

  it("does not count a stopped player's stale playback", () => {
    const states = new Map<number, VideoState>([[1, 'unknown']])
    const playbacks = new Map<number, Playback>([[1, 'playing']])
    expect(countOnline([cam(1)], states, playbacks, [])).toBe(0)
  })
})
