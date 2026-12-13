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
import type { CellContext, HeaderContext } from '@tanstack/react-table'
import { useTranslation } from 'react-i18next'

import { Checkbox } from '@/components/ui/checkbox'

// Stable column renderer identities keep keyboard focus on selection changes.
export function CodeSelectAll<TData>(props: HeaderContext<TData, unknown>) {
  const { t } = useTranslation()
  return (
    <Checkbox
      aria-label={t('Select all')}
      checked={props.table.getIsAllPageRowsSelected()}
      indeterminate={props.table.getIsSomePageRowsSelected()}
      onCheckedChange={(checked) =>
        props.table.toggleAllPageRowsSelected(Boolean(checked))
      }
    />
  )
}

export function CodeSelectRow<TData>(props: CellContext<TData, unknown>) {
  const { t } = useTranslation()
  return (
    <Checkbox
      aria-label={t('Select row')}
      checked={props.row.getIsSelected()}
      onCheckedChange={(checked) => props.row.toggleSelected(Boolean(checked))}
    />
  )
}
