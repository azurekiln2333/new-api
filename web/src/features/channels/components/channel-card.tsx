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
import { flexRender, type Row } from '@tanstack/react-table'
import { memo } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge, StatusBadgeTypeContext } from '@/components/status-badge'
import { cn } from '@/lib/utils'

import { CHANNEL_STATUS, CHANNEL_TYPE_TASK_PLUGIN } from '../constants'
import { useTaskPluginOption } from '../hooks/use-task-plugin-option'
import { isTagAggregateRow, parseChannelSettings } from '../lib'
import type { Channel } from '../types'
import { ChannelQuotaCell } from './channel-budget-cell'
import { ChannelConcurrencyCell } from './channel-concurrency-context'
import { ChannelRowActionsLayoutContext } from './channel-row-actions-context'
import { ChannelTypeLogo } from './channel-type-badge'
import { useChannels } from './channels-provider'

const SENSITIVE_MASK = '••••'

/**
 * Bespoke channel card for the card view. Reuses the existing cell renderers
 * via `flexRender`, showing only the type icon before the name while preserving
 * row selection, id, name/remark + warning icons, status (with tooltips), inline
 * priority/weight spinners, balance refresh, response/test times, tag
 * expand-collapse, and the per-row (or per-tag) actions menu. Channel groups
 * and the models each group reaches live in the details drawer.
 */
function ChannelCardComponent({
  row,
  isSelected,
  reorderEnabled = false,
  interactive = false,
}: {
  row: Row<Channel>
  isSelected: boolean
  reorderEnabled?: boolean
  /**
   * Makes the card body a keyboard target for opening channel details; the
   * pointer click is handled by the table region. Disabled for tag rows and
   * while reordering.
   */
  interactive?: boolean
}) {
  const { t } = useTranslation()
  const { sensitiveVisible } = useChannels()
  const isTagRow = isTagAggregateRow(row.original)
  const pluginKey =
    row.original.type === CHANNEL_TYPE_TASK_PLUGIN
      ? parseChannelSettings(row.original.setting).task_plugin_key
      : undefined
  const plugin = useTaskPluginOption(pluginKey)
  const pluginIcon = plugin ?? (pluginKey ? { key: pluginKey } : undefined)
  const cells = row.getAllCells()

  const renderCell = (id: string) => {
    const cell = cells.find((c) => c.column.id === id)
    if (!cell || !cell.column.columnDef.cell) {
      return null
    }
    return flexRender(cell.column.columnDef.cell, cell.getContext())
  }

  const reorderCell = reorderEnabled ? renderCell('reorder') : null
  const selectCell = renderCell('select')
  const nameCell = renderCell('name')
  const statusCell = renderCell('status')
  const actionsCell = renderCell('actions')
  const priorityCell = renderCell('priority')
  const weightCell = renderCell('weight')
  const balanceCell = renderCell('balance')
  const usedTokensCell = renderCell('used_tokens')
  const responseCell = renderCell('response_time')
  // The existing cell already renders relative text with the exact timestamp in
  // its tooltip, so the card reuses it instead of duplicating that formatting.
  const testTimeCell = renderCell('test_time')

  const labelClass = 'text-muted-foreground text-[11px] font-medium select-none'
  const valueClass = 'min-w-0 text-sm tabular-nums'
  // Shared badges truncate both the root and inner label. TooltipTrigger
  // replaces the badge's slot, so include both renderings only in these card
  // metric values to keep response and relative test time readable.
  const statusValueClass = cn(
    valueClass,
    'max-w-full wrap-anywhere',
    '[&_:is([data-slot=status-badge],[data-slot=tooltip-trigger])]:!ml-0 [&_:is([data-slot=status-badge],[data-slot=tooltip-trigger])]:whitespace-normal',
    '[&_:is([data-slot=status-badge],[data-slot=tooltip-trigger])>span]:overflow-visible [&_:is([data-slot=status-badge],[data-slot=tooltip-trigger])>span]:text-clip [&_:is([data-slot=status-badge],[data-slot=tooltip-trigger])>span]:whitespace-normal'
  )

  // In card view the enable/disable state is already conveyed by the inline
  // power toggle, so the plain "Enabled"/"Disabled" badge is redundant. Keep
  // only the informative states (e.g. auto-disabled, unknown) and tag rows.
  const showStatusBadge =
    isTagRow ||
    (row.original.status !== CHANNEL_STATUS.ENABLED &&
      row.original.status !== CHANNEL_STATUS.MANUAL_DISABLED)

  return (
    <ChannelRowActionsLayoutContext.Provider value='card'>
      <div
        data-state={isSelected ? 'selected' : undefined}
        role={interactive ? 'button' : undefined}
        tabIndex={interactive ? 0 : undefined}
        data-activates-channel-details={interactive ? true : undefined}
        className='focus-visible:ring-ring flex min-w-0 flex-col gap-2 rounded-sm focus-visible:ring-2 focus-visible:outline-none'
      >
        {/* Row 1: selection, type icon, channel name and id, then concurrency
          and the status/action icons. Type text belongs only to table view. */}
        <div className='flex items-start justify-between gap-2'>
          <div className='flex min-w-0 flex-1 items-center gap-2'>
            {reorderCell}
            {!isTagRow && selectCell && (
              <span className='shrink-0'>{selectCell}</span>
            )}
            <div className='min-w-0 flex-1 overflow-hidden text-sm'>
              {isTagRow ? (
                nameCell
              ) : (
                <div className='flex min-w-0 items-start gap-1.5'>
                  <span aria-hidden='true' className='shrink-0'>
                    <ChannelTypeLogo
                      type={row.original.type}
                      plugin={pluginIcon}
                      size={18}
                    />
                  </span>
                  {nameCell}
                </div>
              )}
              {!isTagRow && (
                <div className={labelClass}>
                  #{sensitiveVisible ? row.original.id : SENSITIVE_MASK}
                </div>
              )}
            </div>
          </div>
          {/* Concurrency sits directly beside the name/ID, before the icons. */}
          <div className='flex min-w-0 items-center gap-1.5'>
            <ChannelConcurrencyCell
              channelId={row.original.id}
              aggregate={isTagRow}
              numericOnly
            />
            {showStatusBadge && statusCell}
            {!showStatusBadge && row.original.hidden && (
              <StatusBadge
                label={t('Hidden', { context: 'channel' })}
                variant='warning'
                size='sm'
                copyable={false}
              />
            )}
            {actionsCell}
          </div>
        </div>

        {/* Metrics: the left column holds used tokens then billed used quota
          over the configured local total, the right column the response and
          last-test readings. The columns wrap below their own narrow
          threshold, so a narrow card stacks instead of overflowing. */}
        <StatusBadgeTypeContext.Provider value='text'>
          <div
            data-card-metric-layout='main'
            className='flex min-w-0 flex-wrap gap-x-6 gap-y-2'
          >
            <dl
              data-card-metric-column='usage'
              className='flex min-w-0 flex-[1_1_8rem] flex-col gap-1.5'
            >
              <div className='flex min-w-0 flex-col gap-0.5'>
                <dt className={labelClass}>{t('Used tokens')}</dt>
                <dd className={valueClass}>
                  {usedTokensCell ?? (
                    <span className='text-muted-foreground'>-</span>
                  )}
                </dd>
              </div>
              <div className='flex min-w-0 flex-col gap-0.5'>
                <dt className={labelClass}>
                  {t('Used')} / {t('Total')}
                </dt>
                <dd
                  className={cn(
                    valueClass,
                    '[&_[data-slot=status-badge]]:!ml-0 [&>div]:ml-0',
                    '[&>div]:flex-wrap [&>div]:gap-x-3'
                  )}
                >
                  <ChannelQuotaCell
                    channelId={row.original.id}
                    usedQuota={row.original.used_quota}
                    aggregate={isTagRow}
                    fallback={
                      balanceCell ?? (
                        <span className='text-muted-foreground'>-</span>
                      )
                    }
                  />
                </dd>
              </div>
            </dl>

            <dl
              data-card-metric-column='state'
              className='flex min-w-0 flex-[1_1_8rem] flex-col gap-1.5'
            >
              <div className='flex min-w-0 flex-wrap items-baseline gap-x-1.5 gap-y-0.5'>
                <dt className={cn(labelClass, 'min-w-0 wrap-anywhere')}>
                  {t('Response')}
                </dt>
                <dd className={statusValueClass}>
                  {responseCell ?? (
                    <span className='text-muted-foreground'>-</span>
                  )}
                </dd>
              </div>
              <div className='flex min-w-0 flex-wrap items-baseline gap-x-1.5 gap-y-0.5'>
                <dt className={cn(labelClass, 'min-w-0 wrap-anywhere')}>
                  {t('Last Tested')}
                </dt>
                <dd className={statusValueClass}>
                  {testTimeCell ?? (
                    <span className='text-muted-foreground'>-</span>
                  )}
                </dd>
              </div>
            </dl>
          </div>

          {/* Priority and weight keep their own bottom row, side by side. */}
          <dl
            data-card-metric-row='priority'
            className='flex min-w-0 flex-wrap items-center justify-between gap-x-5 gap-y-1'
          >
            <div className='flex min-w-0 items-center gap-1.5'>
              <dt className={labelClass}>{t('Priority')}</dt>
              <dd data-column-id='priority'>{priorityCell}</dd>
            </div>
            <div className='flex min-w-0 items-center gap-1.5'>
              <dt className={labelClass}>{t('Weight')}</dt>
              <dd>{weightCell}</dd>
            </div>
          </dl>
        </StatusBadgeTypeContext.Provider>
      </div>
    </ChannelRowActionsLayoutContext.Provider>
  )
}

/**
 * Memoized so each card only re-renders when its own react-table row reference
 * changes, instead of every card re-rendering whenever the parent table state
 * (filters, pagination, sensitive toggle, etc.) updates.
 */
export const ChannelCard = memo(ChannelCardComponent)
