import { useMutation, useQueryClient } from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { AuthOperationError } from '@/lib/secure-verification'
import { getServerErrorStatus } from '@/lib/server-error-message'

import { refreshAccountUsage } from '../api'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import type { Account, AccountUsage } from '../types'
import { AccountUsageDisplay } from './account-usage-display'

export function AccountUsageCell(props: {
  account: Account
  snapshot?: AccountUsage | null
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const scope = useAccountRequestScope()
  const source = useRef(props.account)
  source.current = props.account
  const requestRef = useRef<ReturnType<typeof scope.begin> | null>(null)
  useEffect(() => () => requestRef.current?.abort(), [props.account])
  const [latest, setLatest] = useState<{
    source: Account
    snapshot: AccountUsage
    request: ReturnType<typeof scope.begin>
  } | null>(null)
  const refresh = useMutation({
    mutationFn: (request: {
      account: Account
      owner: ReturnType<typeof scope.begin>
      queryKey: typeof scope.nativeQueryKey
    }) => refreshAccountUsage(request.account.id, request.owner.signal),
    onSuccess: (snapshot, request) => {
      if (!request.owner.isCurrent() || source.current !== request.account) {
        return
      }
      setLatest({ source: request.account, snapshot, request: request.owner })
      client.setQueriesData<{ items: Account[]; total: number }>(
        { queryKey: request.queryKey },
        (previous) => {
          if (!previous) return previous
          return {
            ...previous,
            items: previous.items.map((account) =>
              account === request.account
                ? {
                    ...account,
                    usage_snapshot: snapshot,
                    usage_fetched_at: snapshot.fetched_at,
                  }
                : account
            ),
          }
        }
      )
    },
    onSettled: (_data, _error, request) => request.owner.finish(),
    meta: { errorToast: false },
  })
  const snapshot =
    (latest?.source === props.account && latest.request.isCurrent()
      ? latest.snapshot
      : undefined) ??
    props.snapshot ??
    props.account.usage_snapshot
  const supported =
    (props.account.platform === 'anthropic' &&
      ['oauth', 'setup-token'].includes(props.account.type)) ||
    (props.account.platform === 'openai' && props.account.type === 'oauth') ||
    ['cnb', 'codebuddy', 'workbuddy'].includes(props.account.platform)

  let message = snapshot?.message
  const currentRequest =
    refresh.variables?.account === props.account &&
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
    <div className='min-w-0 space-y-2 text-xs'>
      <AccountUsageDisplay
        provider={props.account.platform}
        snapshot={snapshot}
        supported={supported}
        errorMessage={message}
      />
      {supported && (
        <Button
          size='sm'
          variant='ghost'
          disabled={pending}
          aria-label={t('Refresh usage for {{name}}', {
            name: props.account.name,
          })}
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
              queryKey: scope.nativeQueryKey,
            })
          }}
        >
          <RefreshCw className='size-3' aria-hidden='true' />
          {pending ? t('Loading...') : t('Refresh usage')}
        </Button>
      )}
    </div>
  )
}
