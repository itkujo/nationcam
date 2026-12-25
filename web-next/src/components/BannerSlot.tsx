import { useEffect, useRef, useState } from 'react'
import type { AdPlacement, ServedAd } from '@/lib/types'
import { adClickUrl, fetchBannerAd, recordAdImpression } from '@/lib/api'

interface BannerSlotProps {
  placement: AdPlacement
  /** Page scope — pass whatever the current page knows (at most one). */
  videoId?: number
  sublocationId?: number
  stateId?: number
  className?: string
  /**
   * A CSS media query the slot needs, for a slot its `className` hides at
   * other widths. While it does not match, no ad is asked for and nothing is
   * rendered: an ad network cannot size a unit inside a hidden box, and a
   * request for an ad nobody can see lowers the unit's fill figures.
   */
  media?: string
}

/**
 * The `top` and `inline` slots: a strip centred in the column it sits in.
 * Each page adds its own spacing. Nothing is rendered when no ad is sold.
 */
export const IN_PAGE_SLOT = 'flex w-full justify-center'

/**
 * True when pasted unit code asks for its own ad (`adsbygoogle.push`), as
 * AdSense's snippet does. A second push for the same unit is refused by the
 * library with an error, so `injectCreative` only adds one when this is false.
 */
export function pushesItself(html: string): boolean {
  return /adsbygoogle\b[^<]*\.push\s*\(/i.test(html)
}

/**
 * Injects admin-authored banner HTML into `host` so that any embedded
 * `<script>` actually executes. Setting `innerHTML` alone does NOT run scripts
 * (per the HTML spec), so every script node is recreated. For AdSense creatives
 * we then fire the `adsbygoogle` push the tag expects.
 *
 * SECURITY: `html` is trusted, admin-only content that can ONLY originate from
 * the `/ads/banner` endpoint (rows are created behind admin RBAC — `admin`
 * scope required). It is never user input, and injection is scoped to this one
 * container, so this deliberate `innerHTML` is safe.
 */
export function injectCreative(host: HTMLElement, html: string): void {
  host.innerHTML = html
  host.querySelectorAll('script').forEach((old) => {
    // Pasted AdSense unit code ships its own copy of the library loader tag,
    // but the root layout already loads it once on every public page. Slots
    // re-inject on every client-side navigation (prev/next, search), so
    // recreating that tag here would stack a fresh copy each time. Drop it
    // whenever the library is already present outside this slot.
    if (
      /adsbygoogle\.js/i.test(old.src) &&
      Array.from(
        document.querySelectorAll<HTMLScriptElement>(
          'script[src*="adsbygoogle.js"]',
        ),
      ).some((s) => !host.contains(s))
    ) {
      old.remove()
      return
    }
    const script = document.createElement('script')
    for (const attr of Array.from(old.attributes)) {
      script.setAttribute(attr.name, attr.value)
    }
    script.textContent = old.textContent
    old.replaceWith(script)
  })
  if (/adsbygoogle/i.test(html) && !pushesItself(html)) {
    try {
      const w = window as unknown as { adsbygoogle?: Array<unknown> }
      w.adsbygoogle = w.adsbygoogle || []
      w.adsbygoogle.push({})
    } catch {
      /* loader not ready / no fill — the tag retries itself, nothing to do */
    }
  }
}

/**
 * A single banner ad slot. Fetches the creative for its placement + page scope
 * and renders NOTHING on 204 (no empty box — the layout must look intentional
 * with or without an ad). Reused for every slot on every page.
 */
export default function BannerSlot({
  placement,
  videoId,
  sublocationId,
  stateId,
  className,
  media,
}: BannerSlotProps) {
  const [ad, setAd] = useState<ServedAd | null>(null)
  // A slot with a media query starts off (the server cannot know the width).
  const [shown, setShown] = useState(!media)
  const hostRef = useRef<HTMLDivElement>(null)
  const impressedRef = useRef(false)

  useEffect(() => {
    if (!media) {
      setShown(true)
      return
    }
    const query = window.matchMedia(media)
    const sync = () => setShown(query.matches)
    sync()
    query.addEventListener('change', sync)
    return () => query.removeEventListener('change', sync)
  }, [media])

  // Fetch (client-only) whenever placement/scope changes.
  useEffect(() => {
    let cancelled = false
    impressedRef.current = false
    setAd(null)
    if (!shown) return
    fetchBannerAd({ placement, videoId, sublocationId, stateId }).then(
      (next) => {
        if (!cancelled) setAd(next)
      },
    )
    return () => {
      cancelled = true
    }
  }, [placement, videoId, sublocationId, stateId, shown])

  // Inject + execute the creative once we have one.
  useEffect(() => {
    const host = hostRef.current
    if (!host || !ad) return
    injectCreative(host, ad.html_code)
    return () => {
      host.innerHTML = ''
    }
  }, [ad])

  // Record an impression the first time the slot is actually on screen — rail
  // and mobile slots can start below the fold.
  useEffect(() => {
    const host = hostRef.current
    if (!host || !ad || impressedRef.current) return
    // No IntersectionObserver (very old / locked-down browsers): the creative
    // did render, so count it rather than dropping the billing row.
    if (typeof IntersectionObserver === 'undefined') {
      impressedRef.current = true
      recordAdImpression(ad.ad_id, videoId)
      return
    }
    const io = new IntersectionObserver(
      (entries) => {
        if (
          entries.some((e) => e.isIntersecting && e.intersectionRatio >= 0.5) &&
          !impressedRef.current
        ) {
          impressedRef.current = true
          recordAdImpression(ad.ad_id, videoId)
          io.disconnect()
        }
      },
      { threshold: 0.5 },
    )
    io.observe(host)
    return () => io.disconnect()
  }, [ad, videoId])

  if (!ad) return null

  // AdSense records and routes its own clicks, so we must NOT wrap it. Only
  // direct-sold HTML that carries a click_url gets routed through our tracker.
  const isAdSense = /adsbygoogle/i.test(ad.html_code)
  // A responsive unit takes the width of its box, and a box centred in a flex
  // row has none of its own: without `w-full` the unit is 0px wide and the
  // network refuses it ("No slot size for availableWidth=0"). A fixed-size
  // unit is centred in it. Our own creative is kept inside the column, and
  // an image in it scales down on a narrow screen.
  const creative = (
    <div
      ref={hostRef}
      className={
        isAdSense
          ? 'w-full text-center'
          : 'max-w-full [&_img]:h-auto [&_img]:max-w-full'
      }
    />
  )

  return (
    <aside className={className} aria-label="Advertisement">
      {!isAdSense && ad.click_url ? (
        <a
          href={adClickUrl(ad.ad_id, videoId)}
          target="_blank"
          rel="noopener noreferrer sponsored"
          className="block max-w-full min-w-0 no-underline"
        >
          {creative}
        </a>
      ) : (
        creative
      )}
    </aside>
  )
}
