/* ════════════════════════════════════════════════
   Finding a location for the location forms (DAN-635):
   the device's own position, and Google's address
   suggestions. The rules (what a pick may change, the
   wording of a failure) are pure; Google's script is
   asked for only by `createAddressLookup(...).load()`,
   which a form calls when it opens, and never without a
   key. Everything typed or found goes from the browser
   to Google and nowhere else.
   ════════════════════════════════════════════════ */

/** The three fields as the forms hold them: strings, blank = not set. */
export type PlaceFields = { address: string; lat: string; lng: string }

export type Coordinates = { lat: number; lng: number }

/** What Google said about a picked suggestion. */
export type PlaceDetails = {
  address: string | null
  coordinates: Coordinates | null
}

/** Shorter input than this is not worth a request. */
export const MIN_QUERY = 3
/** How long typing must rest before suggestions are asked for. */
export const TYPING_SETTLE_MS = 250

/* ──── Rules ──── */

/** Six decimals: about 10 cm, and no `29.277000000000001` in the field. */
export function coordinateText(n: number): string {
  return String(Number(n.toFixed(6)))
}

export function coordinateFields(
  c: Coordinates,
): Pick<PlaceFields, 'lat' | 'lng'> {
  return { lat: coordinateText(c.lat), lng: coordinateText(c.lng) }
}

/** What to ask Google for, or null when there is too little to go on. */
export function suggestionQuery(typed: string): string | null {
  const q = typed.trim()
  return q.length >= MIN_QUERY ? q : null
}

/**
 * What a picked address changes. `picked` is the suggestion's own text,
 * which was put in the field when it was chosen; if the field says anything
 * else by the time the details arrive, the person has moved on and nothing
 * changes. Coordinates win over an address: they are filled only when both
 * are blank, never replaced.
 */
export function pickPatch(
  now: PlaceFields,
  picked: string,
  place: PlaceDetails,
): Partial<PlaceFields> {
  if (now.address !== picked) return {}
  const patch: Partial<PlaceFields> = { address: place.address || picked }
  if (place.coordinates && now.lat.trim() === '' && now.lng.trim() === '') {
    Object.assign(patch, coordinateFields(place.coordinates))
  }
  return patch
}

/** What the address found for the device's position changes: a blank address
 *  only, and only while the coordinates are still the ones it is for. */
export function reversePatch(
  now: PlaceFields,
  found: Coordinates,
  address: string | null,
): Partial<PlaceFields> {
  const at = coordinateFields(found)
  if (!address || now.address.trim() !== '') return {}
  if (now.lat !== at.lat || now.lng !== at.lng) return {}
  return { address }
}

/** Said after the position was filled in. A computer without GPS can be
 *  miles out, so a rough fix says how rough. */
export function foundMessage(accuracyMeters: number): string {
  if (!(accuracyMeters > 200)) return 'Coordinates set to where you are now.'
  const miles = accuracyMeters / 1609.344
  const text =
    miles < 1 ? 'a mile' : `${Math.ceil(miles)} mile${miles > 1 ? 's' : ''}`
  return `Coordinates set, but this device only knows its position to within ${text}. Check them before you save.`
}

const UNSUPPORTED =
  'This browser cannot share its location. Type the address or the coordinates instead.'

/** Why the position could not be had (`GeolocationPositionError.code`). */
export function locateErrorMessage(code: number | undefined): string {
  switch (code) {
    case 1:
      return 'Your browser did not allow NationCam to see your location. Allow it in the browser’s site settings, or type the coordinates.'
    case 3:
      return 'Finding your location took too long. Try again, or type the coordinates.'
    default:
      return 'Your location could not be found. Try again, or type the coordinates.'
  }
}

/* ──── The device's position ──── */

export type Located =
  | { ok: true; coordinates: Coordinates; accuracy: number }
  | { ok: false; message: string }

/** Asks the browser where the device is. Never rejects. */
export function locate(
  geolocation: Pick<Geolocation, 'getCurrentPosition'> | undefined,
): Promise<Located> {
  return new Promise((resolve) => {
    if (!geolocation) {
      resolve({ ok: false, message: UNSUPPORTED })
      return
    }
    geolocation.getCurrentPosition(
      ({ coords }) =>
        resolve({
          ok: true,
          coordinates: { lat: coords.latitude, lng: coords.longitude },
          accuracy: coords.accuracy,
        }),
      (err) => resolve({ ok: false, message: locateErrorMessage(err.code) }),
      { enableHighAccuracy: true, timeout: 15_000, maximumAge: 0 },
    )
  })
}

/* ──── Google ──── */

// The parts of the Maps JavaScript API used here (Places API (New) and the
// geocoder); no types package for four calls.
type LatLng = { lat: () => number; lng: () => number }
type GooglePlace = {
  formattedAddress?: string | null
  location?: LatLng | null
  fetchFields: (o: { fields: Array<string> }) => Promise<unknown>
}
type GooglePrediction = {
  placeId: string
  text: { text: string }
  toPlace: () => GooglePlace
}
type PlacesLibrary = {
  AutocompleteSessionToken: new () => object
  AutocompleteSuggestion: {
    fetchAutocompleteSuggestions: (request: {
      input: string
      region: string
      sessionToken: object
    }) => Promise<{
      suggestions: Array<{ placePrediction?: GooglePrediction | null }>
    }>
  }
}
type GeocodingLibrary = {
  Geocoder: new () => {
    geocode: (request: {
      location: Coordinates
    }) => Promise<{ results: Array<{ formatted_address: string }> }>
  }
}
export type ImportLibrary = {
  (name: 'places'): Promise<PlacesLibrary>
  (name: 'geocoding'): Promise<GeocodingLibrary>
}

export type Suggestion = {
  id: string
  text: string
  details: () => Promise<PlaceDetails>
}

export interface AddressLookup {
  /** Fetch Google's script now, so the first suggestion is quick. */
  load: () => void
  suggest: (input: string) => Promise<Array<Suggestion>>
  /** The address at a position, or null when Google has none. */
  addressAt: (c: Coordinates) => Promise<string | null>
}

export function mapsScriptUrl(key: string, callback: string): string {
  const query = new URLSearchParams({
    key,
    v: 'weekly',
    loading: 'async',
    callback,
  })
  return `https://maps.googleapis.com/maps/api/js?${query}`
}

const CALLBACK = '__ncMapsReady'
let mapsPromise: Promise<ImportLibrary> | null = null

/** Adds Google's script to the page, once. A failure is forgotten, so the
 *  next call tries again. */
function loadMaps(key: string): Promise<ImportLibrary> {
  mapsPromise ??= new Promise<ImportLibrary>((resolve, reject) => {
    const script = document.createElement('script')
    const w = window as unknown as Record<string, unknown>
    w[CALLBACK] = () => {
      const { maps } = w.google as { maps: { importLibrary: ImportLibrary } }
      resolve(maps.importLibrary.bind(maps))
    }
    script.src = mapsScriptUrl(key, CALLBACK)
    script.async = true
    script.onerror = () => {
      script.remove()
      mapsPromise = null
      reject(new Error('Google Maps could not be loaded'))
    }
    document.head.append(script)
  })
  return mapsPromise
}

/**
 * The address lookup for one open form, or null with no key: the address is
 * then a plain field and nothing is ever requested. One session token covers
 * the typing up to a pick and is then replaced, which is how Google bills a
 * whole search as one.
 */
export function createAddressLookup(
  key: string | undefined,
  loadLibrary: (key: string) => Promise<ImportLibrary> = loadMaps,
): AddressLookup | null {
  const trimmed = key?.trim()
  if (!trimmed) return null
  let session: object | null = null

  return {
    load() {
      loadLibrary(trimmed)
        .then((importLibrary) => importLibrary('places'))
        .catch(() => {})
    },
    async suggest(input) {
      const importLibrary = await loadLibrary(trimmed)
      const { AutocompleteSessionToken, AutocompleteSuggestion } =
        await importLibrary('places')
      session ??= new AutocompleteSessionToken()
      const { suggestions } =
        await AutocompleteSuggestion.fetchAutocompleteSuggestions({
          input,
          region: 'us',
          sessionToken: session,
        })
      return suggestions.flatMap(({ placePrediction: p }) =>
        p
          ? {
              id: p.placeId,
              text: p.text.text,
              details: async () => {
                session = null
                const place = p.toPlace()
                await place.fetchFields({
                  fields: ['formattedAddress', 'location'],
                })
                return {
                  address: place.formattedAddress ?? null,
                  coordinates: place.location
                    ? { lat: place.location.lat(), lng: place.location.lng() }
                    : null,
                }
              },
            }
          : [],
      )
    },
    async addressAt(location) {
      const importLibrary = await loadLibrary(trimmed)
      const { Geocoder } = await importLibrary('geocoding')
      const { results } = await new Geocoder().geocode({ location })
      return results.length > 0 ? results[0].formatted_address : null
    },
  }
}
