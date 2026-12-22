export type MapView = 'radar' | 'wind' | 'swell'

/**
 * The view the site map shows (DAN-657). Someone's click wins; with none, it is
 * the wind once its picture is in hand, and the radar until then and whenever
 * there is no wind, so the map never shows an empty wind view while it waits.
 * Swell (DAN-658) is only ever shown when clicked.
 * Nothing is stored: every visit starts without a click.
 */
export function mapView(
  chosen: MapView | null,
  wind: { offered: boolean; ready: boolean },
): MapView {
  if (chosen) return chosen
  return wind.offered && wind.ready ? 'wind' : 'radar'
}
