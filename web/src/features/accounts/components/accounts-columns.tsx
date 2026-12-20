import type { ColumnDef } from '@tanstack/react-table'
import {
  Eye,
  EyeOff,
  FlaskConical,
  Layers,
  Pencil,
  Pin,
  PinOff,
  Tags,
  Trash2,
  Wrench,
} from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { TruncatedCell } from '@/components/data-table'
import { ProviderBadge } from '@/components/provider-badge'
import { StatusBadge } from '@/components/status-badge'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import { cnbStatusPresentation } from '../cnb-presentation'
import type { Account, UnifiedAccountRow } from '../types'
import { formatPlatformLabel, platformIconKey } from './account-platform'
import { AccountUsageCell } from './account-usage-cell'
import { CpaRowUsageCell } from './cpa-row-usage-cell'

/**
 * Icon-only row action. Every row control is the same 32px square with an
 * accurate accessible name, so a row never mixes text buttons with icons.
 */
function renderRowAction(props: {
  label: string
  icon: ReactNode
  pressed?: boolean
  destructive?: boolean
  onSelect: () => void
}) {
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            type='button'
            size='icon'
            variant='ghost'
            className={cn(
              'text-muted-foreground',
              props.destructive &&
                'hover:bg-destructive/10 hover:text-destructive focus-visible:text-destructive'
            )}
            aria-label={props.label}
            aria-pressed={props.pressed}
            onClick={(event) => {
              event.stopPropagation()
              props.onSelect()
            }}
          >
            {props.icon}
          </Button>
        }
      />
      <TooltipContent>{props.label}</TooltipContent>
    </Tooltip>
  )
}

export function useAccountsColumns(props: {
  sourceRevisionMap: Map<number, string>
  stoppedSources: Set<number>
  onEdit: (account: Account) => void
  onDelete: (account: Account) => void
  onTest: (account: Account) => void
  /** Opens the CNB organization management dialog for a CNB account row. */
  onManageCnb?: (account: Account) => void
  onManageCpaSource: (sourceId: number) => void
  onCpaSourceStop: (sourceId: number, code: string) => void
  onTogglePin: (row: UnifiedAccountRow) => void
  onToggleHidden: (row: UnifiedAccountRow) => void
  onEditGroup: (row: UnifiedAccountRow) => void
  onEditTags: (row: UnifiedAccountRow) => void
}): ColumnDef<UnifiedAccountRow>[] {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)

  function nativeStatusLabel(status: string): string {
    if (status === 'active') return t('Active')
    if (status === 'disabled') return t('Disabled')
    return t('Error')
  }

  return [
    // Filter-only columns: never rendered (hidden via columnVisibility), they
    // give the shared toolbar faceted filters a column to bind to.
    {
      id: 'group_name',
      header: t('Group'),
      enableHiding: false,
      accessorFn: (row) => row.group_name ?? '',
    },
    {
      id: 'pinned',
      header: t('Pinned'),
      enableHiding: false,
      accessorFn: (row) => (row.pinned ? 'true' : 'false'),
    },
    {
      id: 'visibility',
      header: t('Visibility'),
      enableHiding: false,
      accessorFn: (row) => (row.hidden ? 'hidden' : 'visible'),
    },
    {
      id: 'sort',
      header: t('Sort'),
      enableHiding: false,
    },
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
      cell: ({ row }) => (
        <Checkbox
          checked={row.getIsSelected()}
          onCheckedChange={(checked) => row.toggleSelected(Boolean(checked))}
          aria-label={t('Select row')}
        />
      ),
    },
    {
      accessorKey: 'name',
      header: t('Name'),
      size: 200,
      meta: { mobileTitle: true },
      cell: ({ row }) => {
        const nameBlock =
          row.original.kind === 'native' ? (
            <span className='block max-w-64 font-medium break-words'>
              {row.original.name}
            </span>
          ) : (
            <div className='max-w-64 min-w-0 space-y-0.5'>
              <TruncatedCell className='font-medium'>
                {row.original.name}
              </TruncatedCell>
              {row.original.credential.name &&
                row.original.credential.name !== row.original.name && (
                  <TruncatedCell className='text-muted-foreground text-xs'>
                    {row.original.credential.name}
                  </TruncatedCell>
                )}
              {(() => {
                const credential = row.original.credential
                const identity = credential.email || credential.account
                if (!identity || identity === row.original.name) return null
                return (
                  <span className='text-muted-foreground block truncate text-xs'>
                    {identity}
                  </span>
                )
              })()}
              {row.original.credential.plan_type && (
                <span className='text-muted-foreground block truncate text-xs'>
                  {row.original.credential.plan_type}
                </span>
              )}
            </div>
          )
        const groupName = row.original.group_name?.trim()
        const tags = row.original.tags ?? []
        return (
          <div className='max-w-72 space-y-1'>
            <div className='flex min-w-0 flex-wrap items-center gap-1.5'>
              {row.original.pinned && (
                <Pin
                  aria-label={t('Pinned')}
                  className='text-primary size-3.5 shrink-0'
                />
              )}
              {row.original.hidden && (
                <EyeOff
                  aria-label={t('Hidden')}
                  className='text-muted-foreground size-3.5 shrink-0'
                />
              )}
              {nameBlock}
            </div>
            {(groupName || tags.length > 0) && (
              <div className='flex flex-wrap items-center gap-1'>
                {groupName && (
                  <Badge variant='secondary' className='max-w-48 truncate'>
                    {groupName}
                  </Badge>
                )}
                {tags.map((tag) => (
                  <Badge
                    key={tag}
                    variant='outline'
                    className='max-w-40 truncate'
                  >
                    {tag}
                  </Badge>
                ))}
              </div>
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
      size: 130,
      cell: ({ row }) => (
        <ProviderBadge
          iconKey={platformIconKey(row.original.platform)}
          iconSize={16}
          label={formatPlatformLabel(row.original.platform)}
          copyable={false}
          className='min-w-0'
        />
      ),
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
      size: 260,
      meta: { pinned: 'right' },
      cell: ({ row }) => {
        const original = row.original
        const pinned = Boolean(original.pinned)
        const hidden = Boolean(original.hidden)
        const metadataActions = (
          <>
            {renderRowAction({
              label: t('Change group'),
              icon: <Layers className='size-4' aria-hidden />,
              onSelect: () => props.onEditGroup(original),
            })}
            {renderRowAction({
              label: t('Edit tags'),
              icon: <Tags className='size-4' aria-hidden />,
              onSelect: () => props.onEditTags(original),
            })}
            {renderRowAction({
              label: pinned ? t('Unpin') : t('Pin'),
              pressed: pinned,
              icon: pinned ? (
                <PinOff className='size-4' aria-hidden />
              ) : (
                <Pin className='size-4' aria-hidden />
              ),
              onSelect: () => props.onTogglePin(original),
            })}
            {renderRowAction({
              label: hidden ? t('Restore') : t('Hide'),
              pressed: hidden,
              icon: hidden ? (
                <Eye className='size-4' aria-hidden />
              ) : (
                <EyeOff className='size-4 opacity-60' aria-hidden />
              ),
              onSelect: () => props.onToggleHidden(original),
            })}
          </>
        )
        if (original.kind === 'cpa') {
          const sourceId = original.sourceId
          return (
            <div className='flex min-w-0 flex-wrap items-center justify-end gap-0.5'>
              {renderRowAction({
                label: t('Manage source'),
                icon: <Wrench className='size-4' aria-hidden />,
                onSelect: () => props.onManageCpaSource(sourceId),
              })}
              {metadataActions}
            </div>
          )
        }
        const account = original.account
        return (
          <div className='flex min-w-0 flex-wrap items-center justify-end gap-0.5'>
            {renderRowAction({
              label: t('Edit'),
              icon: <Pencil className='size-4' aria-hidden />,
              onSelect: () => props.onEdit(account),
            })}
            {original.cnb && props.onManageCnb
              ? renderRowAction({
                  label: t('Manage'),
                  icon: <Wrench className='size-4' aria-hidden />,
                  onSelect: () => props.onManageCnb?.(account),
                })
              : renderRowAction({
                  label: t('Test'),
                  icon: <FlaskConical className='size-4' aria-hidden />,
                  onSelect: () => props.onTest(account),
                })}
            {metadataActions}
            {renderRowAction({
              label: t('Delete'),
              destructive: true,
              icon: <Trash2 className='size-4' aria-hidden />,
              onSelect: () => props.onDelete(account),
            })}
          </div>
        )
      },
    },
  ]
}
