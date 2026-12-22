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
import type { PriorityChange } from '@/features/channels/lib/channel-priority-order'

import type { ModelChannelPriorityItem } from '../types'

/**
 * Renumbers the complete channel list in display order.
 *
 * The top channel becomes N and each channel below it one less, so the highest
 * priority still wins first and the visible order never changes. `previous` is
 * the scope override the channel had, so undo can write it back exactly,
 * including null (inherited). Channels whose override already matches are not
 * reported, and the list a filter leaves visible is never what is numbered.
 */
export function planChannelPriorityRenumber(
  items: ModelChannelPriorityItem[],
  group: string
): PriorityChange[] {
  const changes: PriorityChange[] = []
  items.forEach((item, index) => {
    const priority = items.length - index
    const previous =
      group === '' ? item.all_groups_priority : item.group_priority
    if (previous === priority) return
    changes.push({ id: item.id, previous, priority })
  })
  return changes
}
