import { flexRender, type Row } from '@tanstack/react-table'
import { Pin } from 'lucide-react'
import type { ComponentProps } from 'react'
import { useTranslation } from 'react-i18next'

import { ProviderBadge } from '@/components/provider-badge'
import { formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import { resolveAccountStatus } from '../lib/account-status'
import type { UnifiedAccountRow } from '../types'
import { formatPlatformLabel, platformIconKey } from './account-platform'
import { AccountStatusPill } from './account-status'
import { accountRowTitles, cpaExpiry } from './accounts-columns'

const footerLabelClass =
  'text-muted-foreground text-[10px] font-medium select-none'

/**
 * Account card for the card view. Reuses the table cell renderers so row
 * selection, usage, status and the action cluster stay identical to the list.
 *
 * Layout is fixed to three horizontal bands so cards in one row keep an equal
 * height: header (selection, platform icon, identity, status, more), usage
 * only in the middle, and one footer line with source, group and expiry.
 * Group, tags, pin and hidden are never repeated outside that footer.
 */
export function AccountsCard(props: {
  row: Row<UnifiedAccountRow>
  isSelected: boolean
  interactive?: boolean
  rowProps?: ComponentProps<'div'>
}) {
  const { t } = useTranslation()
  const { row } = props
  const original = row.original
  const renderCell = (id: string) => {
    const cell = row
      .getAllCells()
      .find((candidate) => candidate.column.id === id)
    if (!cell || !cell.column.columnDef.cell) return null
    return flexRender(cell.column.columnDef.cell, cell.getContext())
  }

  const { title, subtitle } = accountRowTitles(
    original.kind === 'native'
      ? {
          kind: 'native',
          name: original.name,
          type: original.type,
          account: original.account,
        }
      : {
          kind: 'cpa',
          name: original.name,
          type: original.type,
          credential: original.credential,
        }
  )
  const account = original.kind === 'native' ? original.account : null
  const credential = original.kind === 'cpa' ? original.credential : undefined
  const status = resolveAccountStatus(
    original.kind === 'native'
      ? { kind: 'native', status: original.status }
      : {
          kind: 'cpa',
          status: credential?.status ?? original.status,
          disabled: credential?.disabled,
          unavailable: credential?.unavailable,
          statusMessage: credential?.status_message,
        },
    {
      errorMessage: account?.error_message,
      rateLimitResetAt: account?.rate_limit_reset_at,
      tempUnschedulableReason: account?.temp_unschedulable_reason,
      tempUnschedulableUntil: account?.temp_unschedulable_until,
    }
  )
  const expiry =
    original.kind === 'native'
      ? account?.expires_at
        ? formatTimestampToDate(account.expires_at)
        : t('Never')
      : cpaExpiry(credential ?? {})
  const groupName = original.group_name?.trim()

  return (
    <div
      {...props.rowProps}
      role={props.rowProps?.role ?? (props.interactive ? 'button' : undefined)}
      data-state={props.isSelected ? 'selected' : undefined}
      data-account-card={original.rowId}
      tabIndex={props.interactive ? 0 : undefined}
      className={cn(
        'focus-visible:ring-ring flex h-full min-w-0 flex-col gap-2 focus-visible:ring-2 focus-visible:outline-none',
        props.rowProps?.className
      )}
    >
      <div className='flex min-w-0 items-start gap-2'>
        <span className='shrink-0 pt-0.5'>{renderCell('select')}</span>
        <span aria-hidden='true' className='shrink-0 pt-0.5'>
          <ProviderBadge
            iconKey={platformIconKey(original.platform)}
            iconSize={18}
            label={formatPlatformLabel(original.platform)}
            copyable={false}
            className='min-w-0'
          />
        </span>
        <div className='min-w-0 flex-1 space-y-0.5'>
          <div className='flex min-w-0 items-center gap-1'>
            {original.pinned && (
              <Pin
                aria-label={t('Pinned')}
                className='text-primary size-3 shrink-0'
              />
            )}
            <p className='min-w-0 truncate text-sm font-medium' title={title}>
              {title}
            </p>
          </div>
          {subtitle && (
            <p
              className='text-muted-foreground min-w-0 truncate text-xs'
              title={subtitle}
            >
              {subtitle}
            </p>
          )}
        </div>
        <div className='flex shrink-0 items-center gap-1'>
          <AccountStatusPill status={status} />
          {renderCell('actions')}
        </div>
      </div>

      <div className='min-w-0 flex-1'>{renderCell('usage')}</div>

      <dl className='flex min-w-0 items-center gap-x-2 gap-y-0.5 overflow-hidden text-[11px]'>
        <div className='flex min-w-0 items-baseline gap-1'>
          <dt className={footerLabelClass}>{t('Source')}</dt>
          <dd className='min-w-0 truncate'>{original.sourceLabel}</dd>
        </div>
        {groupName && (
          <div className='flex min-w-0 items-baseline gap-1'>
            <dt className={footerLabelClass}>{t('Group')}</dt>
            <dd className='min-w-0 truncate'>{groupName}</dd>
          </div>
        )}
        <div className='ms-auto flex shrink-0 items-baseline gap-1'>
          <dt className={footerLabelClass}>{t('Expires')}</dt>
          <dd className='tabular-nums'>{expiry}</dd>
        </div>
      </dl>
    </div>
  )
}
