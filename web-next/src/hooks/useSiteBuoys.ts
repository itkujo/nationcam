import { useEffect, useState } from 'react'
import type { WeatherFetch } from '@/lib/baseMap'
import type { Buoy, NearBuoy } from '@/lib/buoys'
import { buoysNear, fetchBuoys } from '@/lib/buoys'
import { startPoll } from '@/lib/poll'

/** The service fetches every 10 minutes; a buoy reports about hourly. */
const POLL_MS = 5 * 60_000

/**
 * The buoys near a site and what they measured last (DAN-661), nearest
 * first. Asked for only while `wanted` (the Wind and Swell views); none at
 * all when the service has none, is older than the buoys, or fails: the map
 * then draws nothing new.
 */
export function useSiteBuoys(
  site: { lat: number; lng: number },
  ask: WeatherFetch,
  wanted: boolean,
): Array<NearBuoy> {
  const [list, setList] = useState<Array<Buoy>>([])
  const [now, setNow] = useState(() => Date.now())

  useEffect(() => {
    if (!wanted) return
    let over = false
    const load = async () => {
      const next = await fetchBuoys(ask).catch(() => null)
      if (over) return
      // What was known counts until it is two hours old.
      if (next) setList(next)
      setNow(Date.now())
    }
    void load()
    const stop = startPoll(() => void load(), POLL_MS, true)
    return () => {
      over = true
      stop()
    }
  }, [ask, wanted])

  return wanted ? buoysNear(list, site, now) : []
}
