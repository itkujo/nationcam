import type { AdPlacement } from '@/lib/types'

/**
 * The banner slots, in the order the admin form lists them. The values are
 * the API's (`AdPlacements` in api/internal/apiv1/adsense.go); `mobile` is
 * the horizontal slot above the footer, which shows at every width and keeps
 * the name it was first stored under.
 *
 * This describes the slots for the people who fill them. What a Google ad
 * asks Google for in each one is decided by the API (`AdSenseUnit`), and
 * `google` here must say the same thing in words.
 */
export interface AdPlacementSpec {
  value: AdPlacement
  label: string
  /** Where on the page, and on which pages. */
  where: string
  /** The box on a screen 1280px wide or wider. */
  desktop: string
  /** The box on a phone. */
  phone: string
  /** What our own creative should be. */
  ownHtml: string
  /** What a Google ad is asked for here. */
  google: string
}

export const AD_PLACEMENTS: Array<AdPlacementSpec> = [
  {
    value: 'left',
    label: 'Left rail',
    where:
      'Beside the page on the left, every public page except the home page. Stays in view while the page scrolls.',
    desktop: '160 × 600',
    phone: 'Not shown under 1280px',
    ownHtml: '160 × 600 exactly.',
    google: 'A fixed 160 × 600 skyscraper.',
  },
  {
    value: 'right',
    label: 'Right rail',
    where:
      'Beside the page on the right, every public page except the home page. Stays in view while the page scrolls.',
    desktop: '160 × 600',
    phone: 'Not shown under 1280px',
    ownHtml: '160 × 600 exactly.',
    google: 'A fixed 160 × 600 skyscraper.',
  },
  {
    value: 'top',
    label: 'Top of page',
    where:
      'Under the first thing on the page: below the player on camera, location and state pages, above the first state on All locations, below the live wall on the home page.',
    desktop: '728 × 90 (the column is 640 to 1000px wide)',
    phone: '320 × 100 or 320 × 50',
    ownHtml:
      '728 × 90, as an image or markup that shrinks to 320px wide. A fixed 728px creative is cut off on a phone.',
    google:
      'A horizontal ad as wide as the column, never full-bleed, so it stays a slim strip.',
  },
  {
    value: 'inline',
    label: 'In the page',
    where:
      'Between sections further down: after every fourth state on All locations, and before the list of states on the home page.',
    desktop: '728 × 90 (the column is 640 to 1000px wide)',
    phone: '320 × 100 or 320 × 50',
    ownHtml:
      '728 × 90, as an image or markup that shrinks to 320px wide. A fixed 728px creative is cut off on a phone.',
    google:
      'A horizontal ad as wide as the column, never full-bleed, so it stays a slim strip.',
  },
  {
    value: 'mobile',
    label: 'Bottom of page',
    where: 'Above the footer on every public page, at every width.',
    desktop: 'Up to 970 × 250',
    phone: '300 × 250 or 336 × 280',
    ownHtml:
      '970 × 250 or 728 × 90, as an image or markup that shrinks to 300px wide.',
    google:
      'Google picks the shape: a billboard on a desktop, a full-width block on a phone.',
  },
]

const BY_VALUE = new Map(AD_PLACEMENTS.map((p) => [p.value as string, p]))

export function isAdPlacement(p: string | undefined): p is AdPlacement {
  return p !== undefined && BY_VALUE.has(p)
}

export function adPlacementSpec(p: string): AdPlacementSpec | undefined {
  return BY_VALUE.get(p)
}

/** "Top of page" for `top`; the value itself for one this build lacks. */
export function adPlacementLabel(p: string): string {
  return BY_VALUE.get(p)?.label ?? p
}

/**
 * The AdSense ad unit id in what staff typed or pasted: the id itself, or the
 * whole unit code from the AdSense console (its `data-ad-slot`). '' when
 * there is none. The API checks it again.
 */
export function adSenseSlotFrom(text: string): string {
  const t = text.trim()
  if (/^\d{6,20}$/.test(t)) return t
  const m = /data-ad-slot\s*=\s*["']?(\d{6,20})/.exec(t)
  return m ? m[1] : ''
}

/** Every `inline` position in a list of `count` groups: after each `every`. */
export function inlineAdAfter(
  index: number,
  count: number,
  every = 4,
): boolean {
  const n = index + 1
  return n % every === 0 && n < count
}
