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
import { createContext, useContext } from 'react'

import type { Account, UnifiedAccountRow } from '../types'

/** What a row of the list and its card share: page state and actions. */
export interface AccountRowActions {
  /** Short marks for credentials that would otherwise look the same. */
  marks: ReadonlyMap<string, string>
  /** Rows whose usage is being refreshed, by `rowIdentityKey`. */
  refreshing: ReadonlySet<string>
  /** Why the last refresh of a CPA row failed, by `rowIdentityKey`. */
  usageErrors: ReadonlyMap<string, string>
  /** CPA sources the server fetches on its own. */
  enabledSourceIds: ReadonlySet<number>
  /** CPA sources that refused the last request; their rows cannot retry. */
  stoppedSourceIds: ReadonlySet<number>
  /** Rows whose metadata is saving; their action trigger stays disabled until
   * the list refetch that follows the save settles, so a second action cannot
   * open a menu the refetch would close by re-sorting the rows. */
  metadataPending: ReadonlySet<string>
  onRefreshUsage: (row: UnifiedAccountRow) => void
  onEdit: (account: Account) => void
  onDelete: (account: Account) => void
  onTest: (account: Account) => void
  /** Opens the organization behind a CNB account. */
  onManageCnb: (account: Account) => void
  onManageCpaSource: (sourceId: number) => void
  onTogglePin: (row: UnifiedAccountRow) => void
  onToggleHidden: (row: UnifiedAccountRow) => void
  onEditGroup: (row: UnifiedAccountRow) => void
  onEditTags: (row: UnifiedAccountRow) => void
}

export const AccountRowContext = createContext<AccountRowActions | null>(null)

export function useAccountRowActions(): AccountRowActions {
  const actions = useContext(AccountRowContext)
  if (!actions) {
    throw new Error('useAccountRowActions must be used inside the account list')
  }
  return actions
}
