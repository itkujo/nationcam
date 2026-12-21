import { describe, expect, it } from 'vitest'
import {
  MPH_PER_MS,
  PALETTE_MS,
  WIND_SCALE,
  windGradient,
  windPalette,
} from '@/lib/windScale'

describe('the colours of wind', () => {
  it('gives the map the legend’s colour for each speed', () => {
    const palette = windPalette()
    for (const { mph, color, opacity } of WIND_SCALE.slice(1)) {
      const v = Math.round((mph / MPH_PER_MS / PALETTE_MS) * 255)
      const [r, g, b, a] = palette.subarray(v * 4, v * 4 + 4)
      // Opacity is multiplied in; half a step of the palette may be between.
      expect(Math.abs(a / 255 - opacity)).toBeLessThan(0.02)
      const hex = [1, 3, 5].map((i) => parseInt(color.slice(i, i + 2), 16))
      ;[r, g, b].forEach((c, i) =>
        expect(Math.abs((c / a) * 255 - hex[i])).toBeLessThan(6),
      )
    }
    expect(windGradient()).toMatch(/^linear-gradient\(to right, rgba\(39, 67/)
  })

  it('has a colour for calm, and the last for a hurricane', () => {
    const palette = windPalette()
    expect(palette[1 * 4 + 3]).toBeGreaterThan(100)
    expect([...palette.subarray(200 * 4, 200 * 4 + 4)]).toEqual([
      ...palette.subarray(255 * 4, 256 * 4),
    ])
  })
})
