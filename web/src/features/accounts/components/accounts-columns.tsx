import type { ColumnDef } from '@tanstack/react-table'
import { useTranslation } from 'react-i18next'

import { TruncatedCell } from '@/components/data-table'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'

import { cnbStatusPresentation } from '../cnb-presentation'
import type { Account, UnifiedAccountRow } from '../types'
import { formatPlatformLabel } from './account-platform'
import { AccountUsageCell } from './account-usage-cell'
import { CpaRowUsageCell } from './cpa-row-usage-cell'

export function useAccountsColumns(props: {
  sourceRevisionMap: Map<number, string>
  stoppedSources: Set<number>
  onEdit: (account: Account) => void
  onDelete: (account: Account) => void
  onTest: (account: Account) => void
  onManageCnb?: (account: Account) => void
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
        return (
          <div className='max-w-64 min-w-0 space-y-0.5'>
            <TruncatedCell className='font-medium'>
              {row.original.name}
            </TruncatedCell>
            {credential.name && credential.name !== row.original.name && (
              <TruncatedCell className='text-muted-foreground text-xs'>
                {credential.name}
              </TruncatedCell>
            )}
            {credential.plan_type && (
              <span className='text-muted-foreground block truncate text-xs'>
                {credential.plan_type}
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
          if (row.original.cnb) {
            const presentation = cnbStatusPresentation(
              row.original.cnb.status,
              row.original.cnb.enabled,
              row.original.cnb.conflict === true
            )
            return (
              <StatusBadge
                label={t(presentation.label)}
                variant={presentation.variant}
                copyable={false}
              />
            )
          }
          const status = row.original.account.status
          let variant: 'success' | 'danger' | 'neutral' = 'neutral'
          if (status === 'active') variant = 'success'
          if (status === 'error') variant = 'danger'
          return (
            <StatusBadge
              label={nativeStatusLabel(status)}
              variant={variant}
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
            displayName={row.original.name}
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
            {row.original.cnb && props.onManageCnb ? (
              <Button
                size='sm'
                variant='ghost'
                onClick={() => props.onManageCnb?.(account)}
              >
                {t('Manage')}
              </Button>
            ) : (
              <Button
                size='sm'
                variant='ghost'
                onClick={() => props.onTest(account)}
              >
                {t('Test')}
              </Button>
            )}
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
