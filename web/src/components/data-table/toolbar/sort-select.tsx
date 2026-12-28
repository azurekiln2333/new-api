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
import type { SortingState } from '@tanstack/react-table'
import { useTranslation } from 'react-i18next'

import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

/** Picks the column a table is sorted by; its header sets the direction. */
export function SortSelect(props: {
  sorting: SortingState
  options: { value: string; label: string; desc?: boolean }[]
  onChange: (sorting: SortingState) => void
}) {
  const { t } = useTranslation()
  return (
    <Select
      value={props.sorting[0]?.id ?? ''}
      items={props.options}
      onValueChange={(value) => {
        const option = props.options.find((item) => item.value === value)
        if (option) {
          props.onChange([{ id: option.value, desc: option.desc === true }])
        }
      }}
    >
      <SelectTrigger
        aria-label={t('Sort')}
        className='bg-background min-w-[140px]'
      >
        <SelectValue />
      </SelectTrigger>
      <SelectContent alignItemWithTrigger={false}>
        {props.options.map((option) => (
          <SelectItem key={option.value} value={option.value}>
            {option.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}
