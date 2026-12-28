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
import { useTranslation } from 'react-i18next'

import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import { cn } from '@/lib/utils'

/**
 * One line that says why something is wrong. It is cut off instead of growing
 * the row; pressing it opens the whole text and what to do about it.
 */
export function AccountReasonLine(props: {
  title: string
  text: string
  /** When the condition ends on its own, already written out. */
  until?: string
  advice?: string
  className?: string
}) {
  const { t } = useTranslation()
  return (
    <Popover>
      <PopoverTrigger
        render={
          <button
            type='button'
            data-table-text='secondary'
            title={t('Click to view full details')}
            className={cn(
              'text-destructive focus-visible:ring-ring block max-w-full truncate rounded-sm text-start text-xs hover:underline focus-visible:ring-2 focus-visible:outline-none',
              props.className
            )}
          />
        }
      >
        {props.text}
      </PopoverTrigger>
      <PopoverContent align='start' className='w-80 max-w-[calc(100vw-2rem)]'>
        <PopoverTitle>{props.title}</PopoverTitle>
        <p className='max-h-48 overflow-y-auto break-words whitespace-pre-wrap'>
          {props.text}
        </p>
        {props.until && <p>{props.until}</p>}
        {props.advice && (
          <p className='text-muted-foreground'>{props.advice}</p>
        )}
      </PopoverContent>
    </Popover>
  )
}
