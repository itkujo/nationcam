import { useEffect, useId, useRef, useState } from 'react'
import { LoaderCircle, LocateFixed } from 'lucide-react'
import type {
  AddressLookup,
  PlaceFields,
  Suggestion,
} from '@/lib/locationLookup'
import { FormField } from '@/components/dashboardUi'
import Field, { Input } from '@/components/ui/Field'
import {
  TYPING_SETTLE_MS,
  coordinateFields,
  createAddressLookup,
  foundMessage,
  locate,
  pickPatch,
  reversePatch,
  suggestionQuery,
} from '@/lib/locationLookup'
import { useAuth } from '@/hooks/useAuth'
import { fetchAddressAt, resolveAddress, suggestAddresses } from '@/lib/api'
import { Settler } from '@/lib/settle'

/* ════════════════════════════════════════════════
   Where a location is (DAN-635): one address line, a
   "Find my location" button and the coordinates. Used by
   every location form, the owner's and the staff's. The
   address suggests as you type, from the API; when the
   API has no address lookup it is a plain field. The
   rules are lib/locationLookup.ts.
   ════════════════════════════════════════════════ */

export default function LocationFields({
  value,
  onChange,
}: {
  value: PlaceFields
  onChange: (patch: Partial<PlaceFields>) => void
}) {
  // Answers arrive later than they were asked for: they are judged against
  // what the form says then, not when the request was made.
  const latest = useRef(value)
  latest.current = value
  const change = useRef(onChange)
  change.current = onChange
  const mounted = useRef(true)

  const { getToken } = useAuth()
  const token = useRef(getToken)
  token.current = getToken
  const [lookup] = useState(() =>
    createAddressLookup({
      suggest: async (text, session) =>
        suggestAddresses(text, session, await token.current()),
      resolve: async (id, session) =>
        resolveAddress(id, session, await token.current()),
      addressAt: async (c) => fetchAddressAt(c, await token.current()),
    }),
  )
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])

  const [locating, setLocating] = useState(false)
  const [msg, setMsg] = useState<{ text: string; ok: boolean } | null>(null)

  const apply = (patch: Partial<PlaceFields>) => {
    if (mounted.current && Object.keys(patch).length > 0) {
      // At once, not at the next render: an answer may come before it.
      latest.current = { ...latest.current, ...patch }
      change.current(patch)
    }
  }

  const findMe = async () => {
    setLocating(true)
    setMsg(null)
    const found = await locate(navigator.geolocation)
    if (!mounted.current) return
    setLocating(false)
    if (!found.ok) {
      setMsg({ text: found.message, ok: false })
      return
    }
    apply({ ...coordinateFields(found.coordinates), placeId: '' })
    setMsg({ text: foundMessage(found.accuracy), ok: true })
    if (latest.current.address.trim() === '') {
      try {
        const address = await lookup.addressAt(found.coordinates)
        apply(reversePatch(latest.current, found.coordinates, address))
      } catch {
        // No address for it: the coordinates are what matters.
      }
    }
  }

  const pick = async (s: Suggestion) => {
    apply({ address: s.text })
    try {
      const details = await lookup.resolve(s)
      apply(pickPatch(latest.current, s.text, details))
    } catch {
      // The suggestion's own text stays in the field.
    }
  }

  const typeCoordinate = (patch: Partial<PlaceFields>) => {
    setMsg(null)
    onChange({ ...patch, placeId: '' })
  }

  return (
    <div className="space-y-4">
      <AddressField
        value={value.address}
        lookup={lookup}
        onChange={(address) => onChange({ address })}
        onPick={(s) => void pick(s)}
      />
      <div>
        <button
          type="button"
          onClick={() => void findMe()}
          disabled={locating}
          className="inline-flex h-10 items-center gap-2 rounded-md border border-border px-3.5 text-sm font-medium text-text transition-colors duration-150 hover:bg-surface1 disabled:opacity-60"
        >
          {locating ? (
            <LoaderCircle size={16} className="animate-spin" />
          ) : (
            <LocateFixed size={16} />
          )}
          {locating ? 'Finding your location…' : 'Find my location'}
        </button>
        <p
          role="status"
          className={`mb-0 mt-1.5 text-xs ${
            msg && !msg.ok ? 'text-live' : 'text-subtext0'
          }`}
        >
          {msg?.text ??
            'If you are at the site now, this fills in its coordinates. They turn on weather, lightning and alerts.'}
        </p>
      </div>
      <div className="grid gap-4 sm:grid-cols-2">
        <FormField
          label="Latitude (optional)"
          type="number"
          value={value.lat}
          onChange={(lat) => typeCoordinate({ lat })}
          placeholder="29.277"
        />
        <FormField
          label="Longitude (optional)"
          type="number"
          value={value.lng}
          onChange={(lng) => typeCoordinate({ lng })}
          placeholder="-89.354"
        />
      </div>
    </div>
  )
}

/** The address line: a combobox over the suggestions, which is a plain field
 *  while there are none. */
function AddressField({
  value,
  lookup,
  onChange,
  onPick,
}: {
  value: string
  lookup: AddressLookup
  onChange: (v: string) => void
  onPick: (s: Suggestion) => void
}) {
  const id = useId()
  const [suggestions, setSuggestions] = useState<Array<Suggestion>>([])
  const [active, setActive] = useState(-1)
  // Bumped whenever the answers on their way stop being wanted.
  const wanted = useRef(0)
  const settler = useRef<Settler<string> | null>(null)

  const close = () => {
    wanted.current += 1
    settler.current?.cancel()
    setSuggestions([])
    setActive(-1)
  }

  useEffect(() => {
    const s = new Settler<string>(TYPING_SETTLE_MS, (query) => {
      const mine = ++wanted.current
      lookup.suggest(query).then(
        (found) => {
          if (wanted.current !== mine) return
          setSuggestions(found)
          setActive(-1)
        },
        () => {
          // No answer: the field is still a field.
          if (wanted.current === mine) setSuggestions([])
        },
      )
    })
    settler.current = s
    return () => {
      wanted.current += 1
      s.cancel()
    }
  }, [lookup])

  const type = (typed: string) => {
    onChange(typed)
    const query = suggestionQuery(typed)
    if (query) settler.current?.push(query)
    else close()
  }
  const choose = (s: Suggestion) => {
    close()
    onPick(s)
  }
  const onKeyDown = (e: React.KeyboardEvent) => {
    if (suggestions.length === 0) return
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      const n = suggestions.length
      const step = e.key === 'ArrowDown' ? 1 : -1
      // -1 is "nothing chosen", between the last and the first.
      setActive(((active + 1 + step + n + 1) % (n + 1)) - 1)
    } else if (e.key === 'Enter' && active >= 0) {
      e.preventDefault()
      choose(suggestions[active])
    } else if (e.key === 'Escape') {
      e.preventDefault()
      close()
    }
  }

  const open = suggestions.length > 0
  return (
    <Field label="Address" htmlFor={id}>
      <div className="relative">
        <Input
          id={id}
          type="text"
          role="combobox"
          aria-autocomplete="list"
          aria-expanded={open}
          aria-controls={`${id}-list`}
          aria-activedescendant={active >= 0 ? `${id}-${active}` : undefined}
          autoComplete="off"
          value={value}
          onChange={(e) => type(e.target.value)}
          onKeyDown={onKeyDown}
          onBlur={close}
          placeholder="Optional"
        />
        {open && (
          <div className="absolute inset-x-0 top-full z-20 mt-1 overflow-hidden rounded-md border border-border bg-surface0 shadow-lg">
            <ul
              id={`${id}-list`}
              role="listbox"
              aria-label="Address suggestions"
              className="m-0 list-none p-0"
            >
              {suggestions.map((s, i) => (
                <li
                  key={s.id}
                  id={`${id}-${i}`}
                  role="option"
                  aria-selected={i === active}
                  // Keeps the focus in the field, so its blur does not close
                  // the list before the click lands.
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={() => choose(s)}
                  onMouseEnter={() => setActive(i)}
                  className={`cursor-pointer px-3.5 py-2.5 text-sm text-text ${
                    i === active ? 'bg-surface1' : ''
                  }`}
                >
                  {s.text}
                </li>
              ))}
            </ul>
            {/* The API's suggestions are Google's, which requires its name
                beside them. */}
            <p
              translate="no"
              className="mb-0 border-t border-border bg-white px-3.5 py-1.5 text-right font-sans text-xs font-normal whitespace-nowrap text-[#5E5E5E]"
            >
              Google Maps
            </p>
          </div>
        )}
      </div>
    </Field>
  )
}
