/* ════════════════════════════════════════════════
   Finding a location for the location forms (DAN-635):
   the device's own position, and address suggestions
   from the API. What a pick may change and the wording
   of a failure are pure rules here; the lookup itself is
   /api/v1/addresses/* (lib/api.ts). The API also fills in
   the coordinates of a location saved with an address
   alone, whoever saves it.
   ════════════════════════════════════════════════ */
import { ApiV1Error } from './v1/http'

/** The fields as the forms hold them: strings, blank = not set. */
export type PlaceFields = {
  address: string
  lat: string
  lng: string
  /** The place the coordinates were filled in from. The API is sent this
   *  instead of the coordinates and looks them up itself, so that it can
   *  keep them current (DAN-636). Blank for coordinates typed by hand or
   *  read from the device. */
  placeId: string
}

export type Coordinates = { lat: number; lng: number }

/** A picked suggestion, resolved. */
export type PlaceDetails = {
  address: string
  coordinates: Coordinates
  place_id?: string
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

/** What to ask suggestions for, or null when there is too little to go on. */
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
  if (now.lat.trim() === '' && now.lng.trim() === '') {
    Object.assign(patch, coordinateFields(place.coordinates))
    patch.placeId = place.place_id ?? ''
  }
  return patch
}

/** What a form sends for where the location is. */
export type PositionInput = {
  place_id?: string
  lat?: number | null
  lng?: number | null
}

/**
 * The position a form sends: the place its coordinates came from, or the
 * coordinates typed. In an edit, coordinates that still read as they are
 * `stored` are left out: writing them back would tell the API they were set
 * by hand, and undo a refresh made since the form was opened.
 */
export function positionInput(
  form: Omit<PlaceFields, 'address'>,
  stored?: { lat?: number | null; lng?: number | null },
): PositionInput {
  if (form.placeId) return { place_id: form.placeId }
  const [lat, lng] = [form.lat.trim(), form.lng.trim()]
  if (
    stored &&
    lat === (stored.lat?.toString() ?? '') &&
    lng === (stored.lng?.toString() ?? '')
  ) {
    return {}
  }
  return {
    lat: lat === '' ? null : Number(lat),
    lng: lng === '' ? null : Number(lng),
  }
}

/** What the address found for the device's position changes: a blank address
 *  only, and only while the coordinates are still the ones it is for. */
export function reversePatch(
  now: PlaceFields,
  found: Coordinates,
  address: string,
): Partial<PlaceFields> {
  const at = coordinateFields(found)
  if (now.address.trim() !== '') return {}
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

/* ──── The API's address lookup ──── */

export type Suggestion = { id: string; text: string }

/** The three operations, as `lib/api.ts` calls them. */
export type AddressApi = {
  suggest: (text: string, session: string) => Promise<Array<Suggestion>>
  resolve: (id: string, session: string) => Promise<PlaceDetails>
  addressAt: (c: Coordinates) => Promise<string>
}

export type AddressLookup = {
  suggest: (text: string) => Promise<Array<Suggestion>>
  resolve: (s: Suggestion) => Promise<PlaceDetails>
  addressAt: (c: Coordinates) => Promise<string>
}

/**
 * The address lookup of one open form. One session token covers the typing
 * up to a pick and is then replaced, which is how a whole search is billed
 * as one. Once the server says it has no lookup (503, or 404 from one that
 * is older than it), suggestions are not asked for again: the address is
 * then a plain field.
 */
export function createAddressLookup(
  api: AddressApi,
  newSession: () => string = () => crypto.randomUUID(),
): AddressLookup {
  let session: string | null = null
  let off = false
  return {
    async suggest(text) {
      if (off) return []
      session ??= newSession()
      try {
        return await api.suggest(text, session)
      } catch (err) {
        const status = err instanceof ApiV1Error ? err.status : 0
        off = status === 503 || status === 404
        throw err
      }
    },
    resolve(s) {
      const ended = session ?? newSession()
      session = null
      return api.resolve(s.id, ended)
    },
    addressAt: (c) => api.addressAt(c),
  }
}
