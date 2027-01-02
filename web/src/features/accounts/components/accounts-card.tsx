import type { Row } from '@tanstack/react-table'
import type { ComponentProps, ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Checkbox } from '@/components/ui/checkbox'

import { accountRowExpiry, accountRowStatus } from '../lib/account-row'
import type { UnifiedAccountRow } from '../types'
import {
  AccountRowExpiry,
  AccountRowGroupTags,
  AccountRowIconActions,
  AccountRowIdentity,
  AccountRowSource,
  AccountRowUsage,
} from './account-row-cells'
import { AccountStatusPill, AccountStatusReason } from './account-status'

function CardFact(props: { label: string; children: ReactNode }) {
  return (
    <div className='flex max-w-full min-w-0 items-baseline gap-1'>
      <dt className='text-muted-foreground shrink-0'>{props.label}</dt>
      <dd className='min-w-0 truncate'>{props.children}</dd>
    </div>
  )
}

/**
 * One credential as a card: the same facts and actions as its row in the list.
 * Name and status come first, then the usage, and the rest stays at the bottom
 * so the cards of one line keep an equal height.
 */
export function AccountsCard(props: {
  row: Row<UnifiedAccountRow>
  isSelected: boolean
  rowProps: ComponentProps<'div'>
}) {
  const { t } = useTranslation()
  const row = props.row.original
  return (
    <div
      {...props.rowProps}
      role='group'
      data-account-card={row.rowId}
      className='focus-visible:ring-ring flex h-full min-w-0 cursor-pointer flex-col gap-2 rounded-md focus-visible:ring-2 focus-visible:outline-none'
    >
      <div className='flex min-w-0 items-start gap-2'>
        <Checkbox
          className='mt-1 shrink-0'
          checked={props.isSelected}
          onCheckedChange={(checked) =>
            props.row.toggleSelected(checked === true)
          }
          aria-label={t('Select row')}
        />
        <div className='min-w-0 flex-1'>
          <AccountRowIdentity row={row} />
        </div>
        <AccountStatusPill
          status={accountRowStatus(row)}
          className='mt-0.5 shrink-0'
        />
      </div>
      <AccountStatusReason row={row} />
      <div className='min-w-0 flex-1'>
        <AccountRowUsage row={row} stacked />
      </div>
      <div className='flex min-w-0 items-end justify-between gap-2'>
        <div className='flex min-h-7 min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1 text-xs'>
          <dl className='contents'>
            <CardFact label={t('Source')}>
              <AccountRowSource row={row} />
            </CardFact>
            {accountRowExpiry(row) > 0 && (
              <CardFact label={t('Expires at')}>
                <AccountRowExpiry row={row} />
              </CardFact>
            )}
          </dl>
          <AccountRowGroupTags row={row} max={3} />
        </div>
        <AccountRowIconActions row={row} />
      </div>
    </div>
  )
}
