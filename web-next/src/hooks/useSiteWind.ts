import { useEffect, useState } from 'react'
import type { WeatherFetch } from '@/lib/baseMap'
import type { WindNow } from '@/lib/windFeed'
import { startPoll } from '@/lib/poll'
import { fetchWind, fetchWindPicture, isCurrent, windFor } from '@/lib/windFeed'

/** A new hour comes once an hour; this is how soon a page hears of it. */
const POLL_MS = 5 * 60_000

export interface SiteWind {
  /** There is a wind of now for this site; without it none is offered. */
  offered: boolean
  /** The picture to show, and what it is of. The last one stays until the
   *  next has arrived. */
  shown: { wind: WindNow; picture: Blob } | null
  failed: boolean
}

/** The wind around a site (DAN-652). The picture is fetched only once it is
 *  `wanted`. */
export function useSiteWind(
  site: { lat: number; lng: number },
  ask: WeatherFetch,
  wanted: boolean,
): SiteWind {
  const [list, setList] = useState<Array<WindNow>>([])
  const [now, setNow] = useState(() => Date.now())
  const [shown, setShown] = useState<SiteWind['shown']>(null)
  const [failed, setFailed] = useState(false)

  useEffect(() => {
    let over = false
    const load = async () => {
      // When it fails, what is known already counts until its time is over.
      const next = await fetchWind(ask).catch(() => null)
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

  const wind = windFor(list, site, now)
  const id = wind?.id
  useEffect(() => {
    if (!wanted || !wind || shown?.wind.id === wind.id) return
    const stop = new AbortController()
    fetchWindPicture(ask, wind, stop.signal).then(
      (picture) => {
        if (stop.signal.aborted) return
        setShown({ wind, picture })
        setFailed(false)
      },
      () => !stop.signal.aborted && setFailed(true),
    )
    return () => stop.abort()
    // `now` too: after a failure it is asked for again at the next poll.
  }, [ask, wanted, id, now])

  return {
    offered: wind !== null,
    shown: shown && isCurrent(shown.wind, now) ? shown : null,
    failed,
  }
}
