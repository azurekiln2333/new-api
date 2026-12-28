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
import type { Table } from '@tanstack/react-table'
import { Server } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DataTableFacetedFilter,
  DataTableToolbar,
} from '@/components/data-table'
import { SortSelect } from '@/components/data-table/toolbar/sort-select'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'

import type { AccountSortKey, UnifiedAccountRow } from '../types'

export interface AccountFilterOption {
  value: string
  label: string
  iconNode?: ReactNode
}

/** Selects every card of the page; the table has this in its header. */
export function AccountsSelectPage(props: { table: Table<UnifiedAccountRow> }) {
  const { t } = useTranslation()
  return (
    <label className='text-muted-foreground flex w-fit items-center gap-2 px-3 text-sm'>
      <Checkbox
        checked={props.table.getIsAllPageRowsSelected()}
        indeterminate={props.table.getIsSomePageRowsSelected()}
        onCheckedChange={(checked) =>
          props.table.toggleAllPageRowsSelected(checked === true)
        }
      />
      {t('Select all')}
    </label>
  )
}

/**
 * Filters of the credential list: search, platform, source, group and order.
 * The ones used less often open with the expand button.
 */
export function AccountsToolbar(props: {
  table: Table<UnifiedAccountRow>
  platforms: AccountFilterOption[]
  sources: AccountFilterOption[]
  groups: AccountFilterOption[]
  /** Configured CPA sources; their dialog opens next to the source filter. */
  sourceCount: number
  onManageSources: () => void
  sort: AccountSortKey
  onSortChange: (sort: AccountSortKey) => void
  /** A filter behind the expand button narrows the list. */
  moreFiltersActive: boolean
  /** Table or cards; phones always show cards and have nothing to switch. */
  viewToggle?: ReactNode
  /** Columns can only be chosen while there are columns. */
  hideColumns: boolean
  onReset: () => void
}) {
  const { t } = useTranslation()
  const table = props.table
  return (
    <DataTableToolbar
      table={table}
      searchPlaceholder={t('Filter by name...')}
      searchDebounceMs={400}
      onReset={props.onReset}
      collapsibleOnMobile
      className='border-0 bg-transparent p-0'
      viewToggle={props.viewToggle}
      hideViewOptions={props.hideColumns}
      hasExpandedActiveFilters={props.moreFiltersActive}
      additionalSearch={
        <>
          <DataTableFacetedFilter
            column={table.getColumn('platform')}
            title={t('Platform')}
            options={props.platforms}
            singleSelect
          />
          <DataTableFacetedFilter
            column={table.getColumn('source')}
            title={t('Source')}
            options={props.sources}
            singleSelect
          />
          {props.sourceCount > 0 && (
            <Button
              variant='ghost'
              className='text-muted-foreground px-2'
              onClick={props.onManageSources}
            >
              <Server aria-hidden='true' />
              {t('Manage sources ({{count}})', { count: props.sourceCount })}
            </Button>
          )}
          {props.groups.length > 0 && (
            <DataTableFacetedFilter
              column={table.getColumn('group_name')}
              title={t('Group')}
              options={props.groups}
              singleSelect
            />
          )}
          <SortSelect
            sorting={[{ id: props.sort, desc: false }]}
            options={[
              { value: 'priority', label: t('Sort: Priority') },
              { value: 'weight', label: t('Sort: Weight') },
              { value: 'recent', label: t('Sort: Recently used') },
              { value: 'quota_remaining', label: t('Sort: Remaining quota') },
              { value: 'created', label: t('Sort: Created time') },
            ]}
            onChange={(sorting) => {
              const next = sorting[0]?.id
              if (next) props.onSortChange(next as AccountSortKey)
            }}
          />
        </>
      }
      expandable={
        <>
          <DataTableFacetedFilter
            column={table.getColumn('type')}
            title={t('Type')}
            options={[
              { value: 'oauth', label: 'OAuth' },
              { value: 'setup-token', label: t('Setup token') },
              { value: 'apikey', label: t('API Key') },
              { value: 'upstream', label: t('Upstream') },
            ]}
            singleSelect
          />
          <DataTableFacetedFilter
            column={table.getColumn('status')}
            title={t('Status')}
            options={[
              { value: 'active', label: t('Healthy') },
              { value: 'disabled', label: t('Disabled') },
              { value: 'error', label: t('Abnormal') },
              { value: 'rate_limited', label: t('Rate limited') },
            ]}
            singleSelect
          />
          <DataTableFacetedFilter
            column={table.getColumn('pinned')}
            title={t('Pinned')}
            options={[
              { value: 'true', label: t('Pinned') },
              { value: 'false', label: t('Unpinned') },
            ]}
            singleSelect
          />
          <DataTableFacetedFilter
            column={table.getColumn('visibility')}
            title={t('Visibility')}
            options={[
              { value: 'visible', label: t('Visible') },
              { value: 'all', label: t('All') },
              { value: 'hidden', label: t('Hidden from list') },
            ]}
            singleSelect
          />
        </>
      }
    />
  )
}
