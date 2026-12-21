import { describe, expect, it, vi } from 'vitest'
import {
  coordinateFields,
  createAddressLookup,
  foundMessage,
  locate,
  locateErrorMessage,
  mapsScriptUrl,
  pickPatch,
  reversePatch,
  suggestionQuery,
} from './locationLookup'
import type { ImportLibrary } from './locationLookup'

const blank = { address: '', lat: '', lng: '' }
const marina = {
  address: '237 Sports Marina Rd, Venice, LA 70091, USA',
  coordinates: { lat: 29.2770001234, lng: -89.354 },
}

describe('pickPatch', () => {
  const picked = 'Venice Marina, Sports Marina Road, Venice, LA'

  it('fills the address and, when both are blank, the coordinates', () => {
    expect(pickPatch({ ...blank, address: picked }, picked, marina)).toEqual({
      address: marina.address,
      lat: '29.277',
      lng: '-89.354',
    })
  })

  it('never touches coordinates that are set, even one of them', () => {
    for (const at of [
      { lat: '30', lng: '-90' },
      { lat: '30', lng: '' },
      { lat: '', lng: '-90' },
      { lat: '0', lng: '0' },
    ]) {
      expect(pickPatch({ address: picked, ...at }, picked, marina)).toEqual({
        address: marina.address,
      })
    }
  })

  it('changes nothing when the address was edited or cleared since', () => {
    expect(pickPatch(blank, picked, marina)).toEqual({})
    expect(pickPatch({ ...blank, address: 'other' }, picked, marina)).toEqual(
      {},
    )
  })

  it('keeps the suggestion text and leaves coordinates when Google has none', () => {
    expect(
      pickPatch({ ...blank, address: picked }, picked, {
        address: null,
        coordinates: null,
      }),
    ).toEqual({ address: picked })
  })
})

describe('reversePatch', () => {
  const found = { lat: 29.277, lng: -89.354 }
  const at = coordinateFields(found)

  it('fills a blank address', () => {
    expect(reversePatch({ address: ' ', ...at }, found, 'A St')).toEqual({
      address: 'A St',
    })
  })

  it('leaves a written address, moved coordinates and no result alone', () => {
    expect(reversePatch({ address: 'Mine', ...at }, found, 'A St')).toEqual({})
    expect(
      reversePatch({ ...blank, lat: '1', lng: at.lng }, found, 'A St'),
    ).toEqual({})
    expect(reversePatch({ address: '', ...at }, found, null)).toEqual({})
  })
})

describe('small rules', () => {
  it('rounds coordinates to six decimals', () => {
    expect(coordinateFields({ lat: 29.12345678, lng: -0.0000001 })).toEqual({
      lat: '29.123457',
      lng: '0',
    })
  })

  it('asks only once there is something to search for', () => {
    expect(suggestionQuery('  23 ')).toBeNull()
    expect(suggestionQuery(' 237 ')).toBe('237')
  })

  it('says how rough a rough position is', () => {
    expect(foundMessage(30)).toBe('Coordinates set to where you are now.')
    expect(foundMessage(900)).toContain('within a mile')
    expect(foundMessage(5000)).toContain('within 4 miles')
  })

  it('has a different message for a refusal, a timeout and the rest', () => {
    const said = [1, 2, 3].map(locateErrorMessage)
    expect(new Set(said).size).toBe(3)
    expect(said[0]).toContain('did not allow')
    expect(said[2]).toContain('too long')
    expect(locateErrorMessage(undefined)).toBe(said[1])
  })
})

describe('locate', () => {
  it('gives the position', async () => {
    const getCurrentPosition = vi.fn((ok: PositionCallback) =>
      ok({
        coords: { latitude: 1.5, longitude: -2.5, accuracy: 12 },
      } as GeolocationPosition),
    )
    expect(await locate({ getCurrentPosition })).toEqual({
      ok: true,
      coordinates: { lat: 1.5, lng: -2.5 },
      accuracy: 12,
    })
  })

  it('gives a message, never a rejection, on refusal or no support', async () => {
    const refused = await locate({
      getCurrentPosition: (_, fail) =>
        fail?.({ code: 1 } as GeolocationPositionError),
    })
    expect(refused).toEqual({ ok: false, message: locateErrorMessage(1) })
    const none = await locate(undefined)
    expect(none.ok).toBe(false)
  })
})

describe('createAddressLookup', () => {
  function google() {
    const tokens: Array<object> = []
    const requests: Array<{ input: string; sessionToken: object }> = []
    const fields: Array<Array<string>> = []
    const place = {
      formattedAddress: marina.address,
      location: { lat: () => 29.277, lng: () => -89.354 },
      fetchFields: (o: { fields: Array<string> }) => {
        fields.push(o.fields)
        return Promise.resolve()
      },
    }
    const libraries = {
      places: {
        AutocompleteSessionToken: class {
          constructor() {
            tokens.push(this)
          }
        },
        AutocompleteSuggestion: {
          fetchAutocompleteSuggestions: (r: (typeof requests)[number]) => {
            requests.push(r)
            return Promise.resolve({
              suggestions: [
                {
                  placePrediction: {
                    placeId: 'p1',
                    text: { text: 'Venice Marina' },
                    toPlace: () => place,
                  },
                },
                { placePrediction: null },
              ],
            })
          },
        },
      },
      geocoding: {
        Geocoder: class {
          geocode({ location }: { location: { lat: number } }) {
            return location.lat === 0
              ? Promise.reject(new Error('ZERO_RESULTS'))
              : Promise.resolve({
                  results: [{ formatted_address: marina.address }],
                })
          }
        },
      },
    }
    const load = vi.fn(() =>
      Promise.resolve(((name: 'places' | 'geocoding') =>
        Promise.resolve(libraries[name])) as unknown as ImportLibrary),
    )
    return { load, tokens, requests, fields }
  }

  it('is nothing at all without a key, and loads nothing', () => {
    const g = google()
    for (const key of [undefined, '', '  ']) {
      expect(createAddressLookup(key, g.load)).toBeNull()
    }
    expect(g.load).not.toHaveBeenCalled()
  })

  it('loads Google only when asked to', () => {
    const g = google()
    const lookup = createAddressLookup(' k ', g.load)
    expect(g.load).not.toHaveBeenCalled()
    lookup?.load()
    expect(g.load).toHaveBeenCalledWith('k')
  })

  it('uses one session token per search and a new one after a pick', async () => {
    const g = google()
    const lookup = createAddressLookup('k', g.load)!
    await lookup.suggest('ven')
    const [hit, ...rest] = await lookup.suggest('venice')
    expect(rest).toEqual([])
    expect(hit.text).toBe('Venice Marina')
    expect(g.tokens).toHaveLength(1)
    expect(g.requests[1].sessionToken).toBe(g.requests[0].sessionToken)

    expect(await hit.details()).toEqual({
      address: marina.address,
      coordinates: { lat: 29.277, lng: -89.354 },
    })
    expect(g.fields).toEqual([['formattedAddress', 'location']])
    await lookup.suggest('grand isle')
    expect(g.tokens).toHaveLength(2)
    expect(g.requests[2].sessionToken).toBe(g.tokens[1])
  })

  it('finds the address at a position', async () => {
    const lookup = createAddressLookup('k', google().load)!
    expect(await lookup.addressAt({ lat: 29, lng: -89 })).toBe(marina.address)
    await expect(lookup.addressAt({ lat: 0, lng: 0 })).rejects.toThrow()
  })
})

describe('mapsScriptUrl', () => {
  it('is the async Maps JavaScript API with the key encoded', () => {
    const url = new URL(mapsScriptUrl('a&b', 'cb'))
    expect(url.origin + url.pathname).toBe(
      'https://maps.googleapis.com/maps/api/js',
    )
    expect(url.searchParams.get('key')).toBe('a&b')
    expect(url.searchParams.get('loading')).toBe('async')
  })
})
