import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { ColumnDef } from '@tanstack/react-table'
import { useEffect, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { AuthOperationError } from '@/lib/secure-verification'

import { getCpaSourceUsage } from '../cpa-api'
import type { CpaCredential } from '../cpa-types'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import type { Account, UnifiedAccountRow } from '../types'
import { AccountUsageCell } from './account-usage-cell'
import { AccountUsageDisplay } from './account-usage-display'

export function canonicalPlatform(raw: string): string {
  const lower = raw.toLowerCase()
  if (lower === 'claude' || lower === 'anthropic') return 'anthropic'
  if (lower === 'codex' || lower === 'openai') return 'openai'
  return lower
}

export function formatPlatformLabel(platform: string): string {
  const canonical = canonicalPlatform(platform)
  if (canonical === 'anthropic') return 'Claude'
  if (canonical === 'openai') return 'Codex'
  return platform
}

function CpaRowUsageCell(props: {
  credential: CpaCredential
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
    meta: { errorToast: false },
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
    <AccountUsageDisplay
      provider={canonicalPlatform(provider)}
      snapshot={usage.data?.usage}
      supported={supported}
      errorMessage={errorMessage}
      refreshLabel={t('Refresh usage for {{name}}', {
        name: props.credential.name || props.credential.auth_index,
      })}
      refreshDisabled={props.stopped}
      refreshPending={usage.isFetching}
      onRefresh={
        supported
          ? () => {
              if (!props.stopped && !usage.isFetching) {
                void usage.refetch()
              }
            }
          : undefined
      }
    />
  )
}

export function useAccountsColumns(props: {
  sourceRevisionMap: Map<number, string>
  stoppedSources: Set<number>
  onEdit: (account: Account) => void
  onDelete: (account: Account) => void
  onTest: (account: Account) => void
  onManageCpaSource: (sourceId: number) => void
  onCpaSourceStop: (sourceId: number, code: string) => void
}): ColumnDef<UnifiedAccountRow>[] {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)

  function nativeStatusLabel(status: string): string {
    if (status === 'active') return t('Active')
    if (status === 'disabled') return t('Disabled')
    return t('Error')
  }

  return [
    {
      id: 'select',
      size: 40,
      enableHiding: false,
      header: ({ table }) => (
        <Checkbox
          checked={table.getIsAllPageRowsSelected()}
          indeterminate={table.getIsSomePageRowsSelected()}
          onCheckedChange={(checked) =>
            table.toggleAllPageRowsSelected(Boolean(checked))
          }
          aria-label={t('Select all')}
        />
      ),
      cell: ({ row }) =>
        row.original.kind === 'native' ? (
          <Checkbox
            checked={row.getIsSelected()}
            onCheckedChange={(checked) => row.toggleSelected(Boolean(checked))}
            aria-label={t('Select row')}
          />
        ) : (
          <span className='inline-block size-4' aria-hidden='true' />
        ),
    },
    {
      accessorKey: 'name',
      header: t('Name'),
      size: 200,
      meta: { mobileTitle: true },
      cell: ({ row }) => {
        if (row.original.kind === 'native') {
          return (
            <span className='block max-w-64 font-medium break-words'>
              {row.original.name}
            </span>
          )
        }
        const credential = row.original.credential
        const metaText = [
          credential.email || credential.account,
          credential.plan_type,
        ]
          .filter(Boolean)
          .join(' · ')
        return (
          <div className='max-w-64 space-y-0.5'>
            <span className='block font-medium break-words'>
              {row.original.name}
            </span>
            {metaText && (
              <span className='text-muted-foreground block truncate text-xs'>
                {metaText}
              </span>
            )}
          </div>
        )
      },
    },
    {
      id: 'source',
      accessorKey: 'sourceKey',
      header: t('Source'),
      size: 150,
      cell: ({ row }) => (
        <StatusBadge
          label={row.original.sourceLabel}
          variant={row.original.kind === 'native' ? 'neutral' : 'info'}
          copyable={false}
        />
      ),
    },
    {
      accessorKey: 'platform',
      header: t('Platform'),
      size: 110,
      cell: ({ row }) => formatPlatformLabel(row.original.platform),
    },
    {
      accessorKey: 'type',
      header: t('Type'),
      size: 110,
      cell: ({ row }) => row.original.type || '-',
    },
    {
      accessorKey: 'status',
      header: t('Status'),
      size: 130,
      meta: { mobileBadge: true },
      cell: ({ row }) => {
        if (row.original.kind === 'native') {
          const status = row.original.account.status
          return (
            <StatusBadge
              label={nativeStatusLabel(status)}
              variant={
                status === 'active'
                  ? 'success'
                  : status === 'error'
                    ? 'danger'
                    : 'neutral'
              }
              copyable={false}
            />
          )
        }
        const credential = row.original.credential
        let label = credential.status || t('Unknown')
        let variant: 'success' | 'warning' | 'neutral' = 'neutral'
        if (credential.status === 'active') {
          label = t('Active')
          variant = 'success'
        }
        if (credential.disabled) {
          label = t('Disabled')
          variant = 'warning'
        } else if (credential.unavailable) {
          label = t('Unavailable')
          variant = 'warning'
        }
        return (
          <div className='space-y-1'>
            <StatusBadge label={label} variant={variant} copyable={false} />
            {credential.status_message && (
              <p className='text-muted-foreground max-w-56 text-xs break-words'>
                {credential.status_message}
              </p>
            )}
          </div>
        )
      },
    },
    {
      id: 'usage',
      header: t('Plan usage'),
      size: 260,
      cell: ({ row }) => {
        if (row.original.kind === 'native') {
          return <AccountUsageCell account={row.original.account} />
        }
        const sourceId = row.original.sourceId
        return (
          <CpaRowUsageCell
            credential={row.original.credential}
            sourceId={sourceId}
            sourceRevision={props.sourceRevisionMap.get(sourceId) ?? ''}
            stopped={props.stoppedSources.has(sourceId)}
            onSourceStop={props.onCpaSourceStop}
          />
        )
      },
    },
    {
      id: 'expires_at',
      header: t('Expires'),
      size: 155,
      cell: ({ row }) => {
        if (row.original.kind === 'native') {
          return row.original.account.expires_at
            ? formatTimestampToDate(row.original.account.expires_at)
            : t('Never')
        }
        return row.original.credential.last_refresh
          ? formatTimestampToDate(
              Date.parse(row.original.credential.last_refresh),
              'milliseconds'
            )
          : '-'
      },
    },
    {
      id: 'concurrency',
      header: t('Concurrency'),
      size: 110,
      cell: ({ row }) =>
        row.original.kind === 'native'
          ? formatNumber(row.original.account.concurrency, locale)
          : '-',
    },
    {
      id: 'priority',
      header: t('Priority'),
      size: 95,
      meta: { mobileHidden: true },
      cell: ({ row }) =>
        row.original.kind === 'native'
          ? formatNumber(row.original.account.priority, locale)
          : '-',
    },
    {
      id: 'rate_multiplier',
      header: t('Rate multiplier'),
      size: 120,
      meta: { mobileHidden: true },
      cell: ({ row }) =>
        row.original.kind === 'native'
          ? formatNumber(row.original.account.rate_multiplier, locale)
          : '-',
    },
    {
      id: 'actions',
      header: t('Actions'),
      size: 225,
      meta: { pinned: 'right' },
      cell: ({ row }) => {
        if (row.original.kind === 'cpa') {
          const sourceId = row.original.sourceId
          return (
            <div className='flex flex-wrap gap-1'>
              <Button
                size='sm'
                variant='ghost'
                onClick={(event) => {
                  event.stopPropagation()
                  props.onManageCpaSource(sourceId)
                }}
              >
                {t('Manage source')}
              </Button>
            </div>
          )
        }
        const account = row.original.account
        return (
          <div className='flex flex-wrap gap-1'>
            <Button
              size='sm'
              variant='ghost'
              onClick={() => props.onEdit(account)}
            >
              {t('Edit')}
            </Button>
            <Button
              size='sm'
              variant='ghost'
              onClick={() => props.onTest(account)}
            >
              {t('Test')}
            </Button>
            <Button
              size='sm'
              variant='ghost'
              onClick={() => props.onDelete(account)}
            >
              {t('Delete')}
            </Button>
          </div>
        )
      },
    },
  ]
}
