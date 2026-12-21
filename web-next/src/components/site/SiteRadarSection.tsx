import { useEffect, useRef, useState } from 'react'
import { CloudOff, Loader2, Pause, Play } from 'lucide-react'
import type { SiteRadar } from '@/lib/types'
import Button from '@/components/Button'
import { WorkspaceSection } from '@/components/owner/Workspace'
import {
  RadarScale,
  SiteRadarPicture,
} from '@/components/site/SiteRadarPicture'
import { useArchiveImages } from '@/hooks/useArchiveImages'
import { fetchSiteRadar } from '@/lib/api'
import { startPoll } from '@/lib/poll'
import { formatAt } from '@/lib/siteHistory'
import { loopProgress, nextFrame, wantedFrames } from '@/lib/siteRadar'
import { ApiV1Error } from '@/lib/v1/http'

/** NOAA puts out a picture about every two minutes. */
const POLL_MS = 120_000

/**
 * Weather radar around the site (DAN-641): the newest picture, and the last
 * hour as a loop when asked for. Everything comes from our API with the
 * bearer token; nothing here asks anyone else.
 */
export default function SiteRadarSection({
  id,
  zone,
  getToken,
}: {
  id: number
  zone: string
  getToken: () => Promise<string | null>
}) {
  // null: nothing to show (no coordinates, outside the radars' coverage, or
  // refused); 'unavailable': NOAA or the call failed, which must never read
  // as "no rain".
  const [radar, setRadar] = useState<
    SiteRadar | 'unavailable' | null | undefined
  >(undefined)
  const getTokenRef = useRef(getToken)
  getTokenRef.current = getToken

  useEffect(() => {
    let cancelled = false
    const load = () => {
      void (async () => {
        try {
          const next = await fetchSiteRadar(id, await getTokenRef.current())
          if (!cancelled) setRadar(next.data.length > 0 ? next : 'unavailable')
        } catch (err) {
          if (cancelled) return
          const none =
            err instanceof ApiV1Error &&
            (err.status === 404 || err.status === 403)
          setRadar(none ? null : 'unavailable')
        }
      })()
    }
    load()
    const stop = startPoll(load, POLL_MS, true)
    return () => {
      cancelled = true
      stop()
    }
  }, [id])

  if (radar === null || radar === undefined) return null
  return (
    <WorkspaceSection id="site-radar" title="Radar">
      <div className="rounded-xl border border-border bg-surface0 p-4 sm:p-5">
        {radar === 'unavailable' ? (
          <div className="flex items-center gap-2 text-sm text-label">
            <CloudOff size={14} aria-hidden="true" />
            Weather radar is unavailable right now. That does not mean there is
            no rain.
          </div>
        ) : (
          <RadarLoop
            radar={radar}
            zone={zone}
            getToken={() => getTokenRef.current()}
          />
        )}
      </div>
    </WorkspaceSection>
  )
}

function RadarLoop({
  radar,
  zone,
  getToken,
}: {
  radar: SiteRadar
  zone: string
  getToken: () => Promise<string | null>
}) {
  const frames = radar.data
  const newest = frames[frames.length - 1]
  const [playing, setPlaying] = useState(false)
  // The picture stopped at; null follows the newest.
  const [stopped, setStopped] = useState<string | null>(null)

  const { urls, failed, retry } = useArchiveImages(
    wantedFrames(frames, playing || stopped !== null),
    { getToken },
  )
  const { ready, settled } = loopProgress(frames, urls, failed)
  const current = frames.find((f) => f.url === stopped) ?? newest

  // A picture that failed is asked for again when the list is refreshed.
  const failedRef = useRef(failed)
  failedRef.current = failed
  useEffect(() => {
    for (const f of radar.data) if (failedRef.current.has(f.url)) retry(f.url)
  }, [radar, retry])

  const running = playing && settled
  // The first step after Play comes at once, not after the rest on the newest.
  const justStarted = useRef(false)
  useEffect(() => {
    if (!running) return
    const next = nextFrame(ready, current.url)
    if (!next) {
      setPlaying(false)
      return
    }
    const timer = setTimeout(
      () => {
        justStarted.current = false
        setStopped(next.frame.url)
      },
      justStarted.current ? 0 : next.waitMs,
    )
    return () => clearTimeout(timer)
    // `ready` is made anew on every render; the pictures in it change only
    // with `urls`.
  }, [running, current.url, urls, frames])

  const toggle = () => {
    justStarted.current = !playing
    setPlaying(!playing)
    // Paused on the newest: go on following it.
    if (playing && current === newest) setStopped(null)
  }

  const time = formatAt(current.time, zone)
  const src = urls.get(current.url) ?? null
  const note = failed.has(current.url)
    ? 'This picture could not be loaded'
    : 'Loading radar'

  return (
    <figure className="m-0 space-y-3">
      <SiteRadarPicture
        picture={radar.picture}
        src={src}
        note={note}
        label={
          src
            ? `Weather radar around the site, ${time}`
            : `Weather radar around the site: ${note}`
        }
      />
      <figcaption className="space-y-3">
        <div className="flex max-w-[420px] flex-wrap items-center justify-between gap-2">
          <p
            className="mb-0 text-sm font-semibold text-text tabular-nums"
            data-testid="site-radar-time"
          >
            {time}
            {current === newest && (
              <span className="font-normal text-label"> · latest</span>
            )}
          </p>
          <div className="flex items-center gap-2">
            {!playing && current !== newest && (
              <Button
                variant="ghost"
                size="sm"
                onClick={() => setStopped(null)}
                text="Latest"
              />
            )}
            {frames.length > 1 && (
              <Button variant="secondary" size="sm" onClick={toggle}>
                {!playing ? (
                  <Play size={14} aria-hidden="true" />
                ) : settled ? (
                  <Pause size={14} aria-hidden="true" />
                ) : (
                  <Loader2
                    size={14}
                    className="animate-spin"
                    aria-hidden="true"
                  />
                )}
                {playing ? 'Pause' : 'Play last hour'}
              </Button>
            )}
          </div>
        </div>
        <RadarScale scale={radar.scale} />
        <p className="mb-0 text-xs text-label">
          The site is the centre, north is up. Dark means the radars saw no
          precipitation; they can miss it behind mountains or far from a radar.
        </p>
        <p className="mb-0 text-xs text-label">{radar.source}</p>
      </figcaption>
    </figure>
  )
}
