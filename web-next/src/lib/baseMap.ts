import type { StyleSpecification } from 'maplibre-gl'

/** NationCam's own base map (DAN-646), for any page that draws a map. The
 *  style, tiles and letters all come from our API through `/_site`: nobody
 *  else is asked, so nobody else learns where someone is looking. */

/** Where the style is read from; its other addresses are relative to this. */
export const STYLE_PATH = '/catalogue/map/style'

/** The credit OpenStreetMap's licence asks for, on or beside every map. */
export const MAP_CREDIT = {
  label: '© OpenStreetMap',
  href: 'https://www.openstreetmap.org/copyright',
}

/** The base map's layer that weather goes under, so that highways, borders
 *  and names stay readable over it. */
export function overlayBefore(style: StyleSpecification): string | undefined {
  const id = (style.metadata as Record<string, unknown> | undefined)?.[
    'nationcam:overlay-before'
  ]
  return style.layers.some((l) => l.id === id) ? (id as string) : undefined
}

/**
 * The style with its addresses made whole, which the map library needs.
 * `styleUrl` is where the style itself was read. An address that is not
 * relative, or a source that is not plain tiles, would let the browser ask
 * someone else: it throws, and the page shows its fallback.
 */
export function resolveStyle(
  style: StyleSpecification,
  styleUrl: string,
): StyleSpecification {
  const dir = styleUrl.slice(0, styleUrl.lastIndexOf('/') + 1)
  const whole = (path: string | undefined): string => {
    if (!path || !/^[a-z][a-z0-9-]*\/[^:\\]*$/.test(path) || /\.\./.test(path))
      throw new Error('base map: an address in the style is not our own')
    return dir + path
  }
  const sources: StyleSpecification['sources'] = {}
  for (const [name, source] of Object.entries(style.sources)) {
    if (source.type !== 'vector' || source.url || !source.tiles)
      throw new Error('base map: a source in the style is not our own')
    sources[name] = { ...source, tiles: source.tiles.map(whole) }
  }
  if (style.sprite) throw new Error('base map: the style has a sprite')
  return { ...style, glyphs: whole(style.glyphs), sources }
}
