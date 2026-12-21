import { Link, createFileRoute } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'
import { Building2 } from 'lucide-react'
import type { MyAccount } from '@/lib/types'
import { useAuth } from '@/hooks/useAuth'
import {
  accountCard,
  identityKey,
  saveDashboardAccount,
  sortAccounts,
} from '@/lib/dashboardNav'
import { fetchMyAccounts } from '@/lib/api'
import { errorText } from '@/lib/v1/http'
import { buttonClasses } from '@/components/Button'
import { BillingStatePill, RolePill } from '@/components/owner/ownerUi'
import { isBilled } from '@/lib/billing'
import {
  AuthPending,
  SignInCard,
  WorkspaceHeader,
  WorkspaceLoading,
  WorkspaceNotice,
  WorkspacePage,
  crumbLink,
} from '@/components/owner/Workspace'

/**
 * Every account the signed-in person belongs to, one card each (DAN-639),
 * built only from `GET /accounts` (its camera and location counts, plan and
 * billing summary). A viewer sees it too. `/dashboard_` (trailing
 * underscore) keeps it out of the dashboard's layout, like the billing page.
 */
export const Route = createFileRoute('/dashboard_/accounts')({
  ssr: false,
  component: AccountsRoute,
})

function AccountsRoute() {
  const { isAuthenticated, isLoading, login, user } = useAuth()
  const authSettled = useRef(false)
  if (!isLoading) authSettled.current = true
  if (!authSettled.current) return <AuthPending />
  if (!isAuthenticated)
    return (
      <SignInCard
        text="Your accounts are shown to you once you sign in."
        onLogin={login}
      />
    )
  return <AccountsPage key={identityKey(user)} />
}

function AccountsPage() {
  const { getToken } = useAuth()
  const [accounts, setAccounts] = useState<Array<MyAccount> | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    const run = { cancelled: false }
    ;(async () => {
      try {
        const list = await fetchMyAccounts(await getToken())
        if (!run.cancelled) setAccounts(sortAccounts(list))
      } catch (err) {
        if (!run.cancelled) setError(errorText(err, 'Failed to load.'))
      }
    })()
    return () => {
      run.cancelled = true
    }
  }, [])

  const crumbs = [
    <Link key="d" to="/dashboard" className={crumbLink}>
      Dashboard
    </Link>,
    'Your accounts',
  ]

  if (accounts === null && !error)
    return (
      <WorkspacePage crumbs={crumbs}>
        <WorkspaceLoading />
      </WorkspacePage>
    )

  if (accounts === null)
    return (
      <WorkspacePage crumbs={crumbs}>
        <WorkspaceNotice
          icon={<Building2 size={18} />}
          title="Could not load your accounts"
        >
          {error}
        </WorkspaceNotice>
      </WorkspacePage>
    )

  return (
    <WorkspacePage crumbs={crumbs}>
      <WorkspaceHeader
        eyebrow="My NationCam"
        title="Your accounts"
        meta={`You belong to ${accounts.length} ${accounts.length === 1 ? 'account' : 'accounts'}.`}
      />
      <ul
        className="m-0 grid list-none gap-4 p-0 sm:grid-cols-2 xl:grid-cols-3"
        data-testid="account-cards"
      >
        {accounts.map((a) => {
          const c = accountCard(a)
          return (
            <li
              key={a.account_id}
              className="flex flex-col gap-3 rounded-md border border-border bg-surface0 p-4"
            >
              <div className="flex items-start justify-between gap-2">
                <h2 className="mb-0 min-w-0 truncate text-base font-semibold text-text">
                  {c.name}
                </h2>
                <RolePill role={c.role} />
              </div>
              <p className="num mb-0 text-sm text-subtext1">{c.counts}</p>
              <div className="flex flex-wrap items-center gap-2 text-sm text-subtext1">
                {isBilled(a.billing.state) && (
                  <BillingStatePill state={a.billing.state} />
                )}
                {a.plan && <span>{a.plan.name} plan</span>}
              </div>
              <Link
                to="/dashboard"
                search={{ account: a.account_id }}
                onClick={() => saveDashboardAccount(a.account_id)}
                className={buttonClasses({
                  variant: 'secondary',
                  size: 'sm',
                  className: 'mt-auto self-start',
                })}
              >
                Open {c.name}
              </Link>
            </li>
          )
        })}
      </ul>
    </WorkspacePage>
  )
}
