import { describe, expect, it, vi } from 'vitest'
import {
  coordinateFields,
  createAddressLookup,
  foundMessage,
  locate,
  locateErrorMessage,
  pickPatch,
  positionInput,
  reversePatch,
  suggestionQuery,
} from './locationLookup'
import { ApiV1Error } from './v1/http'

const blank = { address: '', lat: '', lng: '', placeId: '' }
const marina = {
  address: '237 Sports Marina Rd, Venice, LA 70091, USA',
  coordinates: { lat: 29.2770001234, lng: -89.354 },
  place_id: 'gp1',
}

describe('pickPatch', () => {
  const picked = 'Venice Marina, Sports Marina Road, Venice, LA'

  it('fills the address and, when both are blank, the coordinates', () => {
    expect(pickPatch({ ...blank, address: picked }, picked, marina)).toEqual({
      address: marina.address,
      lat: '29.277',
      lng: '-89.354',
      placeId: 'gp1',
    })
  })

  it('names no place when the API named none', () => {
    const { place_id: _, ...older } = marina
    expect(
      pickPatch({ ...blank, address: picked }, picked, older).placeId,
    ).toBe('')
  })

  it('never touches coordinates that are set, even one of them', () => {
    for (const at of [
      { lat: '30', lng: '-90' },
      { lat: '30', lng: '' },
      { lat: '', lng: '-90' },
      { lat: '0', lng: '0' },
    ]) {
      expect(
        pickPatch({ ...blank, address: picked, ...at }, picked, marina),
      ).toEqual({ address: marina.address })
    }
  })

  it('changes nothing when the address was edited or cleared since', () => {
    expect(pickPatch(blank, picked, marina)).toEqual({})
    expect(pickPatch({ ...blank, address: 'other' }, picked, marina)).toEqual(
      {},
    )
  })

  it('keeps the suggestion text when the address comes back empty', () => {
    expect(
      pickPatch({ ...blank, address: picked }, picked, {
        ...marina,
        address: '',
      }),
    ).toMatchObject({ address: picked, lat: '29.277' })
  })
})

describe('reversePatch', () => {
  const found = { lat: 29.277, lng: -89.354 }
  const at = coordinateFields(found)

  it('fills a blank address', () => {
    expect(
      reversePatch({ ...blank, address: ' ', ...at }, found, 'A St'),
    ).toEqual({
      address: 'A St',
    })
  })

  it('leaves a written address, and moved coordinates alone', () => {
    expect(
      reversePatch({ ...blank, address: 'Mine', ...at }, found, 'A St'),
    ).toEqual({})
    expect(
      reversePatch({ ...blank, lat: '1', lng: at.lng }, found, 'A St'),
    ).toEqual({})
  })
})

describe('positionInput', () => {
  const typed = { lat: ' 29.5', lng: '-89', placeId: '' }

  it('sends the place the coordinates came from, never both', () => {
    const picked = { lat: '29.277', lng: '-89.354', placeId: 'gp1' }
    expect(positionInput(picked)).toEqual({ place_id: 'gp1' })
    expect(positionInput(picked, { lat: 29.277, lng: -89.354 })).toEqual({
      place_id: 'gp1',
    })
  })

  it('sends typed coordinates, and null for blank ones', () => {
    expect(positionInput(typed)).toEqual({ lat: 29.5, lng: -89 })
    expect(positionInput(blank)).toEqual({ lat: null, lng: null })
    expect(positionInput(blank, { lat: 1, lng: 2 })).toEqual({
      lat: null,
      lng: null,
    })
    expect(positionInput(typed, { lat: 29.5, lng: -89.1 })).toEqual({
      lat: 29.5,
      lng: -89,
    })
  })

  it('leaves out what an edit did not change', () => {
    expect(positionInput(typed, { lat: 29.5, lng: -89 })).toEqual({})
    expect(positionInput(blank, { lat: null, lng: null })).toEqual({})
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
  function setup(answer: () => Promise<Array<{ id: string; text: string }>>) {
    const calls: Array<Array<unknown>> = []
    let n = 0
    const lookup = createAddressLookup(
      {
        suggest: (...a) => {
          calls.push(['suggest', ...a])
          return answer()
        },
        resolve: (...a) => {
          calls.push(['resolve', ...a])
          return Promise.resolve(marina)
        },
        addressAt: (...a) => {
          calls.push(['addressAt', ...a])
          return Promise.resolve(marina.address)
        },
      },
      () => `s${++n}`,
    )
    return { calls, lookup }
  }
  const hit = { id: 'p1', text: 'Venice Marina' }

  it('uses one session token per search and a new one after a pick', async () => {
    const { calls, lookup } = setup(() => Promise.resolve([hit]))
    await lookup.suggest('ven')
    expect(await lookup.suggest('venice')).toEqual([hit])
    expect(await lookup.resolve(hit)).toEqual(marina)
    await lookup.suggest('grand isle')
    expect(calls).toEqual([
      ['suggest', 'ven', 's1'],
      ['suggest', 'venice', 's1'],
      ['resolve', 'p1', 's1'],
      ['suggest', 'grand isle', 's2'],
    ])
  })

  it('stops asking once the server has no lookup', async () => {
    for (const status of [503, 404]) {
      const { calls, lookup } = setup(() =>
        Promise.reject(new ApiV1Error(status, 'unavailable', 'x', null)),
      )
      await expect(lookup.suggest('ven')).rejects.toThrow()
      expect(await lookup.suggest('venice')).toEqual([])
      expect(calls).toHaveLength(1)
    }
  })

  it('keeps asking after a failure that passes', async () => {
    for (const status of [502, 429]) {
      const { calls, lookup } = setup(() =>
        Promise.reject(new ApiV1Error(status, 'x', 'x', null)),
      )
      await expect(lookup.suggest('ven')).rejects.toThrow()
      await expect(lookup.suggest('venice')).rejects.toThrow()
      expect(calls).toHaveLength(2)
    }
  })
})
