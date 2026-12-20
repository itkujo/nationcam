import { Link, createFileRoute } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'
import {
  CloudSun,
  LayoutGrid,
  Pause,
  RefreshCw,
  Snowflake,
  VideoOff,
} from 'lucide-react'
import type {
  CameraService,
  MyAccount,
  OwnerVideoStatus,
  Visibility,
} from '@/lib/types'
import type { Projection } from '@/lib/dewarp/projection'
import { isPrivateCamera } from '@/lib/types'
import { photoEvery } from '@/lib/capture'
import { useAuth } from '@/hooks/useAuth'
import { identityKey } from '@/lib/dashboardNav'
import { usePrivateImage } from '@/hooks/usePrivateImage'
import { buttonClasses } from '@/components/Button'
import MemberArchive from '@/components/owner/MemberArchive'
import SiteConditions from '@/components/site/SiteConditions'
import StreamPlayer from '@/components/StreamPlayer'
import { StatusPill, VisibilityPill } from '@/components/owner/ownerUi'
import BillingBanner from '@/components/owner/BillingBanner'
import {
  AuthPending,
  SignInCard,
  WorkspaceHeader,
  WorkspaceLoading,
  WorkspaceNotice,
  WorkspacePage,
  crumbLink,
} from '@/components/owner/Workspace'
import { fetchMyAccounts, fetchMyVideo, privateVideoPath } from '@/lib/api'

/**
 * The page a member opens from /dashboard to watch a camera they can view —
 * private ones included (DAN-383). The live player asks for its stream token
 * with the caller's bearer token; the latest still and the archive come from
 * the bearer-authenticated `/private/videos/{id}/…` routes and are shown from
 * object URLs, since an `<img>` cannot send a header. The archive
 * (`components/owner/MemberArchive.tsx`) is the public camera page's still
 * viewer (`SnapshotStrip`, in its member mode, with the timeline) over one day
 * at a time, with day stepping and a calendar. DAN-207's Overwatch links here.
 *
 * `/dashboard_` (trailing underscore) keeps this route out of the dashboard's
 * layout: it is its own page, at `/dashboard/cameras/$videoId`.
 */
export const Route = createFileRoute('/dashboard_/cameras/$videoId')({
  ssr: false,
  component: PrivateCameraRoute,
})

/** What the page needs of a camera; `OwnerVideo` and the admin `Video` both fit. */
interface WatchCamera {
  video_id: number
  title: string
  src: string
  type: string
  status: OwnerVideoStatus
  state_name: string
  sublocation_name: string
  sublocation_id?: number | null
  visibility?: Visibility
  sublocation_visibility?: Visibility | ''
  projection?: Projection | null
  capture_interval_minutes?: number
  account_id?: number | null
  service?: CameraService
}

/* ════════════════════════════════════════════════
   Auth gate — same shape as /dashboard
   ════════════════════════════════════════════════ */

function PrivateCameraRoute() {
  const { videoId } = Route.useParams()
  const { isAuthenticated, isLoading, login, user } = useAuth()

  // The auth state may report loading more than once; once the first
  // check settles, never unmount the page for it (see routes/dashboard.tsx).
  const authSettled = useRef(false)
  if (!isLoading) authSettled.current = true

  if (!authSettled.current) return <AuthPending />

  if (!isAuthenticated)
    return (
      <SignInCard
        text="This camera is only available to its team."
        onLogin={login}
      />
    )

  return <PrivateCameraPage key={identityKey(user)} id={Number(videoId)} />
}

/* ════════════════════════════════════════════════
   Page
   ════════════════════════════════════════════════ */

function PrivateCameraPage({ id }: { id: number }) {
  const { getToken, isAdmin } = useAuth()
  const [camera, setCamera] = useState<WatchCamera | null>(null)
  // The caller's accounts, for the billing warning of this camera's account.
  const [accounts, setAccounts] = useState<Array<MyAccount>>([])
  const [state, setState] = useState<'loading' | 'ready' | 'missing' | 'error'>(
    'loading',
  )
  const [error, setError] = useState('')

  // Fetch once per camera. Deliberately not keyed on isAdmin: the loading
  // flicker described in routes/dashboard.tsx would refetch in a loop.
  useEffect(() => {
    const run = { cancelled: false }
    setState('loading')
    ;(async () => {
      try {
        const token = await getToken()
        // One call answers for a member (the same rule the private image
        // routes enforce) and for NationCam staff, who may open any camera
        // for support. Anyone else gets "not found".
        const found: WatchCamera | null = await fetchMyVideo(id, token)
        if (run.cancelled) return
        setCamera(found)
        setState(found ? 'ready' : 'missing')
        // Only the warning needs these; the page works without them.
        if (found) {
          fetchMyAccounts(token)
            .then((list) => {
              if (!run.cancelled) setAccounts(list)
            })
            .catch(() => undefined)
        }
      } catch (err) {
        if (run.cancelled) return
        setError(err instanceof Error ? err.message : 'Failed to load.')
        setState('error')
      }
    })()
    return () => {
      run.cancelled = true
    }
  }, [id])

  const crumbs = (title: string, site?: { id: number; name: string }) => [
    <Link key="d" to="/dashboard" className={crumbLink}>
      Dashboard
    </Link>,
    site ? (
      <Link
        key="s"
        to="/dashboard/sites/$locationId"
        params={{ locationId: String(site.id) }}
        className={crumbLink}
      >
        {site.name}
      </Link>
    ) : (
      <Link key="o" to="/dashboard/overwatch" className={crumbLink}>
        Overwatch
      </Link>
    ),
    title,
  ]

  if (state === 'loading') {
    return (
      <WorkspacePage crumbs={crumbs('Camera')}>
        <WorkspaceLoading />
      </WorkspacePage>
    )
  }

  if (state !== 'ready' || !camera) {
    return (
      <WorkspacePage crumbs={crumbs('Camera')}>
        <WorkspaceNotice
          icon={<VideoOff size={18} />}
          title={
            state === 'error'
              ? 'Could not load this camera'
              : 'Camera not found'
          }
          action={
            <Link
              to="/dashboard"
              className={buttonClasses({ variant: 'primary' })}
            >
              Back to my cameras
            </Link>
          }
        >
          {state === 'error'
            ? error
            : "It doesn't exist, or your account doesn't have access to it."}
        </WorkspaceNotice>
      </WorkspacePage>
    )
  }

  const site =
    camera.sublocation_id != null
      ? {
          id: camera.sublocation_id,
          name: camera.sublocation_name || 'Site',
        }
      : undefined

  return (
    <WorkspacePage crumbs={crumbs(camera.title, site)}>
      <WorkspaceHeader
        eyebrow={isPrivateCamera(camera) ? 'Private camera' : 'Camera'}
        title={camera.title}
        badges={
          <>
            <StatusPill status={camera.status} />
            <VisibilityPill isPrivate={isPrivateCamera(camera)} />
          </>
        }
        meta={
          <span className="font-mono text-xs">
            {camera.state_name}
            {camera.sublocation_name ? ` · ${camera.sublocation_name}` : ''}
            {' · '}
            {photoEvery(camera.capture_interval_minutes)}
          </span>
        }
        actions={
          <>
            {site && (
              <Link
                to="/dashboard/sites/$locationId"
                params={{ locationId: String(site.id) }}
                className={buttonClasses({ variant: 'secondary', size: 'sm' })}
                data-testid="site-page-link"
              >
                <CloudSun size={14} />
                Site weather and history
              </Link>
            )}
            <Link
              to="/dashboard/overwatch"
              className={buttonClasses({ variant: 'secondary', size: 'sm' })}
            >
              <LayoutGrid size={14} />
              Overwatch
            </Link>
          </>
        }
      />

      <BillingBanner
        accounts={accounts}
        only={camera.account_id ?? -1}
        className="mb-6"
      />

      {/* A frozen camera (DAN-627) is refused its stream, stills and frames
          by the API, so none is asked for. NationCam staff still see it. */}
      {camera.service === 'frozen' && !isAdmin ? (
        <FrozenSection />
      ) : (
        <div className="space-y-10">
          <LiveSection camera={camera} getToken={getToken} />
          {/* Keyed by location: a camera at another location gets a fresh
              panel, so nothing shown or polled belongs to the previous one. */}
          {camera.sublocation_id != null && (
            <SiteConditions
              key={camera.sublocation_id}
              locationId={camera.sublocation_id}
              name={camera.sublocation_name}
              getToken={getToken}
              title="Conditions here"
            />
          )}
          <MemberArchive
            videoId={camera.video_id}
            title={camera.title}
            every={photoEvery(camera.capture_interval_minutes)}
          />
        </div>
      )}
    </WorkspacePage>
  )
}

/** What stands in for the player, the still and the archive of a camera
 *  whose account is not in service. */
function FrozenSection() {
  return (
    <section data-testid="camera-frozen">
      <div className="stream-player aspect-video max-w-5xl">
        <div className="absolute inset-0 flex flex-col items-center justify-center gap-3 bg-crust/50 px-6 text-center">
          <Snowflake size={28} className="text-overlay1" />
          <p className="mb-0 font-sans font-semibold text-text">
            This camera is frozen
          </p>
          <p className="mb-0 max-w-md text-sm text-subtext1">
            Its account's payment is overdue, so the camera cannot be watched
            and is not being photographed. The photos already taken are kept,
            and everything comes back when the bill is paid.
          </p>
        </div>
      </div>
    </section>
  )
}

/* ════════════════════════════════════════════════
   Live player + latest still
   ════════════════════════════════════════════════ */

function LiveSection({
  camera,
  getToken,
}: {
  camera: WatchCamera
  getToken: () => Promise<string | null>
}) {
  const [reloadKey, setReloadKey] = useState(0)
  // No player is ever built from an empty address: a frozen camera comes
  // with none (DAN-627), and staff who are members of its account get that
  // same row.
  const hasAddress = camera.src !== ''
  const live = camera.status === 'active' && hasAddress
  const watchable = camera.status === 'active' || camera.status === 'paused'
  const still = usePrivateImage(
    watchable ? privateVideoPath(camera.video_id, 'snapshot.jpg?w=640') : null,
    getToken,
    reloadKey,
  )

  return (
    <section className="grid gap-6 xl:grid-cols-[minmax(0,3fr)_minmax(0,1fr)]">
      <div className="min-w-0">
        {live ? (
          <StreamPlayer
            src={camera.src}
            type={camera.type}
            autoplay
            muted
            controls
            fluid
            live
            videoId={camera.video_id}
            poster={still.url ?? undefined}
            getToken={getToken}
            projection={camera.projection}
          />
        ) : (
          <div className="stream-player aspect-video">
            {still.url && (
              <img
                src={still.url}
                alt=""
                className="h-full w-full object-cover opacity-30"
              />
            )}
            <div className="absolute inset-0 flex flex-col items-center justify-center gap-3 bg-crust/50 px-6 text-center">
              <Pause size={28} className="text-overlay1" />
              <p className="mb-0 font-sans font-semibold text-text">
                {camera.status === 'paused'
                  ? 'This camera has been paused'
                  : camera.status === 'active'
                    ? 'This camera cannot be watched right now'
                    : 'This camera is not live yet'}
              </p>
              <p className="mb-0 text-sm text-subtext1">
                {camera.status === 'paused'
                  ? 'Its stream is stopped. Resume it from your dashboard to watch live.'
                  : camera.status === 'active'
                    ? 'Its stream is stopped while the account is not in service.'
                    : 'A camera can be watched once it has been approved and is running.'}
              </p>
            </div>
          </div>
        )}
      </div>

      <div className="self-start rounded-xl border border-border bg-surface0 p-4">
        <div className="mb-3 flex items-center justify-between gap-2">
          <p className="mono-label mb-0">Latest still</p>
          {watchable && (
            <button
              type="button"
              onClick={() => setReloadKey((k) => k + 1)}
              disabled={still.loading}
              className="inline-flex items-center gap-1 font-mono text-xs font-medium text-accent-ink hover:underline disabled:opacity-50"
            >
              <RefreshCw
                size={12}
                className={still.loading ? 'animate-spin' : ''}
              />
              Refresh
            </button>
          )}
        </div>
        <div className="aspect-video overflow-hidden rounded-lg bg-crust">
          {still.url ? (
            <img
              src={still.url}
              alt={`${camera.title}, latest still`}
              className="h-full w-full object-cover"
            />
          ) : (
            <div className="flex h-full items-center justify-center px-4 text-center text-xs text-subtext0">
              {!watchable
                ? 'No still until the camera is live.'
                : still.loading
                  ? 'Loading…'
                  : 'The latest still is not available right now.'}
            </div>
          )}
        </div>
      </div>
    </section>
  )
}
