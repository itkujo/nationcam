import type { Map as MapLibre, StyleSpecification } from 'maplibre-gl'
import type { MapView } from '@/lib/mapView'
import { overlayBefore } from '@/lib/baseMap'

/** One property of one layer of the base map, and what it was in the style. */
export type LookChange = {
  layer: string
  property: string
  value: unknown
  /** The style's own value; undefined puts the library's default back. */
  was: unknown
}

/** Where a view's layers go in the base map, and what of it changes. */
export type Look = { before: string | undefined; changes: Array<LookChange> }

/** What the style says about the look under a model's colour (its metadata
 *  `nationcam:model`, AGENTS.md "Base map"). */
type ModelLook = {
  before?: Partial<Record<MapView, string>>
  labels?: Record<string, unknown>
  lines?: Record<string, Record<string, unknown>>
  'swell-ground'?: Record<string, Record<string, unknown>>
}

/**
 * How the base map looks for a view (DAN-660). The radar's is the style as it
 * is, its colour under the highways. Wind and swell colour the whole map, so
 * they go lower and the lines and names above them are made brighter: the
 * coast, borders and main roads, and every name with a dark edge. The swell
 * goes under the land itself, so the land shape cuts it off at the shore, and
 * the water is made see-through over it. Everything comes from the style; a
 * layer it does not have is left out.
 */
export function mapLook(style: StyleSpecification, view: MapView): Look {
  const plain = overlayBefore(style)
  if (view === 'radar') return { before: plain, changes: [] }
  const model = ((style.metadata as Record<string, unknown> | undefined)?.[
    'nationcam:model'
  ] ?? {}) as ModelLook
  const byId = new Map(style.layers.map((l) => [l.id, l]))
  const changes: Array<LookChange> = []
  const change = (id: string, set: Record<string, unknown>) => {
    const layer = byId.get(id)
    if (!layer) return
    for (const [property, value] of Object.entries(set)) {
      const was =
        property === 'visibility'
          ? (layer.layout?.visibility ?? 'visible')
          : (layer as { paint?: Record<string, unknown> }).paint?.[property]
      changes.push({ layer: id, property, value, was })
    }
  }
  for (const l of style.layers)
    if (l.type === 'symbol') change(l.id, model.labels ?? {})
  for (const [id, set] of Object.entries(model.lines ?? {})) change(id, set)
  if (view === 'swell')
    for (const [id, set] of Object.entries(model['swell-ground'] ?? {}))
      change(id, set)
  const lower = model.before?.[view]
  return {
    before: lower && byId.has(lower) ? lower : plain,
    changes,
  }
}

/** The part of a map a look needs. */
export type Lookable = Pick<MapLibre, 'setPaintProperty' | 'setLayoutProperty'>

/** Puts a look's changes on the map, or with `back` takes them off again. */
export function applyLook(
  m: Lookable,
  changes: Array<LookChange>,
  back = false,
): void {
  for (const c of changes) {
    const value = back ? c.was : c.value
    // The style's own names and values, so the library's types cannot know them.
    if (c.property === 'visibility')
      m.setLayoutProperty(c.layer, c.property, value as never)
    else m.setPaintProperty(c.layer, c.property as never, value as never)
  }
}
