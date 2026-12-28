import { useQuery, useQueryClient } from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { useEffect, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { SHOWN_IN_PLACE } from '@/lib/query-client'
import { AuthOperationError } from '@/lib/secure-verification'
import { cn } from '@/lib/utils'

import { getCpaSourceUsage } from '../cpa-api'
import type { CpaCredential } from '../cpa-types'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import { canonicalPlatform } from './account-platform'
import { AccountUsageDisplay } from './account-usage-display'

export function CpaRowUsageCell(props: {
  credential: CpaCredential
  displayName: string
  sourceId: number
  sourceRevision: string
  stopped: boolean
  onSourceStop: (sourceId: number, code: string) => void
}) {
  const { t } = useTranslation()
  const scope = useAccountRequestScope()
  const queryClient = useQueryClient()
  const provider = props.credential.provider.toLowerCase()
  const supported = provider === 'claude' || provider === 'codex'
  const queryKey = useMemo(
    () => [
      ...scope.queryKey,
      'cpa-usage',
      props.sourceId,
      props.sourceRevision,
      props.credential.auth_index,
    ],
    [
      props.credential.auth_index,
      props.sourceId,
      props.sourceRevision,
      scope.queryKey,
    ]
  )

  useEffect(
    () => () => {
      void queryClient.cancelQueries({ queryKey })
    },
    [queryClient, queryKey]
  )

  const usage = useQuery({
    queryKey,
    queryFn: async ({ signal }) => {
      const owner = scope.begin()
      const abortOnCancel = () => owner.abort()
      signal?.addEventListener('abort', abortOnCancel, { once: true })
      try {
        const result = await getCpaSourceUsage(
          props.sourceId,
          props.credential.auth_index,
          owner.signal
        )
        if (!owner.isCurrent()) {
          throw new AuthOperationError('Request cancelled', 'AUTH_CANCELLED')
        }
        return result
      } catch (failure) {
        if (owner.isCurrent()) {
          const parsed = AuthOperationError.from(failure)
          if (
            parsed.code === 'CPA_AUTH_FAILED' ||
            parsed.code === 'CPA_OUTCOME_UNKNOWN'
          ) {
            props.onSourceStop(props.sourceId, parsed.code)
          }
        }
        throw failure
      } finally {
        signal?.removeEventListener('abort', abortOnCancel)
        owner.finish()
      }
    },
    enabled: false,
    retry: false,
    staleTime: 5 * 60 * 1000,
    refetchOnMount: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    meta: SHOWN_IN_PLACE,
  })

  const error = usage.error ? AuthOperationError.from(usage.error) : null
  let errorMessage: string | undefined
  if (
    error &&
    error.code !== 'CPA_AUTH_FAILED' &&
    error.code !== 'CPA_OUTCOME_UNKNOWN'
  ) {
    errorMessage = 'Failed to fetch CPA usage'
  }

  return (
    <div className='flex max-w-full min-w-0 items-start gap-1 text-xs'>
      <div className='min-w-0 flex-1 overflow-hidden'>
        <AccountUsageDisplay
          provider={canonicalPlatform(provider)}
          snapshot={usage.data?.usage}
          supported={supported}
          errorMessage={errorMessage}
        />
      </div>
      {supported && (
        <Button
          size='icon'
          variant='ghost'
          className='size-7 shrink-0'
          disabled={props.stopped || usage.isFetching}
          aria-label={t('Refresh usage for {{name}}', {
            name: props.displayName,
          })}
          title={t('Refresh usage')}
          onClick={() => {
            if (!props.stopped && !usage.isFetching) {
              void usage.refetch()
            }
          }}
        >
          <RefreshCw
            className={cn('size-3.5', usage.isFetching && 'animate-spin')}
            aria-hidden='true'
          />
        </Button>
      )}
    </div>
  )
}
