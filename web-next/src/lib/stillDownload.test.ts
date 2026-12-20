import { describe, expect, it } from 'vitest'
import { stillFileName } from './stillDownload'

describe('stillFileName', () => {
  it('names the camera, the day and the time', () => {
    expect(
      stillFileName('North Gate', '/api/snapshots/7/2026-07-01/0900.jpg'),
    ).toBe('north-gate-2026-07-01-0900.jpg')
    expect(
      stillFileName(
        'Café Pier #2',
        '/api/v1/cameras/42/frames/2026-12-01/1415.jpg?w=640',
      ),
    ).toBe('cafe-pier-2-2026-12-01-1415.jpg')
  })

  it('falls back to the brand when the title has no letters', () => {
    expect(stillFileName('—', '/api/snapshots/7/2026-07-01/0900.jpg')).toBe(
      'nationcam-2026-07-01-0900.jpg',
    )
  })
})
