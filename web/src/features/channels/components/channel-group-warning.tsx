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
/* eslint-disable react-refresh/only-export-components */
import { AlertTriangle } from 'lucide-react'
import { createContext, useContext } from 'react'
import { useTranslation } from 'react-i18next'

import { GroupBadge } from '@/components/group-badge'
import { StatusBadge } from '@/components/status-badge'

import { parseGroupsList } from '../lib'
import { ChannelRowActionsLayoutContext } from './channel-row-actions-context'

const SENSITIVE_MASK = '••••'

export const ChannelConfiguredGroupsContext = createContext<
  ReadonlySet<string> | undefined
>(undefined)

export function ChannelGroupWarning(props: {
  group: string
  sensitiveVisible: boolean
}) {
  const { t } = useTranslation()
  const layout = useContext(ChannelRowActionsLayoutContext)
  const configuredGroups = useContext(ChannelConfiguredGroupsContext)
  // Channel cards keep uniform heights; missing-group warnings are shown in
  // the channel details drawer (and table rows) instead of on cards.
  if (layout === 'card' || !configuredGroups) return null
  const missingGroups = [...new Set(parseGroupsList(props.group))].filter(
    (group) => !configuredGroups.has(group)
  )
  if (!missingGroups.length) return null

  return (
    <div
      role='note'
      aria-label={t('Group no longer exists')}
      className='flex max-w-full min-w-0 flex-wrap items-center gap-1'
    >
      <StatusBadge
        label={t('Group no longer exists')}
        variant='warning'
        icon={AlertTriangle}
        copyable={false}
        className='h-auto whitespace-normal [&>span]:overflow-visible [&>span]:whitespace-normal'
      />
      {missingGroups.map((group) => (
        <GroupBadge
          key={group}
          group={group}
          label={props.sensitiveVisible ? undefined : SENSITIVE_MASK}
          size='sm'
        />
      ))}
    </div>
  )
}
