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
import type { Table as TanstackTable } from '@tanstack/react-table'
import type { ComponentProps } from 'react'
import { useTranslation } from 'react-i18next'

import { CodeMobileCard } from '@/components/code-management/code-mobile-card'
import { CodeMobileList } from '@/components/code-management/code-mobile-list'
import { CodeStatusBadge } from '@/components/code-management/code-status-badge'
import { getCodeRowClassName } from '@/components/code-management/code-visual-state'
import { TruncatedCell } from '@/components/data-table'
import { Checkbox } from '@/components/ui/checkbox'
import { formatTimestampToDate } from '@/lib/format'

import type { Invitation } from '../api'
import { InvitationLinkCopyButton } from './invitation-link-copy-button'
import { InvitationRowActions } from './invitation-row-actions'

export function InvitationMobileList(props: {
  table: TanstackTable<Invitation>
  isLoading: boolean
  getRowProps: (
    row: Invitation
  ) => Omit<ComponentProps<'div'>, 'children' | 'className'>
  onEdit: (row: Invitation) => void
  onToggle: (row: Invitation) => void
  onDownload: (row: Invitation) => void
  onDelete: (row: Invitation) => void
  updatePending: boolean
}) {
  const { t } = useTranslation()
  const rows = props.table.getRowModel().rows

  return (
    <CodeMobileList
      table={props.table}
      isLoading={props.isLoading}
      emptyTitle={t('No invitation codes found')}
      emptyDescription={t('No data available')}
    >
      {rows.map((row) => {
        const invitation = row.original
        const inactiveClassName = getCodeRowClassName(invitation, true, true)
        const inactive = inactiveClassName !== undefined
        return (
          <CodeMobileCard
            key={row.id}
            title={
              <TruncatedCell className='font-semibold' tabIndex={0}>
                {invitation.name}
              </TruncatedCell>
            }
            kindLabel={t('Invitation code')}
            code={invitation.key}
            fullCodeLabel={t('Full Code')}
            copyTooltip={t('Copy code')}
            copyAriaLabel={t('Copy invitation code')}
            codeAccessory={
              <InvitationLinkCopyButton
                code={invitation.key}
                tooltip={t('Copy invitation link')}
                className='size-7'
                iconClassName='size-3.5'
              />
            }
            status={<CodeStatusBadge code={invitation} expiresAtBoundary />}
            selection={
              <Checkbox
                className='mt-0.5'
                checked={row.getIsSelected()}
                onCheckedChange={(checked) =>
                  row.toggleSelected(Boolean(checked))
                }
                aria-label={t('Select row {{number}}', {
                  number: row.index + 1,
                })}
              />
            }
            actions={
              <InvitationRowActions
                invitation={invitation}
                updatePending={props.updatePending}
                onEdit={() => props.onEdit(invitation)}
                onToggle={() => props.onToggle(invitation)}
                onDownload={() => props.onDownload(invitation)}
                onDelete={() => props.onDelete(invitation)}
              />
            }
            fields={[
              {
                label: t('Created time'),
                value: formatTimestampToDate(invitation.created_time),
              },
              {
                label: t('Expiration time'),
                value: invitation.expired_time
                  ? formatTimestampToDate(invitation.expired_time)
                  : t('Never'),
              },
              {
                label: t('Used by'),
                value: invitation.used_user_id
                  ? String(invitation.used_user_id)
                  : '-',
              },
              {
                label: t('Used time'),
                value: invitation.used_time
                  ? formatTimestampToDate(invitation.used_time)
                  : '-',
              },
            ]}
            rowProps={{ ...props.getRowProps(invitation), role: 'group' }}
            selected={row.getIsSelected()}
            inactive={inactive}
            className={inactiveClassName}
          />
        )
      })}
    </CodeMobileList>
  )
}
