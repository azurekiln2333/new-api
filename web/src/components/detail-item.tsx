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
import type { ReactNode } from 'react'

import { cn } from '@/lib/utils'

/** One labelled value of a details dialog. Without a value there is nothing to
 * tell, so the whole entry stays away. */
export function DetailItem(props: {
  label: string
  /** Spans the whole row, for long values. */
  wide?: boolean
  className?: string
  children: ReactNode
}) {
  if (!props.children) return null
  return (
    <div className={cn('min-w-0', props.wide && 'sm:col-span-2')}>
      <dt className='text-muted-foreground text-xs'>{props.label}</dt>
      <dd className={cn('mt-1 text-sm break-words', props.className)}>
        {props.children}
      </dd>
    </div>
  )
}
