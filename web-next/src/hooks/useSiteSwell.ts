import { useEffect, useState } from 'react'
import type { WeatherFetch } from '@/lib/baseMap'
import type { SeaReading, SwellNow } from '@/lib/swellFeed'
import { startPoll } from '@/lib/poll'
import {
  fetchSwell,
  fetchSwellPicture,
  fillShore,
  isCurrent,
  seaNear,
  swellFor,
} from '@/lib/swellFeed'

/** A new hour comes once an hour; this is how soon a page hears of it. */
const POLL_MS = 5 * 60_000

export interface SiteSwell {
  /** The model has sea near this site; without it no swell is offered. */
  offered: boolean
  /** The picture to draw, filled to the shore (`fillShore`), what it is of,
   *  and the model's own sea nearest the site. */
  shown: { swell: SwellNow; picture: ImageData; near: SeaReading } | null
}

/** The picture's grey values, all planes. Read with no colour conversion, so
 *  every byte is the number the service wrote. */
async function greyBytes(picture: Blob): Promise<Uint8Array> {
  const bitmap = await createImageBitmap(picture, {
    colorSpaceConversion: 'none',
    premultiplyAlpha: 'none',
  })
  try {
    const canvas = new OffscreenCanvas(bitmap.width, bitmap.height)
    const g = canvas.getContext('2d', { willReadFrequently: true })
    if (!g) throw new Error('no canvas')
    g.drawImage(bitmap, 0, 0)
    const rgba = g.getImageData(0, 0, bitmap.width, bitmap.height).data
    const out = new Uint8Array(bitmap.width * bitmap.height)
    for (let i = 0; i < out.length; i++) out[i] = rgba[i * 4]
    return out
  } finally {
    bitmap.close()
  }
}

/** What the map draws: the picture filled to the shore, as grey pixels. */
function drawn(bytes: Uint8Array, swell: SwellNow): ImageData {
  const filled = fillShore(bytes, swell.grid)
  const rgba = new Uint8ClampedArray(filled.length * 4)
  for (let i = 0; i < filled.length; i++) {
    rgba[i * 4] = rgba[i * 4 + 1] = rgba[i * 4 + 2] = filled[i]
    rgba[i * 4 + 3] = 255
  }
  return new ImageData(rgba, swell.grid.width_px)
}

/**
 * The sea around a site (DAN-658). Whether there is any is only known from
 * the picture, which is the same for everyone (the service never learns the
 * site), so it is fetched at once, not only when Swell is chosen: about
 * 220 KB, once an hour.
 */
export function useSiteSwell(
  site: { lat: number; lng: number },
  ask: WeatherFetch,
): SiteSwell {
  const [list, setList] = useState<Array<SwellNow>>([])
  const [now, setNow] = useState(() => Date.now())
  const [shown, setShown] = useState<SiteSwell['shown']>(null)

  useEffect(() => {
    let over = false
    const load = async () => {
      // An older service (404) or none for now (503): no swell is offered.
      const next = await fetchSwell(ask).catch(() => null)
      if (over) return
      if (next) setList(next)
      setNow(Date.now())
    }
    void load()
    const stop = startPoll(() => void load(), POLL_MS, true)
    return () => {
      over = true
      stop()
    }
  }, [ask])

  const swell = swellFor(list, site, now)
  const id = swell?.id
  useEffect(() => {
    if (!swell || shown?.swell.id === swell.id) return
    const stop = new AbortController()
    const load = async () => {
      const picture = await fetchSwellPicture(ask, swell, stop.signal)
      const bytes = await greyBytes(picture)
      // Whether there is sea, and the reading, from the model's own points.
      const near = seaNear(bytes, swell.grid, site)
      if (stop.signal.aborted) return
      setShown(near ? { swell, picture: drawn(bytes, swell), near } : null)
    }
    // A failure is tried again at the next poll.
    load().catch(() => {})
    return () => stop.abort()
  }, [ask, id, now])

  const current = shown && isCurrent(shown.swell, now) ? shown : null
  return { offered: current !== null, shown: current }
}
