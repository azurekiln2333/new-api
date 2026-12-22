import type { ComponentProps } from 'react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import {
  ACCOUNT_STATUS_TONE,
  accountStatusGroup,
  resolveAccountStatus,
  type AccountStatusGroup,
  type ResolvedAccountStatus,
  type ResolvedStatusCode,
} from '../lib/account-status'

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

export { ACCOUNT_STATUS_TONE, accountStatusGroup, resolveAccountStatus }
export type { AccountStatusGroup, ResolvedAccountStatus, ResolvedStatusCode }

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
