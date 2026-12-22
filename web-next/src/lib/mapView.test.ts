import { describe, expect, it } from 'vitest'
import { mapView } from '@/lib/mapView'

describe('mapView', () => {
  it('opens on the wind once it is ready', () => {
    expect(mapView(null, { offered: true, ready: true })).toBe('wind')
  })
  it('stays on the radar while the wind loads, or when there is none', () => {
    expect(mapView(null, { offered: true, ready: false })).toBe('radar')
    expect(mapView(null, { offered: false, ready: false })).toBe('radar')
    expect(mapView(null, { offered: false, ready: true })).toBe('radar')
  })
  it('follows a click', () => {
    expect(mapView('radar', { offered: true, ready: true })).toBe('radar')
    expect(mapView('wind', { offered: true, ready: false })).toBe('wind')
    expect(mapView('swell', { offered: true, ready: true })).toBe('swell')
  })
})
