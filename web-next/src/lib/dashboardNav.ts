// The customer dashboard's sections: which views `/dashboard` has (the
// `?view=` values), which account is shown (`?account=`), and the sidebar's
// grouping for the account in view. Pure, so vitest covers it.

import type { MyAccount } from '@/lib/types'
import { isBilled, stateLabel } from '@/lib/billing'
import { isUnpaidAccount } from '@/lib/onboarding'
import { cameraStill } from '@/lib/stills'
import { privateVideoPath } from '@/lib/api'

/** Views drawn inside `/dashboard` itself. */
export const DASHBOARD_VIEWS = [
  'overview',
  'locations',
  'cameras',
  'team',
  'tokens',
] as const

export type DashboardView = (typeof DASHBOARD_VIEWS)[number]

export const DEFAULT_DASHBOARD_VIEW: DashboardView = 'overview'

/** Every row the sidebar can show: a view of `/dashboard`, or a link out. */
export type DashboardNavId =
  | DashboardView
  | 'overwatch'
  | 'billing'
  | 'add-camera'
  | 'accounts'
  | 'new-company'
  | 'staff'

export interface DashboardNavItem {
  id: DashboardNavId
  label: string
}

export interface DashboardNavGroup {
  title: string
  items: Array<DashboardNavItem>
}

const LABELS: Record<DashboardNavId, string> = {
  overview: 'Overview',
  overwatch: 'Overwatch wall',
  locations: 'Sites & locations',
  cameras: 'Cameras',
  team: 'Team',
  tokens: 'API tokens',
  billing: 'Billing',
  'add-camera': 'Add camera',
  accounts: 'Your accounts',
  'new-company': 'New company account',
  staff: 'Staff console',
}

export function dashboardNavLabel(id: DashboardNavId): string {
  return LABELS[id]
}

/** The view a `?view=` value names; anything unknown lands on Overview. */
export function viewFromSearch(raw: unknown): DashboardView {
  return typeof raw === 'string' &&
    (DASHBOARD_VIEWS as ReadonlyArray<string>).includes(raw)
    ? (raw as DashboardView)
    : DEFAULT_DASHBOARD_VIEW
}

/** A `?account=` value as an account id, or undefined. */
export function accountFromSearch(raw: unknown): number | undefined {
  const n = typeof raw === 'string' ? Number(raw) : raw
  return typeof n === 'number' && Number.isInteger(n) && n > 0 ? n : undefined
}

/** The search params for a view and account: Overview of the first account
 *  is the bare `/dashboard`. */
export function searchForView(
  view: DashboardView,
  account?: number,
): { view?: DashboardView; account?: number } {
  return {
    ...(view === DEFAULT_DASHBOARD_VIEW ? {} : { view }),
    ...(account === undefined ? {} : { account }),
  }
}

/** Personal account first, then shared ones by name. */
export function sortAccounts(accounts: Array<MyAccount>): Array<MyAccount> {
  return [...accounts].sort(
    (a, b) =>
      Number(b.personal) - Number(a.personal) || a.name.localeCompare(b.name),
  )
}

/** The account to show. An address that names an account the caller has
 *  wins. Otherwise: the one last chosen in this browser (`remembered`) if
 *  the caller still belongs to it; else the first account that has cameras;
 *  else the first that has locations; else the first. The counts are the
 *  ones `GET /accounts` carries on each account. Null only for a brand-new
 *  user with no account at all. */
export function pickAccount(
  sorted: Array<MyAccount>,
  wanted: number | undefined,
  remembered: number | null = null,
): MyAccount | null {
  const byId = (id: number | null | undefined) =>
    id == null ? undefined : sorted.find((a) => a.account_id === id)
  return (
    byId(wanted) ??
    byId(remembered) ??
    sorted.find((a) => a.video_count > 0) ??
    sorted.find((a) => a.sublocation_count > 0) ??
    sorted.at(0) ??
    null
  )
}

/** The other accounts that hold cameras, most cameras first, when the one in
 *  view holds none: where to point someone who opened an empty account.
 *  Empty when the open account has cameras or there is nowhere else. */
export function camerasElsewhere(
  accounts: Array<MyAccount>,
  shown: MyAccount | null,
): Array<MyAccount> {
  if (shown === null || shown.video_count > 0) return []
  return accounts
    .filter((a) => a.account_id !== shown.account_id && a.video_count > 0)
    .sort((a, b) => b.video_count - a.video_count)
}

/** One card of the "Your accounts" page: what to print for an account. */
export function accountCard(a: MyAccount): {
  name: string
  role: 'admin' | 'viewer'
  counts: string
  status: string
} {
  const n = (k: number, one: string, many: string) =>
    `${k} ${k === 1 ? one : many}`
  return {
    name: accountName(a),
    role: a.role,
    counts: `${n(a.video_count, 'camera', 'cameras')} · ${n(a.sublocation_count, 'site', 'sites')}`,
    status: [
      a.plan ? `${a.plan.name} plan` : '',
      isBilled(a.billing.state) ? stateLabel(a.billing.state) : '',
    ]
      .filter(Boolean)
      .join(' · '),
  }
}

const ACCOUNT_KEY = 'nationcam.dashboard.account'

/** The account last chosen in the switcher here; every access guarded
 *  (private windows, blocked storage), as in lib/wall.ts. */
export function loadDashboardAccount(): number | null {
  try {
    const n = Number(window.localStorage.getItem(ACCOUNT_KEY))
    return Number.isInteger(n) && n > 0 ? n : null
  } catch {
    return null
  }
}

export function saveDashboardAccount(id: number): void {
  try {
    window.localStorage.setItem(ACCOUNT_KEY, String(id))
  } catch {
    /* the choice just isn't remembered */
  }
}

/** How an account is named on screen: a personal one is always "Personal". */
export function accountName(account: MyAccount | null): string {
  return account === null || account.personal ? 'Personal' : account.name
}

/** True when the caller administers the account. A brand-new user with no
 *  account yet administers the personal account their first location makes. */
export function administers(account: MyAccount | null): boolean {
  return account === null || account.role === 'admin'
}

/** The views this account has for this caller. An unpaid company account
 *  is a shell: no locations or cameras until it is on a plan. Team and API
 *  tokens are for the account's admins. */
export function viewsFor(account: MyAccount | null): Array<DashboardView> {
  const shell = isUnpaidAccount(account)
  const admin = account !== null && administers(account)
  return DASHBOARD_VIEWS.filter((v) => {
    if (v === 'locations' || v === 'cameras') return !shell
    if (v === 'team' || v === 'tokens') return admin
    return true
  })
}

/** The view to draw: the one asked for when this account has it, else
 *  Overview (switching to a viewer account never lands on Team). */
export function viewFor(
  account: MyAccount | null,
  view: DashboardView,
): DashboardView {
  return viewsFor(account).includes(view) ? view : DEFAULT_DASHBOARD_VIEW
}

/** The sidebar for the account in view. */
export function dashboardNav({
  account,
  isStaff,
  accountCount = 1,
}: {
  account: MyAccount | null
  /** How many accounts the caller belongs to: with more than one the
   *  sidebar links the page that lists them all. */
  accountCount?: number
  /** NationCam staff: adds the console link. */
  isStaff: boolean
}): Array<DashboardNavGroup> {
  const views = viewsFor(account)
  const item = (id: DashboardNavId) => ({ id, label: LABELS[id] })
  const has = (v: DashboardView) => views.includes(v)

  const workspace: Array<DashboardNavItem> = [
    item('overview'),
    item('overwatch'),
  ]
  if (has('locations')) workspace.push(item('locations'))
  if (has('cameras')) workspace.push(item('cameras'))

  const acct: Array<DashboardNavItem> = []
  if (has('team')) acct.push(item('team'))
  if (has('tokens')) acct.push(item('tokens'))
  if (account !== null && isBilled(account.billing.state))
    acct.push(item('billing'))

  const shortcuts: Array<DashboardNavItem> = []
  if (has('cameras') && administers(account)) shortcuts.push(item('add-camera'))
  if (accountCount > 1) shortcuts.push(item('accounts'))
  shortcuts.push(item('new-company'))
  if (isStaff) shortcuts.push(item('staff'))

  return [
    { title: 'Workspace', items: workspace },
    { title: 'Account', items: acct },
    { title: 'Shortcuts', items: shortcuts },
  ].filter((g) => g.items.length > 0)
}

/* ──── Camera thumbnails ──── */

/** Where a dashboard row's 320-wide still comes from: the public still for a
 *  public camera in an approved place (no bearer, shared cache), the
 *  bearer-only route for anything else that has one, nothing for a camera
 *  with no still (pending, rejected, off) or a frozen one (the API refuses
 *  its stills). Same rule as the Overwatch tile. */
export function ownerThumbSource(v: {
  video_id: number
  status: string
  service?: string
  visibility?: string
  sublocation_visibility?: string
  sublocation_status: string
  state_slug: string
  sublocation_slug: string
  slug: string
}): { kind: 'public'; url: string } | { kind: 'private'; path: string } | null {
  if (v.service === 'frozen') return null
  if (v.status !== 'active' && v.status !== 'paused') return null
  const isPrivate =
    v.visibility === 'private' || v.sublocation_visibility === 'private'
  if (
    !isPrivate &&
    v.sublocation_status === 'approved' &&
    v.state_slug &&
    v.sublocation_slug &&
    v.slug
  )
    return {
      kind: 'public',
      url: cameraStill(v.state_slug, v.sublocation_slug, v.slug, 320),
    }
  return {
    kind: 'private',
    path: privateVideoPath(v.video_id, 'snapshot.jpg?w=320'),
  }
}

/* ──── Page state guards ──── */

export type DashboardPhase = 'loading' | 'error' | 'ready'

/** What `/dashboard` may draw. Until one load has worked the page knows
 *  nothing about the caller's accounts, so a failed first load is an error
 *  with a retry, never an empty Personal account (whose forms would create
 *  one). A later reload that fails keeps the data already shown. */
export function dashboardPhase(s: {
  loaded: boolean
  loadError: string | null
}): DashboardPhase {
  if (s.loaded) return 'ready'
  return s.loadError ? 'error' : 'loading'
}

/** The account a "Leave" confirm is about, only while that account is still
 *  the one in view: Back/Forward or the switcher dismisses it rather than
 *  pointing it at another account. */
export function leaveTargetFor<TAccount extends { account_id: number }>(
  target: TAccount | null,
  shown: { account_id: number } | null,
): TAccount | null {
  return target !== null && shown?.account_id === target.account_id
    ? target
    : null
}

/** A meter's `aria-valuenow`: never past its max (an account over its seats
 *  still says "12 / 10" in text), never below 0. */
export function meterNow(used: number, max: number): number {
  return Math.max(0, Math.min(used, max))
}

/* ──── Overview figures ──── */

interface CameraLike {
  status: string
  service?: string
}

/** The Overview's camera and site figures. A frozen camera is not live
 *  whatever its status says, and "All in service" only when every camera
 *  is live. */
export function overviewFigures(
  cameras: Array<CameraLike>,
  sites: Array<{ status: string }>,
) {
  const frozen = cameras.filter((c) => c.service === 'frozen').length
  const on = cameras.filter((c) => c.service !== 'frozen')
  const count = (s: string) => on.filter((c) => c.status === s).length
  const live = count('active')
  const paused = count('paused')
  const pending = count('pending')
  const rejected = count('rejected')
  const off = count('inactive')
  const cameraNote =
    [
      frozen > 0 && `${frozen} frozen`,
      paused > 0 && `${paused} paused`,
      pending > 0 && `${pending} in review`,
      rejected > 0 && `${rejected} rejected`,
      off > 0 && `${off} switched off`,
    ]
      .filter(Boolean)
      .join(' · ') ||
    (cameras.length === 0 ? 'No cameras yet' : 'All in service')

  const sitesPending = sites.filter((s) => s.status === 'pending').length
  const sitesRejected = sites.filter((s) => s.status === 'rejected').length
  const siteNote =
    [
      sitesPending > 0 && `${sitesPending} in review`,
      sitesRejected > 0 && `${sitesRejected} rejected`,
    ]
      .filter(Boolean)
      .join(' · ') || (sites.length === 0 ? 'No sites yet' : 'All approved')

  return {
    live,
    total: cameras.length,
    cameraNote,
    sites: sites.length,
    siteNote,
  }
}

/** Who is signed in, as a React key: the pages below a sign-in gate are
 *  keyed by it, so another person signing in in this tab never inherits
 *  the last one's accounts, frames or stills. Stable through the auth
 *  state's loading flicker. */
export function identityKey(
  user: { sub?: string | null; username?: string | null } | null,
): string {
  return user?.sub ?? user?.username ?? ''
}
