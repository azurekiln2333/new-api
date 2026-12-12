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
import type { Row, Table as TanstackTable } from '@tanstack/react-table'
import type { ComponentProps } from 'react'
import { useTranslation } from 'react-i18next'

import { CodeMobileCard } from '@/components/code-management/code-mobile-card'
import { CodeMobileList } from '@/components/code-management/code-mobile-list'
import { CodeStatusBadge } from '@/components/code-management/code-status-badge'
import { getCodeRowClassName } from '@/components/code-management/code-visual-state'
import { Checkbox } from '@/components/ui/checkbox'
import { formatQuota } from '@/lib/format'

import type { Redemption } from '../types'
import { DataTableRowActions } from './data-table-row-actions'

interface RedemptionsMobileListProps {
  table: TanstackTable<Redemption>
  isLoading: boolean
  getRowProps: (
    row: Row<Redemption>
  ) => Omit<ComponentProps<'div'>, 'children' | 'className'>
}

export function RedemptionsMobileList(props: RedemptionsMobileListProps) {
  const { t } = useTranslation()
  const rows = props.table.getRowModel().rows

  return (
    <CodeMobileList
      table={props.table}
      isLoading={props.isLoading}
      emptyTitle={t('No Redemption Codes Found')}
      emptyDescription={t('No data available')}
    >
      {rows.map((row) => {
        const redemption = row.original
        const inactiveClassName = getCodeRowClassName(redemption, true)
        const inactive = inactiveClassName !== undefined
        return (
          <CodeMobileCard
            key={row.id}
            title={redemption.name}
            kindLabel={t('Redemption Code')}
            code={redemption.key}
            fullCodeLabel={t('Full Code')}
            copyTooltip={t('Copy code')}
            copyAriaLabel={t('Copy redemption code')}
            status={<CodeStatusBadge code={redemption} />}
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
            actions={<DataTableRowActions row={row} />}
            fields={[
              {
                label: t('Type'),
                value: t(
                  redemption.kind === 'subscription' ? 'Subscription' : 'Quota'
                ),
              },
              {
                label: t(
                  redemption.kind === 'subscription'
                    ? 'Subscription plan'
                    : 'Quota'
                ),
                value:
                  redemption.kind === 'subscription'
                    ? redemption.subscription_plan_title ||
                      `#${redemption.subscription_plan_id}`
                    : formatQuota(redemption.quota),
              },
            ]}
            rowProps={props.getRowProps(row)}
            selected={row.getIsSelected()}
            inactive={inactive}
            className={inactiveClassName}
          />
        )
      })}
    </CodeMobileList>
  )
}
