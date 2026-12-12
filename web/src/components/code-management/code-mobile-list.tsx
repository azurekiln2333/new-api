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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { MobileCardList } from '@/components/data-table'
import { Checkbox } from '@/components/ui/checkbox'

export function CodeMobileList<TData>(props: {
  table: Table<TData>
  isLoading: boolean
  emptyTitle: string
  emptyDescription: string
  children: ReactNode
}) {
  const { t } = useTranslation()
  if (props.isLoading || !props.table.getRowModel().rows.length) {
    return (
      <MobileCardList
        table={props.table}
        isLoading={props.isLoading}
        emptyTitle={props.emptyTitle}
        emptyDescription={props.emptyDescription}
      />
    )
  }

  return (
    <div className='divide-border overflow-hidden rounded-lg border'>
      <label className='flex items-center gap-2 border-b px-3 py-2 text-xs'>
        <Checkbox
          checked={props.table.getIsAllPageRowsSelected()}
          indeterminate={props.table.getIsSomePageRowsSelected()}
          onCheckedChange={(checked) =>
            props.table.toggleAllPageRowsSelected(Boolean(checked))
          }
        />
        {t('Select all')}
      </label>
      {props.children}
    </div>
  )
}
