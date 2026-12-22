import { useEffect, useMemo, useReducer, useRef, useState } from 'react'
import {
  CloudOff,
  Loader2,
  LocateFixed,
  Minus,
  Pause,
  Play,
  Plus,
} from 'lucide-react'
import {
  AJAXError,
  Map as MapLibre,
  Marker,
  addProtocol,
  removeProtocol,
  setWorkerUrl,
} from 'maplibre-gl'
import workerUrl from 'maplibre-gl/dist/maplibre-gl-worker.mjs?url'
import 'maplibre-gl/dist/maplibre-gl.css'
import type { LayerSpecification, StyleSpecification } from 'maplibre-gl'
import type { WeatherFetch } from '@/lib/baseMap'
import type { SiteRadarMap } from '@/lib/types'
import type { MapView } from '@/lib/mapView'
import { RadarLayer } from '@/components/site/radarLayer'
import { CrestLayer } from '@/components/weather/crestLayer'
import { SeaColorLayer } from '@/components/weather/seaColorLayer'
import { WindColorLayer } from '@/components/weather/windColorLayer'
import { WindLayer } from '@/components/weather/windLayer'
import BuoyCard from '@/components/weather/BuoyCard'
import { useSiteBuoys } from '@/hooks/useSiteBuoys'
import { measuredLine, nearestWith } from '@/lib/buoys'
import { useSiteSwell } from '@/hooks/useSiteSwell'
import { useSiteWind } from '@/hooks/useSiteWind'
import { mapView } from '@/lib/mapView'
import { applyLook, mapLook } from '@/lib/mapLook'
import { fetchPrivateImage } from '@/lib/api'
import {
  MAP_CREDIT,
  WEATHER_PROTOCOL,
  fromFetcher,
  isRefusal,
  overlayBefore,
  viaFetcher,
} from '@/lib/baseMap'
import { RadarFrames } from '@/lib/radarFrames'
import { legendGradient, loopAt, ringShapes, viewAround } from '@/lib/radarMap'
import { formatAt } from '@/lib/siteHistory'
import { WIND_SCALE, windGradient } from '@/lib/windScale'
import { seaWords } from '@/lib/swellFeed'
import { SWELL_SCALE, swellGradient } from '@/lib/swellScale'

// Our own copy of the worker, served with the page's other files.
setWorkerUrl(workerUrl)

/** The base map is drawn to street level at 13; closer than this the radar's
 *  one-kilometre squares say nothing more. */
const CLOSEST = 14
/** A map that has not drawn itself by now is not going to. */
const LOAD_MS = 25_000
const GRACE_MS = 5_000

const FONT = ['noto-sans-medium']

/** How a picture whose pixels are numbers is read: no colour profile may touch
 *  them. */
const AS_NUMBERS: ImageBitmapOptions = {
  colorSpaceConversion: 'none',
  premultiplyAlpha: 'none',
}

/** The site and its 10 and 30 mile rings, on top of everything. */
function siteLayers(): Array<LayerSpecification> {
  const onLines = ['==', ['geometry-type'], 'LineString'] as const
  return [
    {
      id: 'rings-edge',
      type: 'line',
      source: 'rings',
      filter: onLines as never,
      paint: { 'line-color': '#05070a', 'line-width': 4, 'line-opacity': 0.4 },
    },
    {
      id: 'rings',
      type: 'line',
      source: 'rings',
      filter: onLines as never,
      paint: {
        'line-color': '#f3f2ec',
        'line-width': 1.25,
        'line-opacity': 0.75,
      },
    },
    {
      id: 'ring-labels',
      type: 'symbol',
      source: 'rings',
      filter: ['has', 'label'],
      layout: {
        'text-field': ['get', 'label'],
        'text-font': FONT,
        'text-size': 12,
        'text-anchor': 'top-left',
        'text-offset': [0.3, 0.2],
        'text-allow-overlap': true,
      },
      paint: {
        'text-color': '#f3f2ec',
        'text-halo-color': 'rgba(5, 7, 10, 0.85)',
        'text-halo-width': 1.5,
      },
    },
    {
      // Nothing to see: it holds the marker's place, so that a town's name
      // that would be under it moves aside (the style lets it).
      id: 'site-place',
      type: 'symbol',
      source: 'site',
      layout: {
        'text-field': '•',
        'text-font': FONT,
        'text-size': 14,
        'text-padding': 2,
        'text-allow-overlap': true,
      },
      paint: { 'text-opacity': 0 },
    },
    {
      id: 'site-halo',
      type: 'circle',
      source: 'site',
      paint: { 'circle-radius': 11, 'circle-color': 'rgba(255, 90, 0, 0.28)' },
    },
    {
      id: 'site',
      type: 'circle',
      source: 'site',
      paint: {
        'circle-radius': 6,
        'circle-color': '#ff5a00',
        'circle-stroke-color': '#ffffff',
        'circle-stroke-width': 2,
      },
    },
  ]
}

/** The view the card opens on: the rings with some room around them, clear of
 *  the controls, which on a narrow map take the whole of its lower edge. */
function opening(site: { lat: number; lng: number }, el: HTMLElement | null) {
  const narrow = (el?.clientWidth ?? 0) < 900
  return {
    bounds: viewAround(site, narrow ? 36 : 48),
    padding: narrow ? { top: 52, bottom: 60, left: 8, right: 8 } : 8,
  }
}

const chip =
  'rounded-lg border border-white/10 bg-[#0c0e12]/85 text-[#f3f2ec] shadow-lg backdrop-blur-sm'
const mapButton =
  'flex h-10 w-10 items-center justify-center text-[#f3f2ec] transition-colors duration-150 hover:bg-white/10 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-[#ff5a00]'

/**
 * Radar on a real map (DAN-646): our own base map, NOAA's echoes smoothed
 * over it, the site and its rings, and the last hour as a blended loop. Where
 * the weather service has the wind of now for the site, a switch shows that
 * instead (DAN-652), and opens on it (DAN-657); where it has sea near the site,
 * the waves too (DAN-658).
 * Loaded only when the card comes near the screen, since the map library is
 * large. Everything it asks for is ours: this page's own address, and the
 * weather service for the ground (lib/baseMap.ts). `onFail` is called when
 * the map cannot be drawn here, and the page shows the plain picture instead.
 */
export default function RadarMap({
  radar,
  stale,
  style,
  askWeather,
  zone,
  getToken,
  onFail,
}: {
  radar: SiteRadarMap
  /** The last refresh failed: what is drawn would no longer be now. */
  stale: boolean
  /** With whole addresses (`resolveStyle`). */
  style: StyleSpecification
  askWeather: WeatherFetch
  zone: string
  getToken: () => Promise<string | null>
  onFail: () => void
}) {
  const box = useRef<HTMLDivElement>(null)
  const map = useRef<MapLibre | null>(null)
  const layer = useRef<RadarLayer | null>(null)
  const windLayers = useRef<[WindColorLayer, WindLayer] | null>(null)
  const seaLayers = useRef<[SeaColorLayer, CrestLayer] | null>(null)
  const latest = useRef({ getToken, onFail })
  latest.current = { getToken, onFail }

  const [, redraw] = useReducer((n: number) => n + 1, 0)
  const [store, setStore] = useState<RadarFrames<ImageBitmap> | null>(null)
  const [playing, setPlaying] = useState(false)
  // The frame stopped at; null follows the newest.
  const [stopped, setStopped] = useState<string | null>(null)
  // The frame a running loop is on.
  const [passing, setPassing] = useState<string | null>(null)
  const [onScreen, setOnScreen] = useState(true)

  const { site, grid, scale } = radar
  // What someone clicked; until then the view is the default (DAN-657).
  const [picked, setMode] = useState<MapView | null>(null)
  // The wind's picture is fetched at once, unless the radar was chosen.
  const wind = useSiteWind(site, askWeather, picked !== 'radar')
  const mode = mapView(picked, { offered: wind.offered, ready: !!wind.shown })
  // The sea's picture is always fetched: only it says whether there is sea.
  const swell = useSiteSwell(site, askWeather)
  // A feed that goes away takes the page back to the radar.
  const windy = mode === 'wind' && wind.offered
  const sea = mode === 'swell' && swell.offered
  // A model's view, not the radar's.
  const modelled = windy || sea
  // What NOAA's buoys near the site measured (DAN-661), beside the model.
  const buoys = useSiteBuoys(site, askWeather, modelled)
  const [opened, setOpened] = useState<string | null>(null)
  const openBuoy = buoys.find((b) => b.id === opened) ?? null
  const measured = nearestWith(buoys, sea ? 'waves' : 'wind')
  const home = () => {
    const { bounds, padding } = opening(site, box.current)
    map.current?.fitBounds(bounds, { padding })
  }

  useEffect(() => {
    if (!box.current) return
    const frames = new RadarFrames<ImageBitmap>(
      async (url) => {
        const blob = await fetchPrivateImage(
          url,
          await latest.current.getToken(),
        )
        return createImageBitmap(blob, AS_NUMBERS)
      },
      () => {
        redraw()
        layer.current?.changed()
      },
    )

    let m: MapLibre
    let over = false
    const fail = () => {
      if (!over) latest.current.onFail()
      over = true
    }
    // Tiles and letters. One the service does not have is a gap; a refusal
    // that a new pass did not end is the end of the map.
    addProtocol(WEATHER_PROTOCOL, async ({ url: named }, { signal }) => {
      const url = fromFetcher(named)
      const res = await askWeather(url, signal)
      if (isRefusal(res.status)) fail()
      if (!res.ok)
        throw new AJAXError(res.status, res.statusText, url, new Blob())
      return { data: await res.arrayBuffer() }
    })
    try {
      const b = grid.bounds
      const start = opening(site, box.current)
      m = new MapLibre({
        container: box.current,
        style,
        transformRequest: viaFetcher,
        bounds: start.bounds,
        fitBoundsOptions: { padding: start.padding },
        // The radar's whole area: there is nothing to see past it.
        maxBounds: [b.west, b.south, b.east, b.north],
        maxZoom: CLOSEST,
        // The page scrolls past the map: zooming takes Ctrl or two fingers.
        cooperativeGestures: true,
        dragRotate: false,
        pitchWithRotate: false,
        touchPitch: false,
        rollEnabled: false,
        // The credits are always on show, in the card's own words.
        attributionControl: false,
        locale: {
          'Map.Title':
            'Weather map around the site. Arrow keys move it, plus and minus zoom.',
        },
      })
    } catch {
      removeProtocol(WEATHER_PROTOCOL)
      frames.dispose()
      fail()
      return
    }
    m.touchZoomRotate.disableRotation()
    m.keyboard.disableRotation()
    map.current = m

    const radarLayer = new RadarLayer({ grid, scale }, frames.pictures)
    m.once('style.load', () => {
      try {
        m.addLayer(radarLayer, overlayBefore(style))
        m.addSource('rings', {
          type: 'geojson',
          data: ringShapes(site),
          tolerance: 0, // a circle stays round when it is small
        })
        m.addSource('site', {
          type: 'geojson',
          data: {
            type: 'Feature',
            properties: {},
            geometry: { type: 'Point', coordinates: [site.lng, site.lat] },
          },
        })
        for (const l of siteLayers()) m.addLayer(l)
        layer.current = radarLayer
        setStore(frames)
      } catch {
        fail()
      }
    })
    m.on('webglcontextlost', fail)
    const seen = new IntersectionObserver((entries) =>
      setOnScreen(entries[entries.length - 1].isIntersecting),
    )
    seen.observe(box.current)
    // One tile that fails is a gap in the map, not the end of it.
    m.on('error', () => {})

    let loaded = false
    m.once('load', () => {
      loaded = true
    })
    const timer = setTimeout(
      // Nothing is drawn in a window nobody can see, and frames only come
      // again once someone can: then the map gets a moment more.
      () =>
        requestAnimationFrame(() =>
          setTimeout(() => !loaded && fail(), GRACE_MS),
        ),
      LOAD_MS,
    )

    return () => {
      over = true
      clearTimeout(timer)
      seen.disconnect()
      layer.current = null
      map.current = null
      m.remove()
      removeProtocol(WEATHER_PROTOCOL)
      frames.dispose()
    }
    // The page gives this component a new key when the place changes.
  }, [])

  const list = radar.data
  const newest = list[list.length - 1]
  const chosen = list.find((f) => f.url === stopped) ?? newest

  // The frame being looked at first, the rest only once somebody wants them.
  const all = playing || stopped !== null
  useEffect(() => {
    if (!store) return
    const rest = all ? list.map((f) => f.url).reverse() : [newest.url]
    store.want([...new Set([chosen.url, ...rest])])
  }, [store, all, list, chosen.url, newest.url])
  // A frame that failed is asked for again when the list is refreshed.
  useEffect(() => store?.retry(), [store, list])

  const has = (url: string) => store?.pictures.has(url) ?? false
  const ready = list.filter((f) => has(f.url))
  const settled = list.every((f) => has(f.url) || store?.failed.has(f.url))
  const running = playing && settled && ready.length > 1
  const readyKey = ready.map((f) => f.url).join()

  useEffect(() => {
    if (playing && settled && ready.length < 2) setPlaying(false)
  }, [playing, settled, ready.length])

  useEffect(() => {
    // Scrolled out of sight, it stands still, and goes on when it is back.
    if (!running || stale || !onScreen || modelled) return
    const urls = readyKey.split(',')
    const still = matchMedia('(prefers-reduced-motion: reduce)').matches
    let began: number | null = null
    let frame = requestAnimationFrame(function step(now) {
      began ??= now
      const at = loopAt(now - began, urls.length)
      const from = urls[at.from]
      const to = urls[at.to]
      layer.current?.show(from, to, still ? 0 : at.mix)
      setPassing(!still && at.mix >= 0.5 ? to : from)
      frame = requestAnimationFrame(step)
    })
    return () => cancelAnimationFrame(frame)
  }, [running, readyKey, stale, onScreen, modelled])

  // What the map shows when no loop runs. A frame on its way leaves the last
  // one up and says so: an empty map would read as "no rain".
  const shown = useRef<string | null>(null)
  if (has(chosen.url)) shown.current = chosen.url
  else if (store?.failed.has(chosen.url) || !has(shown.current ?? ''))
    shown.current = null
  const drawn = shown.current
  useEffect(() => {
    if (stale || modelled) layer.current?.show(null)
    else if (!running) layer.current?.show(drawn)
  }, [running, drawn, stale, store, modelled])

  // The wind's two layers are on the map only while it is looked at.
  useEffect(() => {
    const m = map.current
    if (!windy || !store || !m) return
    const layers: [WindColorLayer, WindLayer] = [
      new WindColorLayer(grid.bounds),
      new WindLayer(),
    ]
    for (const l of layers) m.addLayer(l, mapLook(style, 'wind').before)
    windLayers.current = layers
    return () => {
      windLayers.current = null
      // Not from a map that is gone already.
      if (map.current !== m) return
      for (const l of layers) m.removeLayer(l.id)
    }
  }, [windy, store])
  useEffect(() => {
    const layers = windLayers.current
    if (!layers) return
    if (!wind.shown) {
      for (const l of layers) l.setWind(null)
      return
    }
    const { picture, wind: of } = wind.shown
    let over = false
    // One each: a layer closes its picture once the graphics card has it.
    Promise.all(layers.map(() => createImageBitmap(picture, AS_NUMBERS))).then(
      (made) =>
        made.forEach((p, i) =>
          over ? p.close() : layers[i].setWind({ grid: of.grid, picture: p }),
        ),
      () => !over && setMode('radar'),
    )
    return () => {
      over = true
    }
  }, [windy, store, wind.shown])

  // The same for the sea's two layers.
  useEffect(() => {
    const m = map.current
    if (!sea || !store || !m) return
    const layers: [SeaColorLayer, CrestLayer] = [
      new SeaColorLayer(grid.bounds),
      new CrestLayer(),
    ]
    // Under the land: the coast cuts the colour and the crests off.
    for (const l of layers) m.addLayer(l, mapLook(style, 'swell').before)
    seaLayers.current = layers
    return () => {
      seaLayers.current = null
      if (map.current !== m) return
      for (const l of layers) m.removeLayer(l.id)
    }
  }, [sea, store])

  // A model's colour covers the whole map: the lines and names over it are
  // made brighter for as long as it is shown (lib/mapLook.ts). The radar's
  // look is the style as it is.
  const shownView = windy ? 'wind' : sea ? 'swell' : 'radar'
  useEffect(() => {
    const m = map.current
    if (!store || !m) return
    const { changes } = mapLook(style, shownView)
    applyLook(m, changes)
    return () => {
      if (map.current === m) applyLook(m, changes, true)
    }
  }, [shownView, store])
  // One small button per buoy, above everything drawn on the map. A press, a
  // tap or keyboard focus opens its card; a drag that starts on one still
  // moves the map.
  const buoyKey = buoys.map((b) => `${b.id}@${b.lat},${b.lon}`).join()
  useEffect(() => {
    const m = map.current
    if (!store || !m || !buoyKey) return
    const markers = buoys.map((b) => {
      const el = document.createElement('button')
      el.type = 'button'
      el.className = 'nc-buoy'
      el.dataset.buoy = b.id
      el.setAttribute(
        'aria-label',
        `Buoy ${b.id}${b.name ? `, ${b.name}` : ''}: what it measured`,
      )
      el.title = `Buoy ${b.id}`
      el.addEventListener('click', () => setOpened(b.id))
      el.addEventListener('focus', () => setOpened(b.id))
      return new Marker({ element: el }).setLngLat([b.lon, b.lat]).addTo(m)
    })
    return () => {
      for (const mk of markers) mk.remove()
    }
  }, [store, buoyKey])
  useEffect(() => {
    for (const el of box.current?.querySelectorAll<HTMLElement>('.nc-buoy') ??
      [])
      el.setAttribute('aria-pressed', String(el.dataset.buoy === opened))
  }, [opened, buoyKey])
  useEffect(() => {
    if (!opened) return
    const close = (e: KeyboardEvent) => e.key === 'Escape' && setOpened(null)
    addEventListener('keydown', close)
    return () => removeEventListener('keydown', close)
  }, [opened])

  useEffect(() => {
    const layers = seaLayers.current
    if (!layers) return
    if (!swell.shown) {
      for (const l of layers) l.setSea(null)
      return
    }
    const { picture, swell: of } = swell.shown
    let over = false
    Promise.all(layers.map(() => createImageBitmap(picture, AS_NUMBERS))).then(
      (made) =>
        made.forEach((p, i) =>
          over ? p.close() : layers[i].setSea({ grid: of.grid, picture: p }),
        ),
      () => !over && setMode('radar'),
    )
    return () => {
      over = true
    }
  }, [sea, store, swell.shown])

  const passingFrame = running && list.find((f) => f.url === passing)
  const current = passingFrame || chosen
  const time = formatAt(current.time, zone)
  const note = stale
    ? null
    : has(current.url)
      ? null
      : store?.failed.has(current.url)
        ? 'could not be loaded'
        : 'loading'

  const toggle = () => {
    // Paused where the loop was, or following the newest again.
    if (playing)
      setStopped(running && passing && passing !== newest.url ? passing : null)
    setPlaying(!playing)
  }
  const pick = (next: MapView) => {
    setPlaying(false)
    setMode(next)
  }
  const legend = useMemo(
    () =>
      windy ? (
        <WindLegend />
      ) : sea ? (
        <SwellLegend />
      ) : (
        <RadarMapLegend scale={scale} gradient={legendGradient(scale)} />
      ),
    [windy, sea, scale],
  )
  const model = sea ? swell.shown?.swell : wind.shown?.wind
  const views: Array<MapView> = [
    'radar',
    ...(wind.offered ? (['wind'] as const) : []),
    ...(swell.offered ? (['swell'] as const) : []),
  ]
  const near = sea ? swell.shown?.near : undefined

  return (
    <figure className="m-0">
      <div className="relative isolate h-[460px] overflow-hidden rounded-xl border border-border bg-[#191d24] sm:h-[540px] xl:h-[620px]">
        <div ref={box} className="h-full w-full" data-testid="radar-map" />

        <div className="pointer-events-none absolute inset-x-3 top-3 z-10 flex items-start justify-between gap-3">
          <div className="flex min-w-0 flex-col items-start gap-2">
            {views.length > 1 && (
              <div
                role="group"
                aria-label="Weather on the map"
                className={`${chip} pointer-events-auto flex overflow-hidden`}
              >
                {views.map((which) => (
                  <button
                    key={which}
                    type="button"
                    aria-pressed={which === mode}
                    onClick={() => pick(which)}
                    className={`h-10 px-4 text-sm font-semibold transition-colors duration-150 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-[#f3f2ec] ${
                      which === mode
                        ? 'bg-[#ff5a00] text-[#0c0e12]'
                        : 'hover:bg-white/10'
                    }`}
                  >
                    {which === 'radar'
                      ? 'Radar'
                      : which === 'wind'
                        ? 'Wind'
                        : 'Swell'}
                  </button>
                ))}
              </div>
            )}
            {modelled ? (
              <p
                className={`${chip} mb-0 px-3 py-2 text-sm font-semibold tabular-nums`}
                data-testid={sea ? 'swell-map-time' : 'wind-map-time'}
                role="status"
              >
                {model ? (
                  <>
                    <span className="font-normal text-[#a1a8b5]">
                      Model forecast for{' '}
                    </span>
                    {formatAt(model.valid, zone)}
                    <span className="font-normal text-[#a1a8b5]">
                      {' '}
                      · {model.source}
                    </span>
                  </>
                ) : wind.failed ? (
                  'The wind could not be loaded'
                ) : (
                  'Loading the wind'
                )}
              </p>
            ) : null}
            {modelled && openBuoy ? (
              <BuoyCard
                buoy={openBuoy}
                zone={zone}
                onClose={() => setOpened(null)}
              />
            ) : null}
            {modelled ? null : stale ? (
              <p
                role="status"
                className={`${chip} mb-0 flex items-start gap-2 px-3 py-2 text-sm`}
              >
                <CloudOff
                  size={14}
                  aria-hidden="true"
                  className="mt-0.5 shrink-0"
                />
                Weather radar is unavailable right now. That does not mean there
                is no rain.
              </p>
            ) : (
              <p
                className={`${chip} mb-0 px-3 py-2 text-sm font-semibold tabular-nums`}
                data-testid="radar-map-time"
              >
                {time}
                {note ? (
                  <span className="font-normal text-[#a1a8b5]"> · {note}</span>
                ) : (
                  current === newest && (
                    <span className="font-normal text-[#a1a8b5]">
                      {' '}
                      · latest
                    </span>
                  )
                )}
              </p>
            )}
          </div>
          <div
            className={`${chip} pointer-events-auto flex shrink-0 flex-col divide-y divide-white/10 overflow-hidden`}
          >
            <button
              type="button"
              className={mapButton}
              aria-label="Zoom in"
              title="Zoom in"
              onClick={() => map.current?.zoomIn()}
            >
              <Plus size={16} aria-hidden="true" />
            </button>
            <button
              type="button"
              className={mapButton}
              aria-label="Zoom out"
              title="Zoom out"
              onClick={() => map.current?.zoomOut()}
            >
              <Minus size={16} aria-hidden="true" />
            </button>
            <button
              type="button"
              className={mapButton}
              aria-label="Back to the site"
              title="Back to the site"
              onClick={home}
            >
              <LocateFixed size={16} aria-hidden="true" />
            </button>
          </div>
        </div>

        <div className="pointer-events-none absolute inset-x-3 bottom-3 z-10 flex items-end justify-between gap-3">
          {!modelled && (
            <div
              className={`${chip} pointer-events-auto flex w-full items-center gap-3 py-0.5 pr-4 pl-0.5 lg:w-[420px] lg:py-1.5 lg:pl-1.5`}
            >
              <button
                type="button"
                onClick={toggle}
                disabled={stale || list.length < 2}
                aria-label={playing ? 'Pause' : 'Play the last hour'}
                title={playing ? 'Pause' : 'Play the last hour'}
                className="flex h-10 w-10 shrink-0 items-center justify-center rounded-md bg-[#ff5a00] text-[#0c0e12] transition-colors duration-150 hover:bg-[#ff7426] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#f3f2ec] disabled:opacity-50"
              >
                {!playing ? (
                  <Play size={16} aria-hidden="true" />
                ) : settled ? (
                  <Pause size={16} aria-hidden="true" />
                ) : (
                  <Loader2
                    size={16}
                    className="animate-spin"
                    aria-hidden="true"
                  />
                )}
              </button>
              <input
                type="range"
                className="h-10 min-w-0 flex-1 cursor-pointer accent-[#ff5a00]"
                aria-label="Time of the radar picture"
                aria-valuetext={time}
                min={0}
                max={Math.max(list.length - 1, 1)}
                step={1}
                value={list.indexOf(current)}
                disabled={stale || list.length < 2}
                onChange={(e) => {
                  const f = list[Number(e.target.value)]
                  setPlaying(false)
                  setStopped(f === newest ? null : f.url)
                }}
              />
            </div>
          )}
          <div
            className={`${chip} ml-auto hidden w-[300px] px-3 py-2 lg:block`}
          >
            {legend}
          </div>
        </div>
      </div>
      {/* A small map keeps its whole height for the weather. */}
      <div className="mt-2 rounded-lg bg-[#191d24] px-3 py-2 lg:hidden">
        {legend}
      </div>
      {near && model && (
        <p
          className="mt-2 mb-0 text-sm text-text"
          data-testid="swell-near-site"
        >
          <span className="font-semibold">Waves near the site:</span>{' '}
          {seaWords(near)}.{' '}
          <span className="text-label">
            Model forecast for {formatAt(model.valid, zone)}
            {near.miles >= 1
              ? `, ${Math.round(near.miles)} mi from the site`
              : ''}
            , not a measurement.
          </span>
        </p>
      )}
      {modelled && measured && (
        <p className="mt-2 mb-0 text-sm text-text" data-testid="buoy-measured">
          {measuredLine(measured, sea ? 'waves' : 'wind', zone)}.
        </p>
      )}
      <figcaption className="mt-2 flex flex-wrap justify-between gap-x-6 gap-y-1 text-xs text-label">
        <span>
          Rings are 10 and 30 miles from the site.{' '}
          {windy
            ? 'The wind is a forecast by a weather model for 33 ft above the ground, not a measurement at the site. No color means the model has no value there.'
            : sea
              ? 'Wave height is a forecast by a weather model, not a measurement. Crests move the way the main waves travel, farther apart and faster for a longer period. Color close to the shore is carried in from the nearest forecast point, at most about 30 miles. No color means the model has no waves there, as inland, in many bays and on the Great Lakes.'
              : 'No color means the radars saw no precipitation; they can miss it behind mountains or far from a radar.'}
        </span>
        <span data-testid="radar-map-credits">
          Map{' '}
          <a
            href={MAP_CREDIT.href}
            target="_blank"
            rel="noopener noreferrer"
            className="underline hover:text-text"
          >
            {MAP_CREDIT.label}
          </a>{' '}
          ·{' '}
          {modelled
            ? `Based on NOAA ${model?.source ?? 'forecast'} data`
            : radar.source}
          {modelled && buoys.length > 0
            ? ' · Buoys: NOAA National Data Buoy Center'
            : ''}
        </span>
      </figcaption>
    </figure>
  )
}

/** The colours and what they mean. The bar is made by the function that
 *  colours the map, over the map's own ground. */
function RadarMapLegend({
  scale,
  gradient,
}: {
  scale: SiteRadarMap['scale']
  gradient: string
}) {
  const first = scale[0].dbz
  const span = scale[scale.length - 1].dbz - first
  const at = (dbz: number) => `${((dbz - first) / span) * 100}%`
  return (
    <div
      role="img"
      aria-label={`Radar colors by echo strength, from ${first} dBZ, light, to ${first + span} dBZ, severe. Higher is heavier precipitation.`}
    >
      <div className="mb-1 flex justify-between text-[11px] text-[#c9cfd6]">
        <span>Light</span>
        <span>Moderate</span>
        <span>Heavy</span>
        <span>Severe</span>
      </div>
      <div className="h-2 rounded-full bg-[#191d24]">
        <div className="h-full rounded-full" style={{ background: gradient }} />
      </div>
      <div className="relative mt-1 h-3.5 text-[11px] text-[#a1a8b5] tabular-nums">
        {[20, 30, 40, 50, 60].map((dbz) => (
          <span
            key={dbz}
            className="absolute -translate-x-1/2"
            style={{ left: at(dbz) }}
          >
            {dbz}
          </span>
        ))}
        <span className="absolute right-0">dBZ</span>
      </div>
    </div>
  )
}

/** Wave height's colours, the same way. */
function SwellLegend() {
  const most = SWELL_SCALE[SWELL_SCALE.length - 1].ft
  return (
    <div
      role="img"
      aria-label={`Wave height colors, from calm to ${most} feet and more.`}
    >
      <div className="mb-1 text-[11px] text-[#c9cfd6]">Wave height</div>
      <div className="h-2 rounded-full bg-[#191d24]">
        <div
          className="h-full rounded-full"
          style={{ background: swellGradient() }}
        />
      </div>
      <div className="relative mt-1 h-3.5 text-[11px] text-[#a1a8b5] tabular-nums">
        {SWELL_SCALE.slice(0, -1).map(({ ft }) => (
          <span
            key={ft}
            className={`absolute ${ft ? '-translate-x-1/2' : ''}`}
            style={{ left: `${(ft / most) * 100}%` }}
          >
            {ft}
          </span>
        ))}
        <span className="absolute right-0">{most}+ ft</span>
      </div>
    </div>
  )
}

/** Wind speed's colours, the same way. */
function WindLegend() {
  const most = WIND_SCALE[WIND_SCALE.length - 1].mph
  return (
    <div
      role="img"
      aria-label={`Wind colors by speed, from calm to ${most} miles per hour and more.`}
    >
      <div className="mb-1 text-[11px] text-[#c9cfd6]">Wind speed</div>
      <div className="h-2 rounded-full bg-[#191d24]">
        <div
          className="h-full rounded-full"
          style={{ background: windGradient() }}
        />
      </div>
      <div className="relative mt-1 h-3.5 text-[11px] text-[#a1a8b5] tabular-nums">
        {WIND_SCALE.slice(0, -1).map(({ mph }) => (
          <span
            key={mph}
            className={`absolute ${mph ? '-translate-x-1/2' : ''}`}
            style={{ left: `${(mph / most) * 100}%` }}
          >
            {mph}
          </span>
        ))}
        <span className="absolute right-0">{most}+ mph</span>
      </div>
    </div>
  )
}
