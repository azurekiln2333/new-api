import type { ComponentProps } from 'react'
import { useTranslation } from 'react-i18next'

import { formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import { accountRowStatus } from '../lib/account-row'
import {
  accountStatusAdvice,
  type ResolvedAccountStatus,
} from '../lib/account-status'
import type { UnifiedAccountRow } from '../types'
import { AccountReasonLine } from './account-reason-line'

function statusBadgeTone(variant: string | null | undefined): string {
  switch (variant) {
    case 'success':
      return 'border-transparent bg-emerald-500/12 text-emerald-700 dark:text-emerald-300'
    case 'danger':
      return 'border-transparent bg-destructive/12 text-destructive'
    case 'warning':
      return 'border-transparent bg-amber-500/15 text-amber-700 dark:text-amber-300'
    case 'info':
      return 'border-transparent bg-sky-500/12 text-sky-700 dark:text-sky-300'
    case 'purple':
      return 'border-transparent bg-violet-500/12 text-violet-700 dark:text-violet-300'
    case 'neutral':
    default:
      return 'border-transparent bg-muted text-muted-foreground'
  }
}

export function AccountStatusPill(
  props: ComponentProps<'span'> & {
    status: ResolvedAccountStatus
    label?: string
  }
) {
  const { t } = useTranslation()
  const { status, label, className, ...rest } = props
  return (
    <span
      data-slot='status-badge'
      data-status={status.code}
      className={cn(
        'inline-flex h-5 w-fit max-w-full min-w-0 shrink items-center truncate rounded-md border px-1.5 text-xs leading-none font-medium whitespace-nowrap',
        statusBadgeTone(status.variant),
        className
      )}
      {...rest}
    >
      <span className='min-w-0 truncate leading-normal'>
        {label ?? t(status.label)}
      </span>
    </span>
  )
}

/** Why a credential is not in use, in one line that opens to what to do. */
export function AccountStatusReason(props: {
  row: UnifiedAccountRow
  className?: string
}) {
  const { t } = useTranslation()
  const status = accountRowStatus(props.row)
  // A healthy credential has nothing to explain, whatever the source says.
  if (status.code === 'active' || status.code === 'refreshing') return null
  const until = status.until
    ? t('Cooldown ends at {{time}}', {
        time: formatTimestampToDate(status.until),
      })
    : ''
  const reason = t(status.detail) || until
  const advice = t(accountStatusAdvice(status.code, props.row.kind))
  if (!reason && !advice) return null
  return (
    <AccountReasonLine
      title={t(status.label)}
      // Without a reported reason the line says what to do instead.
      text={reason || advice}
      until={reason === until ? undefined : until}
      advice={reason ? advice : undefined}
      className={cn(
        status.variant !== 'danger' && 'text-muted-foreground',
        props.className
      )}
    />
  )
}

export function AccountStatusCell(props: { row: UnifiedAccountRow }) {
  return (
    <div className='min-w-0 space-y-0.5'>
      <AccountStatusPill status={accountRowStatus(props.row)} />
      <AccountStatusReason row={props.row} />
    </div>
  )
}
