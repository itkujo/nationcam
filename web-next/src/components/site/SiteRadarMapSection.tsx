import { useEffect, useRef, useState } from 'react'
import { Loader2 } from 'lucide-react'
import type RadarMapComponent from '@/components/site/RadarMap'
import type { SiteRadarMapData } from '@/hooks/useSiteRadarMap'
import { WorkspaceSection } from '@/components/owner/Workspace'

/**
 * The site page's radar as a map (DAN-646), over the page's full width. The
 * map library is fetched only when the card comes near the screen; when it
 * cannot be, the page goes back to the picture card.
 */
export default function SiteRadarMapSection({
  zone,
  ...data
}: SiteRadarMapData & { zone: string }) {
  const place = useRef<HTMLDivElement>(null)
  const [Card, setCard] = useState<typeof RadarMapComponent | null>(null)
  const failRef = useRef(data.onFail)
  failRef.current = data.onFail

  useEffect(() => {
    if (!place.current) return
    let over = false
    // Awaited, not `import().then(ok, failed)`: the bundler moves such a
    // chain inside its own loader, whose failures would then go unseen.
    const load = async () => {
      try {
        const { default: loaded } = await import('@/components/site/RadarMap')
        if (!over) setCard(() => loaded)
      } catch {
        if (!over) failRef.current()
      }
    }
    const near = new IntersectionObserver(
      (entries) => {
        if (!entries.some((e) => e.isIntersecting)) return
        near.disconnect()
        void load()
      },
      { rootMargin: '400px' },
    )
    near.observe(place.current)
    return () => {
      over = true
      near.disconnect()
    }
  }, [])

  const { grid, site, scale } = data.radar
  return (
    <WorkspaceSection id="site-radar" title="Weather map">
      <div ref={place}>
        {Card ? (
          // Another place, or other colours, is another map.
          <Card
            key={JSON.stringify([grid, site, scale])}
            zone={zone}
            {...data}
          />
        ) : (
          <div
            className="flex h-[460px] items-center justify-center rounded-xl border border-border bg-[#191d24] sm:h-[540px] xl:h-[620px]"
            role="status"
            aria-label="Loading the weather map"
          >
            <Loader2
              size={18}
              className="animate-spin text-[#a1a8b5]"
              aria-hidden="true"
            />
          </div>
        )}
      </div>
    </WorkspaceSection>
  )
}
