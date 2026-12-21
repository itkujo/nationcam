import type { SiteRadar } from '@/lib/types'
import { radarRings } from '@/lib/siteRadar'

/**
 * One radar picture with the site and the 10 and 30 mile rings drawn over it,
 * north up. The ground is plain and always dark: there is no map under it,
 * because fetching one would tell a third party where the site is. `src` is
 * null while there is no picture to show, and `note` then says why: an empty
 * square would read as "no rain".
 */
export function SiteRadarPicture({
  picture: p,
  src,
  label,
  note,
}: {
  picture: SiteRadar['picture']
  src: string | null
  label: string
  note?: string
}) {
  const halo = {
    paintOrder: 'stroke' as const,
    stroke: '#0b111b',
    strokeWidth: 4,
    strokeLinejoin: 'round' as const,
  }
  return (
    <svg
      viewBox={`0 0 ${p.width_px} ${p.height_px}`}
      role="img"
      aria-label={label}
      className="block h-auto w-full max-w-[420px] rounded-md"
      style={{ background: '#0b111b' }}
      data-testid="site-radar"
    >
      {src && (
        <image
          href={src}
          width={p.width_px}
          height={p.height_px}
          style={{ imageRendering: 'pixelated' }}
        />
      )}
      {radarRings(p).map((ring) => (
        <g key={ring.miles}>
          {/* A dark line under a light one: seen on any radar colour. */}
          <circle
            cx={p.site_x}
            cy={p.site_y}
            r={ring.r}
            fill="none"
            stroke="#0b111b"
            strokeWidth={5}
            strokeOpacity={0.7}
          />
          <circle
            cx={p.site_x}
            cy={p.site_y}
            r={ring.r}
            fill="none"
            stroke="#fff"
            strokeWidth={2}
            strokeDasharray={ring.miles === 10 ? undefined : '8 6'}
          />
          <text
            x={ring.labelX}
            y={ring.labelY}
            fontSize="17"
            fill="#fff"
            fontFamily="var(--font-mono)"
            {...halo}
          >
            {ring.miles} mi
          </text>
        </g>
      ))}
      <text
        x={p.site_x}
        y={20}
        textAnchor="middle"
        fontSize="17"
        fill="#fff"
        fontFamily="var(--font-mono)"
        {...halo}
      >
        N
      </text>
      <circle
        cx={p.site_x}
        cy={p.site_y}
        r={6}
        fill="#fff"
        stroke="#0b111b"
        strokeWidth={3}
      />
      {!src && note && (
        <text
          x={p.site_x}
          y={p.site_y + 34}
          textAnchor="middle"
          fontSize="17"
          fill="#fff"
          {...halo}
        >
          {note}
        </text>
      )}
    </svg>
  )
}

/** What the colours mean: echo strength, marked every 10 dBZ. */
export function RadarScale({ scale }: { scale: SiteRadar['scale'] }) {
  if (scale.length === 0) return null
  return (
    <div>
      <div className="flex max-w-[420px]" aria-hidden="true">
        {scale.map((s) => (
          <div key={s.dbz} className="min-w-0 flex-1">
            <div className="h-2.5" style={{ background: s.color }} />
            <div className="mt-1 h-3 overflow-visible font-mono text-[10px] leading-3 whitespace-nowrap text-label tabular-nums">
              {s.dbz % 10 === 0 ? s.dbz : ''}
            </div>
          </div>
        ))}
      </div>
      <p className="mt-1 mb-0 text-xs text-label">
        Echo strength in dBZ. Higher is heavier precipitation.
      </p>
    </div>
  )
}
