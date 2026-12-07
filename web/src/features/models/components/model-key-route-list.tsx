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
import { type KeyboardEvent, type MouseEvent } from 'react'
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

/**
 * Controls inside a Key card keep their own click behaviour: the drag handle,
 * status tooltips and anything else focusable.
 */
const KEY_CARD_INTERACTIVE_SELECTOR =
  'button, a, input, select, textarea, label, [role=button], [role=link], ' +
  '[role=menuitem], [role=checkbox], [role=switch], [role=combobox], ' +
  '[role=option], [contenteditable=true], [tabindex]:not([tabindex="-1"])'

export function ModelKeyRouteList(props: {
  model: string
  order: ModelKeyRouteOrder
  enabled: boolean
  save: (entryIds: string[], revision: string) => Promise<boolean>
  onDraggingChange: (dragging: boolean) => void
  /** Set when the channel editor is open for a Key card, either mode. */
  onOpenChannel?: (channelId: number) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const drag = useModelKeyRouteDrag({
    items: props.order.items,
    revision: props.order.revision,
    enabled: props.enabled,
    save: props.save,
    onDraggingChange: props.onDraggingChange,
  })
  if (!props.order.items.length) {
    return <EmptyState title={t('No Keys available')} className='min-h-24' />
  }

  // Dragging stays independent of the click: the drag handle is an interactive
  // control, the gesture captures the pointer on the list, and both states are
  // checked here, so releasing a drag never opens the editor.
  const openChannel = (event: MouseEvent<HTMLElement>, channelId: number) => {
    if (!props.onOpenChannel || drag.sourceId !== null || drag.drop) return
    if (window.getSelection()?.toString()) return
    const target = event.target as HTMLElement
    const interactive = target.closest(KEY_CARD_INTERACTIVE_SELECTOR)
    // The card root is itself the button; only controls inside it keep their
    // own click behaviour.
    if (interactive && interactive !== event.currentTarget) return
    props.onOpenChannel(channelId)
  }
  const openChannelWithKey = (
    event: KeyboardEvent<HTMLElement>,
    channelId: number
  ) => {
    if (!props.onOpenChannel || drag.sourceId !== null || drag.drop) return
    if (event.key !== 'Enter') return
    // A key pressed inside a nested control belongs to that control.
    if (event.target !== event.currentTarget) return
    event.preventDefault()
    props.onOpenChannel(channelId)
  }

  return (
    <ol
      ref={drag.root}
      {...drag.rootEvents}
      aria-label={t('Keys for {{model}}', { model: props.model })}
      className='flex flex-wrap gap-2'
    >
      {props.order.items.map((item) => {
        const channelStatus = getChannelStatusBadge(item.channel_status)
        const keyStatus = getMultiKeyStatusBadge(item.key_status)
        const keyName =
          item.key_name ||
          t('Key #{{index}}', {
            index: formatNumber(item.key_index + 1, locale),
          })
        const current =
          item.concurrency_current === null
            ? '-'
            : formatNumber(item.concurrency_current, locale)
        const limit =
          !item.concurrency_limit || item.concurrency_limit <= 0
            ? '∞'
            : formatNumber(item.concurrency_limit, locale)
        let scope = t('Unavailable')
        if (item.concurrency_scope === 'cluster') scope = t('Cluster')
        else if (item.concurrency_scope === 'instance') scope = t('Instance')
        const targeted = drag.drop?.targetId === item.entry_id
        const opensChannel = Boolean(props.onOpenChannel)

        return (
          <li
            key={item.entry_id}
            data-route-entry-id={item.entry_id}
            role={opensChannel ? 'button' : undefined}
            tabIndex={opensChannel ? 0 : undefined}
            aria-keyshortcuts={opensChannel ? 'Enter' : undefined}
            onKeyDown={(event) => openChannelWithKey(event, item.channel_id)}
            onClick={(event) => openChannel(event, item.channel_id)}
            className={cn(
              'bg-background relative flex w-full min-w-0 flex-col gap-1.5',
              'rounded-lg border p-2 sm:w-52',
              opensChannel &&
                'hover:border-ring focus-visible:ring-ring cursor-pointer ' +
                  'focus-visible:ring-2 focus-visible:outline-none',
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
            <div className='flex min-w-0 items-center gap-1.5'>
              <ChannelTypeLogo type={item.channel_type} />
              <span className='min-w-0 flex-1 text-xs wrap-anywhere'>
                {item.channel_name}
              </span>
              <span className='text-muted-foreground shrink-0 text-xs'>
                #{item.channel_id}
              </span>
            </div>
            <div className='flex min-w-0 items-center gap-1.5'>
              <span className='min-w-0 flex-1 text-sm font-medium wrap-anywhere'>
                {keyName}
              </span>
              {item.new && (
                <StatusBadge label={t('New')} variant='info' copyable={false} />
              )}
            </div>
            {item.channel_status !== 1 && (
              <div className='flex flex-wrap items-center gap-1 text-xs'>
                <span className='text-muted-foreground'>{t('Channel')}</span>
                <StatusBadge
                  label={t(channelStatus.label)}
                  variant={channelStatus.variant}
                  copyable={false}
                />
              </div>
            )}
            {item.key_status !== 1 && (
              <div className='flex flex-wrap items-center gap-1 text-xs'>
                <span className='text-muted-foreground'>{t('Key')}</span>
                <StatusBadge
                  label={t(keyStatus.label)}
                  variant={keyStatus.variant}
                  copyable={false}
                />
              </div>
            )}
            <div className='mt-auto flex flex-wrap items-center gap-1.5'>
              <span className='text-muted-foreground text-xs'>
                {t('Concurrency')}
              </span>
              <span
                className='font-mono text-xs tabular-nums'
                title={`${t('Scope')}: ${scope}`}
              >
                {current}/{limit}
              </span>
              <Tooltip>
                <TooltipTrigger
                  render={<span className='ml-auto inline-flex shrink-0' />}
                >
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon-sm'
                    className={cn(
                      'text-muted-foreground cursor-grab touch-none',
                      'active:cursor-grabbing'
                    )}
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
