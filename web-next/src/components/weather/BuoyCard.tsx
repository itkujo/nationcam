import { X } from 'lucide-react'
import type { NearBuoy } from '@/lib/buoys'
import { milesWords, waterWords, waveWords, windWords } from '@/lib/buoys'
import { formatAt } from '@/lib/siteHistory'

/**
 * One buoy's latest measurements (DAN-661), opened from its marker on the
 * map. Always "measured", with the buoy, its distance and the time, so it is
 * never read as the model's colour beneath it.
 */
export default function BuoyCard({
  buoy,
  zone,
  onClose,
}: {
  buoy: NearBuoy
  zone: string
  onClose: () => void
}) {
  const rows: Array<[string, string | null]> = [
    ['Waves', waveWords(buoy)],
    ['Wind', windWords(buoy)],
    ['Water', waterWords(buoy)],
  ]
  return (
    <section
      aria-label={`Buoy ${buoy.id}, measured`}
      data-testid="buoy-card"
      className="pointer-events-auto w-[300px] max-w-full rounded-lg border border-white/10 bg-[#0c0e12]/90 px-3 py-2.5 text-sm text-[#f3f2ec] shadow-lg backdrop-blur-sm"
    >
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <h3 className="m-0 text-sm font-semibold">Buoy {buoy.id}</h3>
          {buoy.name && (
            <p
              className="m-0 truncate text-xs text-[#c9cfd6]"
              title={buoy.name}
            >
              {buoy.name}
            </p>
          )}
        </div>
        <button
          type="button"
          onClick={onClose}
          aria-label="Close the buoy's card"
          className="-mt-1 -mr-1.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-md hover:bg-white/10 focus-visible:outline-2 focus-visible:outline-[#ff5a00]"
        >
          <X size={14} aria-hidden="true" />
        </button>
      </div>
      <p className="mt-1.5 mb-2 text-xs text-[#a1a8b5] tabular-nums">
        Measured {formatAt(buoy.time, zone)} · {milesWords(buoy.miles)}
      </p>
      <dl className="m-0 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 tabular-nums">
        {rows.map(([label, value]) => (
          <div key={label} className="contents">
            <dt className="text-[#a1a8b5]">{label}</dt>
            <dd className="m-0">
              {value ?? <span className="text-[#a1a8b5]">not reported</span>}
            </dd>
          </div>
        ))}
      </dl>
      <p className="mt-2 mb-0 text-[11px] text-[#a1a8b5]">
        Measured by the buoy, all at that time. NOAA National Data Buoy Center.
      </p>
    </section>
  )
}
