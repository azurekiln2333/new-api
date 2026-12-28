/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { Pin } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import {
  accountRowEmail,
  accountRowPlan,
  accountRowType,
} from '../lib/account-row'
import type { UnifiedAccountRow } from '../types'
import { AccountPlatformIcon } from './account-platform-icon'

/**
 * Who a credential belongs to: the platform as a logo, the name, and below it
 * the plan. File names, IDs and the platform's name are in the details.
 */
export function AccountIdentity(props: {
  row: UnifiedAccountRow
  /** Told apart from a credential with the same name in the same source. */
  mark?: string
}) {
  const { t } = useTranslation()
  const { row } = props
  const email = accountRowEmail(row)
  const second = [
    accountRowPlan(row) || t(accountRowType(row)),
    // A local account may carry any name, so its email still says who it is.
    email.toLowerCase() === row.name.trim().toLowerCase() ? '' : email,
  ]
    .filter(Boolean)
    .join(' · ')
  return (
    <div className='flex min-w-0 items-center gap-2.5'>
      <AccountPlatformIcon platform={row.platform} />
      <div className='min-w-0 flex-1'>
        <div className='flex min-w-0 items-center gap-1'>
          {row.pinned && (
            <Pin
              aria-label={t('Pinned')}
              className='text-primary size-3 shrink-0'
            />
          )}
          <p className='min-w-0 truncate text-sm font-medium' title={row.name}>
            {row.name}
          </p>
          {props.mark && (
            <span
              data-table-text='secondary'
              className='text-muted-foreground shrink-0 text-xs'
            >
              {props.mark}
            </span>
          )}
        </div>
        {second && (
          <p
            data-table-text='secondary'
            className='text-muted-foreground min-w-0 truncate text-xs'
            title={second}
          >
            {second}
          </p>
        )}
      </div>
    </div>
  )
}
