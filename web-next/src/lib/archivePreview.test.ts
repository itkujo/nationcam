import { describe, expect, it } from 'vitest'
import { pickPreview, previewCandidates, wantedPaths } from './archivePreview'

const urls = Array.from({ length: 1440 }, (_, i) => {
  const hh = String(Math.floor(i / 60)).padStart(2, '0')
  const mm = String(i % 60).padStart(2, '0')
  return `/api/snapshots/7/2026-12-01/${hh}${mm}.jpg`
})
const at = (i: number, w?: 320 | 640) => (w ? `${urls[i]}?w=${w}` : urls[i])
const base = {
  urls,
  head: null,
  behind: 1,
  ahead: 6,
  thumbRadius: 2,
  held: null,
}

describe('wantedPaths', () => {
  it('asks for the still, its neighbours and the small copies around it', () => {
    const got = wantedPaths({ ...base, settled: 700 })
    expect(got[0]).toBe(at(700, 640))
    expect(got).toContain(at(699, 640))
    expect(got).toContain(at(706, 640))
    expect(got).not.toContain(at(707, 640))
    expect(got).not.toContain(at(698, 640))
    expect(got).toContain(at(698, 320))
    expect(got).toContain(at(702, 320))
    expect(got).not.toContain(at(703, 320))
  })

  it('puts a moving drag first, as a small copy only', () => {
    const got = wantedPaths({ ...base, settled: 100, head: 900 })
    expect(got[0]).toBe(at(900, 320))
    expect(got).not.toContain(at(900, 640))
  })

  it('keeps the picture on screen and adds the full size when asked', () => {
    const got = wantedPaths({
      ...base,
      settled: 5,
      full: urls[5],
      held: at(3, 640),
    })
    expect(got).toContain(urls[5])
    expect(got).toContain(at(3, 640))
  })

  it('stays bounded on a 1,440-still day, at either end and each once', () => {
    for (const settled of [0, 1, 719, 1438, 1439]) {
      const got = wantedPaths({ ...base, settled, head: settled + 30 })
      expect(new Set(got).size).toBe(got.length)
      expect(got.length).toBeLessThanOrEqual(3 + 1 + 6 + 2 * 2 + 1)
    }
    expect(wantedPaths({ ...base, urls: [], settled: 0 })).toEqual([])
  })
})

describe('pickPreview', () => {
  const cands = previewCandidates(urls[10])
  const ready = (...paths: Array<string>) =>
    new Map(paths.map((p) => [p, `blob:${p}`]))

  it('shows the best decoded copy of the selected still', () => {
    expect(cands).toEqual([at(10, 640), at(10, 320)])
    expect(previewCandidates(urls[10], true)[0]).toBe(urls[10])
    expect(
      pickPreview(cands, ready(at(10, 320), at(10, 640)), new Set(), null),
    ).toEqual({ path: at(10, 640), stale: false, failed: false })
    // While dragging, the small copy is the selected still, not stale.
    expect(pickPreview(cands, ready(at(10, 320)), new Set(), null)).toEqual({
      path: at(10, 320),
      stale: false,
      failed: false,
    })
  })

  it('holds the picture on screen, marked stale, until the next is ready', () => {
    expect(
      pickPreview(cands, ready(at(9, 640)), new Set(), at(9, 640)),
    ).toEqual({ path: at(9, 640), stale: true, failed: false })
    // Nothing to hold on the first load: nothing, never another still.
    expect(pickPreview(cands, ready(at(9, 640)), new Set(), null)).toEqual({
      path: null,
      stale: false,
      failed: false,
    })
  })

  it('shows a failure, never the previous still under the new time', () => {
    expect(
      pickPreview(cands, ready(at(9, 640)), new Set([at(10, 640)]), at(9, 640)),
    ).toEqual({ path: null, stale: false, failed: true })
    // The small copy of the right still is still the right still.
    expect(
      pickPreview(cands, ready(at(10, 320)), new Set([at(10, 640)]), null),
    ).toEqual({ path: at(10, 320), stale: false, failed: false })
  })
})
