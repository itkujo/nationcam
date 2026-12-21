import { describe, expect, it, vi } from 'vitest'
import { RadarFrames } from '@/lib/radarFrames'

function harness(atOnce = 2) {
  const open = new Map<
    string,
    { ok: () => void; fail: () => void; close: () => void }
  >()
  const asked: Array<string> = []
  const changed = vi.fn()
  const frames = new RadarFrames(
    (url) =>
      new Promise<{ close: () => void }>((resolve, reject) => {
        asked.push(url)
        const close = vi.fn()
        open.set(url, {
          ok: () => resolve({ close }),
          fail: () => reject(new Error('no')),
          close,
        })
      }),
    changed,
    atOnce,
  )
  const settle = async (url: string, how: 'ok' | 'fail' = 'ok') => {
    open.get(url)![how]()
    await new Promise((r) => setTimeout(r))
  }
  return { frames, asked, changed, settle, open }
}

describe('RadarFrames', () => {
  it('asks for a few at a time, in order, each once', async () => {
    const { frames, asked, settle, changed } = harness()
    frames.want(['a', 'b', 'c'])
    frames.want(['a', 'b', 'c'])
    expect(asked).toEqual(['a', 'b'])
    await settle('b')
    expect(asked).toEqual(['a', 'b', 'c'])
    expect([...frames.pictures.keys()]).toEqual(['b'])
    expect(changed).toHaveBeenCalledTimes(1)
  })

  it('lets go of frames that left the list, also ones still on their way', async () => {
    const { frames, settle, open } = harness()
    frames.want(['a', 'b'])
    await settle('a')
    frames.want(['c'])
    expect(open.get('a')!.close).toHaveBeenCalled()
    await settle('b')
    expect(open.get('b')!.close).toHaveBeenCalled()
    await settle('c')
    expect([...frames.pictures.keys()]).toEqual(['c'])
    frames.dispose()
    expect(open.get('c')!.close).toHaveBeenCalled()
  })

  it('asks again for a failed frame only when told to', async () => {
    const { frames, asked, settle } = harness()
    frames.want(['a'])
    await settle('a', 'fail')
    expect(frames.failed.has('a')).toBe(true)
    frames.want(['a'])
    expect(asked).toEqual(['a'])
    frames.retry()
    expect(asked).toEqual(['a', 'a'])
    await settle('a')
    expect(frames.failed.size + frames.pictures.size).toBe(1)
  })

  it('keeps nothing that arrives after it is disposed', async () => {
    const { frames, settle, open, changed } = harness()
    frames.want(['a'])
    frames.dispose()
    await settle('a')
    expect(open.get('a')!.close).toHaveBeenCalled()
    expect(changed).not.toHaveBeenCalled()
  })
})
