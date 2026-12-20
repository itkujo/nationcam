import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Settler } from './settle'
import { PrivateImageCache } from './privateImageCache'

beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

describe('Settler', () => {
  it('settles on the last value once it stops changing', () => {
    const seen: Array<number> = []
    const s = new Settler<number>(100, (v) => seen.push(v))
    s.push(1)
    vi.advanceTimersByTime(50)
    s.push(2)
    vi.advanceTimersByTime(99)
    expect(seen).toEqual([])
    vi.advanceTimersByTime(1)
    expect(seen).toEqual([2])
  })

  it('flushes at once and forgets on cancel', () => {
    const seen: Array<number> = []
    const s = new Settler<number>(100, (v) => seen.push(v))
    s.push(3)
    s.flush()
    expect(seen).toEqual([3])
    s.flush()
    expect(seen).toEqual([3])
    s.push(4)
    s.cancel()
    vi.advanceTimersByTime(500)
    expect(seen).toEqual([3])
  })
})

/**
 * The member viewer's load path for a drag (DAN-589): the timeline moves the
 * selection on every pointer move, `useSettled` holds the wanted frames back
 * until the drag rests (this `Settler`), and `PrivateImageCache` fetches what
 * is wanted and aborts what no longer is.
 */
describe('dragging across a 1,440-still day', () => {
  const frames = Array.from({ length: 1440 }, (_, i) => `/f/${i}.jpg`)
  /** What the viewer wants around a position: that still and a few after. */
  const around = (i: number) =>
    frames.slice(Math.max(0, i - 1), Math.min(frames.length, i + 7))

  function rig() {
    const loads: Array<{ path: string; signal: AbortSignal }> = []
    const cache = new PrivateImageCache(
      {
        load: (path, signal) => {
          loads.push({ path, signal })
          return new Promise<Blob>(() => {})
        },
        createObjectURL: () => 'blob:x',
        revokeObjectURL: () => {},
      },
      64,
      () => {},
    )
    const settler = new Settler<number>(120, (i) => cache.want(around(i)))
    return { loads, cache, settler }
  }

  it('does not ask for an image per position', () => {
    const { loads, settler } = rig()
    // A two-second drag from the first still to the last: a pointer move
    // every 4 ms, each on another still.
    for (let i = 0; i < 1440; i += 3) {
      settler.push(i)
      vi.advanceTimersByTime(4)
    }
    settler.push(1439)
    settler.flush() // the pointer is let go
    expect(loads.map((l) => l.path)).toEqual(around(1439))
  })

  it('asks for the images where the drag rests, and only those', () => {
    const { loads, settler } = rig()
    for (let i = 0; i < 300; i++) {
      settler.push(i)
      vi.advanceTimersByTime(4)
    }
    vi.advanceTimersByTime(200) // rests on 299
    for (let i = 300; i < 900; i++) {
      settler.push(i)
      vi.advanceTimersByTime(4)
    }
    vi.advanceTimersByTime(200) // rests on 899
    expect(loads.map((l) => l.path)).toEqual([...around(299), ...around(899)])
  })

  it('cancels the requests of frames no longer wanted', () => {
    const { loads, settler } = rig()
    settler.push(100)
    vi.advanceTimersByTime(200)
    const first = loads.slice()
    expect(first.every((l) => !l.signal.aborted)).toBe(true)

    settler.push(800)
    vi.advanceTimersByTime(200)
    expect(first.every((l) => l.signal.aborted)).toBe(true)
    expect(loads.slice(first.length).every((l) => !l.signal.aborted)).toBe(true)
  })
})
