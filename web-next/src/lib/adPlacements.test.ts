import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import {
  AD_PLACEMENTS,
  adPlacementLabel,
  adSenseSlotFrom,
  inlineAdAfter,
  isAdPlacement,
} from './adPlacements'

describe('ad placements', () => {
  it('are the API’s, in its order', () => {
    const go = readFileSync(
      fileURLToPath(
        new URL('../../../api/internal/apiv1/adsense.go', import.meta.url),
      ),
      'utf8',
    )
    const m = /const adPlacementEnum = "([^"]+)"/.exec(go)
    expect(m?.[1]).toBe(AD_PLACEMENTS.map((p) => p.value).join(','))
  })

  it('each says where it is and what fits', () => {
    for (const p of AD_PLACEMENTS) {
      for (const text of [
        p.label,
        p.where,
        p.desktop,
        p.phone,
        p.ownHtml,
        p.google,
      ])
        expect(text.length).toBeGreaterThan(5)
    }
  })

  it('knows a placement from anything else', () => {
    expect(isAdPlacement('top')).toBe(true)
    expect(isAdPlacement('inline')).toBe(true)
    expect(isAdPlacement('bottom')).toBe(false)
    expect(isAdPlacement(undefined)).toBe(false)
    expect(adPlacementLabel('mobile')).toBe('Bottom of page')
    expect(adPlacementLabel('new-one')).toBe('new-one')
  })
})

describe('adSenseSlotFrom', () => {
  it('takes the id or the pasted unit code', () => {
    expect(adSenseSlotFrom(' 7258894407 ')).toBe('7258894407')
    expect(
      adSenseSlotFrom(
        `<ins class="adsbygoogle" data-ad-client="ca-pub-1" data-ad-slot="1982516992"></ins>`,
      ),
    ).toBe('1982516992')
  })
  it('finds none in anything else', () => {
    for (const t of ['', 'ca-pub-7286243668972753', '12345', '<b>ad</b>'])
      expect(adSenseSlotFrom(t)).toBe('')
  })
})

describe('inlineAdAfter', () => {
  it('follows every fourth group and never the last', () => {
    const at = (count: number) =>
      Array.from({ length: count }, (_, i) => i).filter((i) =>
        inlineAdAfter(i, count),
      )
    expect(at(3)).toEqual([])
    expect(at(4)).toEqual([])
    expect(at(5)).toEqual([3])
    expect(at(13)).toEqual([3, 7, 11])
  })
})
