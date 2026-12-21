import { useEffect, useRef, useState } from 'react'
import type { StyleSpecification } from 'maplibre-gl'
import type { WeatherFetch } from '@/lib/baseMap'
import type { SiteRadarMap } from '@/lib/types'
import { fetchSiteRadarMap, fetchWeatherPass } from '@/lib/api'
import { fetchMapStyle, weatherFetcher } from '@/lib/baseMap'
import { startPoll } from '@/lib/poll'

/** NOAA puts out a picture about every two minutes. */
const POLL_MS = 120_000

/** What the radar map is drawn from. */
export interface SiteRadarMapData {
  radar: SiteRadarMap
  /** The last refresh failed. */
  stale: boolean
  style: StyleSpecification
  /** Asks the weather service, pass and all. */
  askWeather: WeatherFetch
  getToken: () => Promise<string | null>
  onFail: () => void
}

/**
 * Which radar card the site page shows (DAN-646). Undefined until that is
 * known. `picture` is the plain picture card, and means the map cannot be
 * had: no WebGL here, no base map to be had (or it is refused us), no radar for a map, or the map
 * would not draw. The picture card then says why, or shows nothing, by
 * its own rules.
 */
export function useSiteRadarMap(
  id: number,
  ready: boolean,
  getToken: () => Promise<string | null>,
): SiteRadarMapData | 'picture' | undefined {
  const [style, setStyle] = useState<StyleSpecification | null>(null)
  const [radar, setRadar] = useState<SiteRadarMap | null>(null)
  const [stale, setStale] = useState(false)
  const [picture, setPicture] = useState(false)
  const getTokenRef = useRef(getToken)
  getTokenRef.current = getToken
  const [askWeather] = useState(() =>
    weatherFetcher(async () => fetchWeatherPass(await getTokenRef.current())),
  )

  useEffect(() => {
    if (!ready || picture) return
    if (!canDrawMaps()) {
      setPicture(true)
      return
    }
    let over = false
    let first = true
    const load = async () => {
      try {
        const next = await fetchSiteRadarMap(id, await getTokenRef.current())
        if (over) return
        if (next.data.length === 0) throw new Error('no radar pictures')
        first = false
        setRadar(next)
        setStale(false)
      } catch {
        if (over) return
        if (first) setPicture(true)
        else setStale(true)
      }
    }
    void load()
    fetchMapStyle(askWeather).then(
      (s) => !over && setStyle(s),
      () => !over && setPicture(true),
    )
    const stop = startPoll(() => void load(), POLL_MS, true)
    return () => {
      over = true
      stop()
    }
  }, [id, ready, picture, askWeather])

  if (picture) return 'picture'
  if (!style || !radar) return undefined
  return {
    radar,
    stale,
    style,
    askWeather,
    getToken: () => getTokenRef.current(),
    onFail: () => setPicture(true),
  }
}

/** The map library draws with WebGL 2 and nothing else. */
function canDrawMaps(): boolean {
  try {
    const gl = document.createElement('canvas').getContext('webgl2')
    gl?.getExtension('WEBGL_lose_context')?.loseContext()
    return gl !== null && typeof createImageBitmap === 'function'
  } catch {
    return false
  }
}
