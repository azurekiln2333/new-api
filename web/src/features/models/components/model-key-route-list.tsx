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
import { GripVertical } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { ChannelTypeLogo } from '@/features/channels/components/channel-type-badge'
import {
  getChannelStatusBadge,
  getMultiKeyStatusBadge,
} from '@/features/channels/lib/channel-utils'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import { useModelKeyRouteDrag } from '../hooks/use-model-key-route-drag'
import type { ModelKeyRouteOrder } from '../types'

export function ModelKeyRouteList(props: {
  model: string
  order: ModelKeyRouteOrder
  showDisabledKeys: boolean
  enabled: boolean
  save: (entryIds: string[], revision: string) => Promise<boolean>
  onDraggingChange: (dragging: boolean) => void
  /** Set when the channel editor is open for a Key card, either mode. */
  onOpenChannel?: (channelId: number) => void
  onEditRouting?: (entryId: string) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const visibleItems = props.showDisabledKeys
    ? props.order.items
    : props.order.items.filter(
        (item) => item.channel_status === 1 && item.key_status === 1
      )
  const drag = useModelKeyRouteDrag({
    items: props.order.items,
    visibleItems,
    revision: props.order.revision,
    enabled: props.enabled,
    save: props.save,
    onDraggingChange: props.onDraggingChange,
  })
  if (!visibleItems.length) {
    return <EmptyState title={t('No Keys available')} className='min-h-24' />
  }

  return (
    <ol
      ref={drag.root}
      {...drag.rootEvents}
      aria-label={t('Keys for {{model}}', { model: props.model })}
      className='flex flex-wrap gap-2'
    >
      {visibleItems.map((item) => {
        const channelStatus = getChannelStatusBadge(item.channel_status)
        const keyStatus = getMultiKeyStatusBadge(item.key_status)
        const disabled = item.channel_status !== 1 || item.key_status !== 1
        let keyDisabledReason = t(keyStatus.label)
        if (item.key_status === 2) {
          keyDisabledReason = t('Key disabled (manual)')
        } else if (item.key_status === 3) {
          keyDisabledReason = t('Key auto-disabled')
        }
        const keyName =
          item.key_name ||
          t('Key #{{index}}', {
            index: formatNumber(item.key_index + 1, locale),
          })
        const current =
          item.concurrency_current === null
            ? t('Unknown')
            : formatNumber(item.concurrency_current, locale)
        const limitKnown = item.concurrency_limit_known !== false
        let limit = '∞'
        if (!limitKnown) {
          limit = t('Unknown')
        } else if (item.concurrency_limit && item.concurrency_limit > 0) {
          limit = formatNumber(item.concurrency_limit, locale)
        }
        let scope = t('Unknown')
        if (item.concurrency_scope === 'cluster') {
          scope = t('Cluster')
        } else if (item.concurrency_scope === 'instance') {
          scope = t('Instance')
        }
        const targeted = drag.drop?.targetId === item.entry_id
        const opensChannel = Boolean(props.onOpenChannel)
        const keyPriority = item.entry_priority
        const keyWeight = item.entry_weight
        const modelPriority = item.priority_override
        const modelWeight = item.weight_override
        const effectivePriority =
          item.effective_priority ?? modelPriority ?? keyPriority ?? 0
        const effectiveWeight =
          item.effective_weight ?? modelWeight ?? keyWeight ?? 1

        return (
          <li
            key={item.entry_id}
            data-route-entry-id={item.entry_id}
            className={cn(
              'bg-background relative flex w-full min-w-0 flex-col gap-1.5',
              'rounded-lg border p-2 sm:w-52',
              disabled && 'bg-muted/50 text-muted-foreground',
              opensChannel && 'hover:border-ring',
              drag.sourceId !== null && 'select-none',
              drag.sourceId === item.entry_id && 'opacity-50',
              targeted &&
                drag.drop?.position === 'before' && [
                  'before:bg-primary before:absolute before:inset-y-0',
                  'before:-left-1.5 before:w-1 before:rounded-full',
                ],
              targeted &&
                drag.drop?.position === 'after' && [
                  'after:bg-primary after:absolute after:inset-y-0',
                  'after:-right-1.5 after:w-1 after:rounded-full',
                ]
            )}
          >
            {/* The editor button covers the card; the drag handle is a sibling. */}
            {opensChannel && (
              <Button
                type='button'
                variant='ghost'
                aria-label={`${t('Edit Channel')}: ${item.channel_name} · ${keyName}`}
                aria-haspopup='dialog'
                className='absolute inset-0 size-full cursor-pointer rounded-lg p-0 hover:bg-transparent dark:hover:bg-transparent'
                onClick={(event) => {
                  if (
                    event.defaultPrevented ||
                    event.button !== 0 ||
                    event.altKey ||
                    event.ctrlKey ||
                    event.metaKey ||
                    event.shiftKey ||
                    drag.sourceId !== null ||
                    drag.drop ||
                    window.getSelection()?.toString()
                  ) {
                    return
                  }
                  props.onOpenChannel?.(item.channel_id)
                }}
              />
            )}
            <div
              className={cn(
                'flex min-w-0 items-center gap-1.5',
                opensChannel && 'pointer-events-none'
              )}
            >
              <ChannelTypeLogo type={item.channel_type} />
              <span className='min-w-0 flex-1 text-xs wrap-anywhere'>
                {item.channel_name}
              </span>
              <span className='text-muted-foreground shrink-0 text-xs'>
                #{item.channel_id}
              </span>
            </div>
            <div
              className={cn(
                'flex min-w-0 items-center gap-1.5',
                opensChannel && 'pointer-events-none'
              )}
            >
              <span className='min-w-0 flex-1 text-sm font-medium wrap-anywhere'>
                {keyName}
              </span>
              {item.new && (
                <StatusBadge label={t('New')} variant='info' copyable={false} />
              )}
            </div>
            <div
              className={cn(
                'flex flex-wrap items-center gap-x-3 text-xs',
                opensChannel && 'pointer-events-none'
              )}
            >
              <span>{`${t('Key priority')}: ${formatNumber(keyPriority ?? 0, locale)}${keyPriority == null ? ` · ${t('Default')}` : ''}`}</span>
              <span>{`${t('Key weight')}: ${formatNumber(keyWeight ?? 1, locale)}${keyWeight == null ? ` · ${t('Default')}` : ''}`}</span>
              <span>{`${t('Model priority')}: ${modelPriority == null ? t('Default') : formatNumber(modelPriority, locale)}`}</span>
              <span>{`${t('Model weight')}: ${modelWeight == null ? t('Default') : formatNumber(modelWeight, locale)}`}</span>
              <span>{`${t('Effective priority')}: ${formatNumber(effectivePriority, locale)}`}</span>
              <span>{`${t('Effective weight')}: ${formatNumber(effectiveWeight, locale)}`}</span>
              <span className='text-muted-foreground'>{`${t('Channel priority')}: ${formatNumber(item.channel_priority, locale)}`}</span>
              <span className='text-muted-foreground'>
                {modelPriority != null || modelWeight != null
                  ? t('Model override')
                  : t('Inherited defaults')}
              </span>
            </div>
            {props.onEditRouting && (
              <Button
                type='button'
                size='xs'
                variant='outline'
                className='relative z-10 mt-1 self-start'
                aria-label={t('Edit routing for Key {{name}}', {
                  name: keyName,
                })}
                disabled={!props.enabled || drag.sourceId !== null}
                onClick={() => props.onEditRouting?.(item.entry_id)}
              >
                {t('Edit routing')}
              </Button>
            )}
            {item.channel_status !== 1 && (
              <div
                className={cn(
                  'flex flex-wrap items-center gap-1 text-xs',
                  opensChannel && 'pointer-events-none'
                )}
              >
                <StatusBadge
                  label={t('Channel disabled')}
                  variant={channelStatus.variant}
                  copyable={false}
                />
              </div>
            )}
            {item.key_status !== 1 && (
              <div
                className={cn(
                  'flex flex-wrap items-center gap-1 text-xs',
                  opensChannel && 'pointer-events-none'
                )}
              >
                <StatusBadge
                  label={keyDisabledReason}
                  variant={keyStatus.variant}
                  copyable={false}
                />
              </div>
            )}
            <div
              className={cn(
                'mt-auto flex flex-wrap items-center gap-1.5',
                opensChannel && 'pointer-events-none'
              )}
            >
              <span className='text-muted-foreground text-xs'>
                {t('Concurrency')}
              </span>
              <span
                className='font-mono text-xs tabular-nums'
                title={`${t('Scope')}: ${scope}`}
              >
                {current}/{limit}
              </span>
              {item.concurrency_pool === 'shared' && (
                <StatusBadge
                  label={t('Shared pool')}
                  variant='neutral'
                  size='sm'
                  copyable={false}
                  showDot={false}
                  title={t('Shares the channel shared pool')}
                />
              )}
              <Tooltip>
                <TooltipTrigger
                  render={
                    <span className='pointer-events-auto relative ml-auto inline-flex shrink-0' />
                  }
                >
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon-sm'
                    className={cn(
                      'text-muted-foreground cursor-grab touch-none',
                      'active:cursor-grabbing'
                    )}
                    data-key-route-drag-handle
                    disabled={!props.enabled}
                    aria-label={t('Reorder Key {{name}}', { name: keyName })}
                    onPointerDown={(event) => drag.start(event, item.entry_id)}
                    onKeyDown={(event) => drag.keyDown(event, item.entry_id)}
                  >
                    <GripVertical className='size-4' aria-hidden='true' />
                  </Button>
                </TooltipTrigger>
                <TooltipContent>
                  {t(
                    'Drag Keys to change routing order. Use arrow keys to move, Escape to cancel.'
                  )}
                </TooltipContent>
              </Tooltip>
            </div>
          </li>
        )
      })}
    </ol>
  )
}
