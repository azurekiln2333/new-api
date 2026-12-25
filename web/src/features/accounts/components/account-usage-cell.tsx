import { useMutation, useQueryClient } from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { AuthOperationError } from '@/lib/secure-verification'
import { getServerErrorStatus } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { batchRefreshAccountUsage } from '../api'
import type { CpaUsageSnapshot } from '../cpa-types'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import type { Account, AccountUsage } from '../types'
import { AccountUsageDisplay } from './account-usage-display'

// Local results carry the usage object itself; CPA results wrap it in
// `{usage, fetched_at}`. Both shapes reduce to the same rendered snapshot.
function usageFromResult(
  snapshot: AccountUsage | CpaUsageSnapshot | null | undefined
): AccountUsage | null {
  if (!snapshot) return null
  if ('usage' in snapshot) return snapshot.usage ?? null
  return snapshot
}

// The server stores whole seconds, so a list read and a refresh can share the
// same `fetched_at`. A server snapshot strictly newer than the estimate wins.
// A cached row without a snapshot (re-credentialed reset) always accepts the
// fresh refresh result; the reset itself wins over a stale estimate in render
// (see the effect below). Same-second results are ordered by arrival (see the
// effect and the latest-request guard in `onSuccess`).
function serverSupersedesLocal(account: Account, snapshot: AccountUsage) {
  const current = account.usage_snapshot
  if (!current) return false
  const currentAt = Math.max(
    current.fetched_at ?? 0,
    account.usage_fetched_at ?? 0
  )
  return currentAt > (snapshot.fetched_at ?? 0)
}

export function AccountUsageCell(props: {
  account: Account
  snapshot?: AccountUsage | null
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const scope = useAccountRequestScope()
  const source = useRef<Account>(props.account)
  useEffect(() => {
    source.current = props.account
  }, [props.account])
  const requestRef = useRef<ReturnType<typeof scope.begin> | null>(null)
  useEffect(() => () => requestRef.current?.abort(), [props.account.id])
  const [latest, setLatest] = useState<{
    source: Account
    snapshot: AccountUsage
    request: ReturnType<typeof scope.begin>
  } | null>(null)
  // The unified list row that holds this account, read from the cache the
  // table renders. Its `hidden` flag is the server's latest metadata and tells
  // which cached filter pages may still show the row.
  const rowHidden = (account: Account): boolean => {
    for (const query of client
      .getQueryCache()
      .findAll({ queryKey: [...scope.queryKey, 'credentials'] })) {
      const data = query.state.data as { items?: unknown[] } | undefined
      if (!Array.isArray(data?.items)) continue
      for (const item of data.items) {
        if (!item || typeof item !== 'object') continue
        const row = item as Record<string, unknown>
        const nested = row.account as Account | undefined
        if (row.kind === 'local' && nested?.id === account.id) {
          return Boolean(row.hidden)
        }
      }
    }
    return false
  }

  const refresh = useMutation({
    mutationFn: (request: {
      account: Account
      owner: ReturnType<typeof scope.begin>
    }) => batchRefreshAccountUsage([request.account.id], request.owner.signal),
    onSuccess: (results, request) => {
      const result = results[0]
      const snapshot = usageFromResult(result?.usage_snapshot)
      if (!snapshot) return
      if (!request.owner.isCurrent()) return
      // A later click supersedes this one; a late response from the older
      // request must never replace the newer estimate or the cache.
      if (requestRef.current !== request.owner) return
      // Rows built from the unified credentials response are new objects on
      // every refetch, so match by account id rather than object identity.
      // The cell that issued the request adopts the snapshot locally; every
      // other mounted cell for the same account (the row cell or the details
      // dialog) receives it through the credentials cache update below.
      const accountId = request.account.id
      if (source.current.id !== accountId) return
      setLatest({
        source: request.account,
        snapshot,
        request: request.owner,
      })
      // The unified credentials list is the sole list authority; update its
      // nested local row (kind=local, account.id) so the row and the details
      // dialog share the refreshed snapshot. Never touch CPA rows or any other
      // viewer/session scope. Returning undefined skips the write, so a page
      // without this row (or a page holding a newer server snapshot) keeps its
      // data, dataUpdatedAt and invalidated state untouched.
      //
      // Only the page currently on screen is rewritten. Any other cached page
      // holding this row was invalidated by a filter change (for example the
      // visible page of an account that was just hidden); rewriting it would
      // also clear its invalidated flag and show the stale row again on
      // return. The refreshed row's own `hidden` flag decides which filter
      // pages still belong to it.
      const refreshedHidden = rowHidden(source.current)
      const activeQueries = new Set(
        client
          .getQueryCache()
          .findAll({ queryKey: [...scope.queryKey, 'credentials'] })
          .filter((query) => query.getObserversCount() > 0)
          .filter((query) => {
            // Key: [...scope.queryKey, 'credentials', JSON.stringify(params)]
            const raw = String(query.queryKey[5] ?? '')
            let visibility = ''
            try {
              visibility =
                (JSON.parse(raw) as { visibility?: string }).visibility ?? ''
            } catch {
              // Non-JSON page keys carry no visibility filter.
            }
            if (visibility === 'hidden') return refreshedHidden
            if (visibility === 'visible' || !visibility) return !refreshedHidden
            return true
          })
          .map((query) => query.queryHash)
      )
      const credentialQueryKey = [...scope.queryKey, 'credentials']
      type CredentialPage = { items: unknown[]; total: number }
      // Rewrite only the pages currently on screen; every other cached page
      // keeps its object identity, dataUpdatedAt and invalidated flag.
      for (const query of client
        .getQueryCache()
        .findAll({ queryKey: credentialQueryKey })) {
        if (!activeQueries.has(query.queryHash)) continue
        client.setQueryData<CredentialPage>(query.queryKey, (previous) => {
          if (!previous || !Array.isArray(previous.items)) return undefined
          const nextItems = previous.items.map((item) => {
            if (!item || typeof item !== 'object') return item
            const row = item as Record<string, unknown>
            const nested = row.account as Account | undefined
            if (
              row.kind !== 'local' ||
              !nested ||
              nested.id !== accountId ||
              serverSupersedesLocal(nested, snapshot)
            ) {
              return item
            }
            return {
              ...row,
              account: {
                ...nested,
                usage_snapshot: snapshot,
                usage_fetched_at: snapshot.fetched_at,
              },
            }
          })
          if (
            nextItems.every((item, index) => item === previous.items[index])
          ) {
            return undefined
          }
          return { ...previous, items: nextItems }
        })
      }
      // Keep the legacy flat native cache in sync for any remaining readers.
      // It is not paginated by filter; a row without changes is skipped so
      // pages holding another account keep their dataUpdatedAt.
      client.setQueriesData<{ items: Account[]; total: number }>(
        { queryKey: [...scope.nativeQueryKey] },
        (previous) => {
          if (!previous || !Array.isArray(previous.items)) return undefined
          let changed = false
          const items = previous.items.map((account) => {
            if (
              !account ||
              account.id !== accountId ||
              serverSupersedesLocal(account, snapshot)
            ) {
              return account
            }
            changed = true
            return {
              ...account,
              usage_snapshot: snapshot,
              usage_fetched_at: snapshot.fetched_at,
            }
          })
          return changed ? { ...previous, items } : undefined
        }
      )
    },
    onSettled: (_data, _error, request) => request.owner.finish(),
    meta: { errorToast: false },
  })
  // An upstream snapshot arriving from the server (list refetch, another
  // client's refresh, or a re-credentialed reset to null) is newer than the
  // local estimate unless it is the very snapshot this cell adopted. Tracking
  // the previous server snapshot by reference keeps same-second results in
  // arrival order without ever overwriting a strictly newer server value.
  const serverSnapshot = props.snapshot ?? props.account.usage_snapshot
  const serverRef = useRef<AccountUsage | null | undefined>(undefined)
  useEffect(() => {
    if (serverRef.current === serverSnapshot) return
    serverRef.current = serverSnapshot
    setLatest((previous) => {
      if (!previous || previous.source.id !== props.account.id) return previous
      if (previous.snapshot === serverSnapshot) return previous
      if (
        serverSnapshot &&
        (serverSnapshot.fetched_at ?? 0) < (previous.snapshot.fetched_at ?? 0)
      ) {
        // A stale list response arriving after the local refresh must not
        // roll the newer estimate back.
        return previous
      }
      // An equal-timestamp server row arriving after the refresh (the list
      // reloads and resolves the same second) is the newer response and wins.
      return null
    })
  }, [serverSnapshot, props.account.id])
  // A local refresh wins only while it is strictly newer than the server row;
  // an equal second means the later server response (the list reload) is the
  // newest fact and takes over. Every local success is also written to the
  // active page cache, so the row and the details dialog converge.
  const localSnapshot =
    latest?.source.id === props.account.id &&
    latest.request.isCurrent() &&
    (!serverSnapshot ||
      (latest.snapshot.fetched_at ?? 0) > (serverSnapshot.fetched_at ?? 0))
      ? latest.snapshot
      : undefined
  const snapshot = localSnapshot ?? serverSnapshot
  const supported =
    (props.account.platform === 'anthropic' &&
      ['oauth', 'setup-token'].includes(props.account.type)) ||
    (props.account.platform === 'openai' && props.account.type === 'oauth') ||
    ['cnb', 'codebuddy', 'workbuddy'].includes(props.account.platform)

  let message = snapshot?.message
  const currentRequest =
    refresh.variables?.account.id === props.account.id &&
    refresh.variables.owner.isCurrent()
  const pending = refresh.isPending && Boolean(currentRequest)
  if (refresh.isError && currentRequest) {
    message = 'Failed to fetch account usage'
    if (
      getServerErrorStatus(refresh.error) === 409 ||
      (refresh.error instanceof AuthOperationError &&
        refresh.error.message === 'Account changed; reload and try again')
    ) {
      message = 'Account changed; reload and try again'
    }
  }

  return (
    <div className='flex max-w-full min-w-0 items-start gap-1.5 text-xs'>
      <div className='min-w-0 flex-1 overflow-hidden'>
        <AccountUsageDisplay
          provider={props.account.platform}
          snapshot={snapshot}
          supported={supported}
          errorMessage={message}
        />
      </div>
      {supported && (
        <Button
          size='icon'
          variant='ghost'
          className='size-7 shrink-0'
          disabled={pending}
          aria-label={t('Refresh usage for {{name}}', {
            name: props.account.name,
          })}
          title={t('Refresh usage')}
          onClick={() => {
            requestRef.current?.abort()
            const owner = scope.begin()
            if (!owner.isCurrent()) {
              owner.abort()
              return
            }
            requestRef.current = owner
            refresh.mutate({
              account: props.account,
              owner,
            })
          }}
        >
          <RefreshCw
            className={cn('size-3.5', pending && 'animate-spin')}
            aria-hidden='true'
          />
        </Button>
      )}
    </div>
  )
}
