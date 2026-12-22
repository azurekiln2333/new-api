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
import { ArrowDown } from 'lucide-react'
import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { ScrollArea } from '@/components/ui/scroll-area'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import {
  ChannelConcurrencyCell,
  ChannelConcurrencyContext,
} from '@/features/channels/components/channel-concurrency-context'
import { ChannelPriorityContext } from '@/features/channels/components/channel-priority-context'
import {
  ChannelPriorityHandle,
  ChannelPriorityStatus,
} from '@/features/channels/components/channel-priority-controls'
import { ChannelPriorityDropHint } from '@/features/channels/components/channel-priority-drop-hint'
import { ChannelTypeLogo } from '@/features/channels/components/channel-type-badge'
import { useChannelConcurrency } from '@/features/channels/hooks/use-channel-concurrency'
import type { PriorityChange } from '@/features/channels/lib/channel-priority-order'
import { useChannelPriorityDrag } from '@/features/channels/hooks/use-channel-priority-drag'
import {
  getChannelStatusBadge,
  getChannelTypeLabel,
} from '@/features/channels/lib/channel-utils'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { useModelRoutingPriority } from '../hooks/use-model-routing-priority'
import { planChannelPriorityRenumber } from '../lib/channel-priority-renumber'
import type {
  ModelChannelPriorityItem,
  ModelChannelPriorityQueryIdentity,
} from '../types'

export function ModelRoutingPriorityList(props: {
  model: string
  group: string
  identity: ModelChannelPriorityQueryIdentity
  sessionId?: string
  hasOverrides: boolean
  available: boolean
  active: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const order = useModelRoutingPriority(props)
  const [resetRevision, setResetRevision] = useState<string | null>(null)
  const keyboardFocusId = useRef<number | null>(null)
  const keyboardSaveStarted = useRef(false)
  const dragItems = useMemo(
    () => order.items.filter((item) => item.status === 1),
    [order.items]
  )
  const disabledItems = useMemo(
    () => order.items.filter((item) => item.status !== 1),
    [order.items]
  )
  const channelIds = useMemo(
    () => (props.available ? order.items.map((item) => item.id) : []),
    [order.items, props.available]
  )
  const concurrency = useChannelConcurrency(channelIds, props.active)
  const concurrencyContext = useMemo(
    () => ({
      entriesById: concurrency.entriesById,
      isPending: concurrency.isPending,
      stale: concurrency.stale,
      refreshFailed: concurrency.refreshFailed,
    }),
    [
      concurrency.entriesById,
      concurrency.isPending,
      concurrency.refreshFailed,
      concurrency.stale,
    ]
  )
  const scope = JSON.stringify([
    props.identity,
    props.model,
    props.group,
    order.snapshot?.revision,
  ])
  const drag = useChannelPriorityDrag({
    items: dragItems,
    desc: true,
    tieOrder: 'asc',
    enabled:
      props.available &&
      props.identity.canWrite &&
      !!order.snapshot &&
      !order.saving &&
      resetRevision === null,
    scope,
    begin: order.begin,
    select: order.select,
    commit: order.commit,
    cancel: order.cancel,
    previewStore: order.previewStore,
  })
  const keyboardKeyDown = useCallback(
    (event: KeyboardEvent<HTMLButtonElement>, id: number) => {
      const index = dragItems.findIndex((item) => item.id === id)
      const movingUp = event.key === 'ArrowLeft' || event.key === 'ArrowUp'
      const movingDown = event.key === 'ArrowRight' || event.key === 'ArrowDown'
      if (
        (movingUp && index > 0) ||
        (movingDown && index >= 0 && index < dragItems.length - 1)
      ) {
        keyboardFocusId.current = id
      }
      drag.keyDown(event, id)
    },
    [drag, dragItems]
  )
  useEffect(() => {
    if (order.saving) {
      if (keyboardFocusId.current !== null) keyboardSaveStarted.current = true
      return
    }
    if (!keyboardSaveStarted.current || keyboardFocusId.current === null) return
    const handle = drag.root.current?.querySelector<HTMLButtonElement>(
      `[data-sortable-id="channel:${keyboardFocusId.current}"] button`
    )
    handle?.focus({ preventScroll: true })
    keyboardFocusId.current = null
    keyboardSaveStarted.current = false
  }, [drag.root, dragItems, order.saving])
  let reason: 'permission' | 'busy' | null = null
  if (!props.identity.canWrite) reason = 'permission'
  else if (order.saving || !order.snapshot || resetRevision !== null) {
    reason = 'busy'
  }
  const controls = useMemo(
    () => ({ reason, start: drag.start, keyDown: keyboardKeyDown }),
    [reason, drag.start, keyboardKeyDown]
  )
  const hasOverrides =
    props.hasOverrides ||
    order.items.some((item) =>
      props.group === ''
        ? item.all_groups_priority !== null
        : item.group_priority !== null
    )

  if (!props.available) return null
  if (order.query.isError) {
    return (
      <ErrorState
        description={getServerErrorMessage(
          order.query.error,
          t('Failed to load model priorities')
        )}
        onRetry={() => void order.query.refetch()}
      />
    )
  }
  if (!order.snapshot) return <LoadingState />

  const hasOutOfOrderPriorities = dragItems.some(
    (item, index) =>
      index > 0 &&
      item.effective_priority > (dragItems[index - 1]?.effective_priority ?? 0)
  )
  const tiers = hasOutOfOrderPriorities ? [] : groupPriorityTiers(dragItems)
  const tierByItemId = new Map(
    tiers.flatMap((tier, index) =>
      tier.items.map((item) => [item.id, { tier, index }] as const)
    )
  )
  const hasDisabled = disabledItems.length > 0
  const canRenumber =
    props.identity.canWrite &&
    !order.saving &&
    !order.active &&
    !order.query.isFetching &&
    resetRevision === null &&
    order.snapshot.items.length > 0

    function handleRenumber() {
    if (!canRenumber || !order.snapshot) return
    const plan = planChannelPriorityRenumber(
      order.snapshot.items,
      props.group
    )
    if (plan.length === 0) return
    // `restore` is the server's nullable-state write: previous is the stored
    // override and priority is the new one, so undo sends the two swapped and
    // an override this renumber introduced is deleted again, not frozen.
    const undo: PriorityChange[] = plan.map((change) => ({
      id: change.id,
      previous: change.priority,
      priority: change.previous,
    }))
    void order.renumber(order.snapshot.revision, plan).then((saved) => {
      if (!saved) return
      toast.success(t('Channel priorities renumbered'), {
        action: {
          label: t('Undo'),
          onClick: () => {
            void order.renumber(saved.revision, undo).then((reverted) => {
              if (reverted) {
                toast.success(t('Channel priority renumber undone'))
              }
            })
          },
        },
      })
    })
  }

  return (
    <ChannelPriorityContext.Provider value={controls}>
      <ChannelConcurrencyContext.Provider value={concurrencyContext}>
        <div className='flex min-h-0 flex-1 flex-col gap-3'>
          <div className='flex shrink-0 flex-wrap items-center justify-between gap-2'>
            <div className='text-muted-foreground min-w-0 space-y-1 text-sm'>
              <p>
                {props.identity.canWrite
                  ? t(
                      'Drag to change priority. Use arrow keys to move, Escape to cancel.'
                    )
                  : t('You do not have permission to edit channels')}
              </p>
              <p>
                {t(
                  'Equal-priority channels are weighted peers, not a serial order'
                )}
              </p>
              {hasDisabled ? (
                <p>{t('Disabled channels are not dispatchable')}</p>
              ) : null}
            </div>
            <div className='flex shrink-0 flex-wrap gap-2'>
              <Tooltip>
                <TooltipTrigger
                  render={
                    <Button
                      type='button'
                      size='sm'
                      variant='outline'
                      aria-label={t('Renumber channel priorities')}
                      disabled={!canRenumber}
                      onClick={handleRenumber}
                    >
                      {t('Renumber priorities')}
                    </Button>
                  }
                />
                <TooltipContent>
                  {t(
                    'Renumbers by the current order; the higher number is used first'
                  )}
                </TooltipContent>
              </Tooltip>
              <Button
                type='button'
                size='sm'
                variant='outline'
                disabled={
                  order.saving || order.active || order.query.isFetching
                }
                onClick={() => void order.query.refetch()}
              >
                {t('Refresh')}
              </Button>
              <Button
                type='button'
                size='sm'
                variant='outline'
                disabled={
                  !props.identity.canWrite ||
                  order.saving ||
                  order.active ||
                  !hasOverrides
                }
                onClick={() =>
                  setResetRevision(order.snapshot?.revision ?? null)
                }
              >
                {t('Reset this scope')}
              </Button>
            </div>
          </div>
          <ChannelPriorityDropHint
            container={drag.feedbackContainer}
            order={order}
            channels={dragItems}
          />
          <div
            ref={drag.root}
            role='region'
            aria-label={t('Model priority')}
            {...drag.rootEvents}
            className='relative min-h-0 flex-1 data-[priority-dragging=true]:select-none data-[priority-dragging=true]:[&_[data-sortable-id]]:pointer-events-none'
          >
            <ScrollArea className='h-full min-h-0'>
              {dragItems.length ? (
                <div className='flex flex-col gap-2 p-1'>
                  {dragItems.map((item) => {
                    const tierEntry = tierByItemId.get(item.id)
                    const startsTier = tierEntry?.tier.items[0]?.id === item.id
                    return (
                      <Fragment key={item.id}>
                        {[
                          startsTier && tierEntry ? (
                            <div key='tier' className='flex flex-col gap-2'>
                              {tierEntry.index > 0 ? (
                                <div
                                  className='text-muted-foreground flex justify-center py-0.5'
                                  aria-hidden='true'
                                >
                                  <ArrowDown className='size-4' />
                                </div>
                              ) : null}
                              <div className='text-muted-foreground flex items-center gap-2 px-1 text-xs'>
                                <span className='font-medium'>
                                  {t('Priority')}{' '}
                                  <span className='font-mono'>
                                    {formatNumber(
                                      tierEntry.tier.priority,
                                      locale
                                    )}
                                  </span>
                                </span>
                                {tierEntry.tier.items.length > 1 ? (
                                  <span>{t('Weighted peers')}</span>
                                ) : null}
                              </div>
                            </div>
                          ) : null,
                          <ModelPriorityChannelCard
                            key='card'
                            item={item}
                            locale={locale}
                            draggable
                          />,
                        ]}
                      </Fragment>
                    )
                  })}
                </div>
              ) : (
                <EmptyState title={t('No channels found')} />
              )}
              {disabledItems.length ? (
                <div className='mt-3 flex flex-col gap-2 border-t pt-3'>
                  <p className='text-muted-foreground px-1 pt-2 text-xs font-medium'>
                    {t('Disabled')}
                  </p>
                  {disabledItems.map((item) => (
                    <ModelPriorityChannelCard
                      key={item.id}
                      item={item}
                      locale={locale}
                      draggable={false}
                    />
                  ))}
                </div>
              ) : null}
            </ScrollArea>
          </div>
          <ChannelPriorityStatus
            order={order}
            savedMessage={t('Model priorities saved')}
            undoDisabled={resetRevision !== null}
          />
        </div>
      </ChannelConcurrencyContext.Provider>
      <ConfirmDialog
        open={resetRevision !== null}
        onOpenChange={(open) => {
          if (!open && !order.saving) setResetRevision(null)
        }}
        title={t('Reset model priority?')}
        desc={t(
          'Remove overrides for this model and scope? Inherited priorities will apply.'
        )}
        confirmText={t('Reset this scope')}
        disabled={
          !props.available || !props.identity.canWrite || !order.snapshot
        }
        isLoading={order.saving}
        handleConfirm={() => {
          if (resetRevision === null) return
          void order.reset(resetRevision, () => setResetRevision(null))
        }}
      />
    </ChannelPriorityContext.Provider>
  )
}

function groupPriorityTiers(items: ModelChannelPriorityItem[]) {
  const tiers: Array<{ priority: number; items: ModelChannelPriorityItem[] }> =
    []
  for (const item of items) {
    const priority = item.effective_priority
    const current = tiers.at(-1)
    if (current?.priority === priority) {
      current.items.push(item)
    } else {
      tiers.push({ priority, items: [item] })
    }
  }
  return tiers
}

function ModelPriorityChannelCard(props: {
  item: ModelChannelPriorityItem
  locale: string | undefined
  draggable: boolean
}) {
  const { t } = useTranslation()
  const status = getChannelStatusBadge(props.item.status)
  const disabled = props.item.status !== 1
  let source = t('Channel priority')
  if (props.item.source === 'group') source = t('Model + group')
  else if (props.item.source === 'all_groups') {
    source = t('Model + all groups')
  }

  return (
    <div
      data-sortable-id={
        props.draggable ? `channel:${props.item.id}` : undefined
      }
      data-dispatchable={!disabled}
      aria-disabled={disabled}
      className={`bg-card flex min-w-0 flex-wrap items-center gap-3 rounded-lg border p-3 ${disabled ? 'opacity-60' : ''}`}
    >
      {props.draggable ? (
        <ChannelPriorityHandle id={props.item.id} />
      ) : (
        <span className='size-8 shrink-0' aria-hidden='true' />
      )}
      <div className='flex min-w-0 flex-1 flex-col gap-2'>
        <div className='flex min-w-0 flex-wrap items-center gap-2'>
          <ChannelTypeLogo type={props.item.type} />
          <span
            data-column-id='name'
            className='min-w-0 font-medium wrap-anywhere'
          >
            {props.item.name}
          </span>
          <StatusBadge
            label={t(status.label)}
            variant={status.variant}
            copyable={false}
          />
        </div>
        <div className='text-muted-foreground flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-xs'>
          <span>{t(getChannelTypeLabel(props.item.type))}</span>
          <span>
            {t('ID')}: {formatNumber(props.item.id, props.locale)}
          </span>
          <StatusBadge
            label={source}
            variant={props.item.source === 'channel' ? 'neutral' : 'info'}
            copyable={false}
          />
        </div>
      </div>
      <dl className='flex flex-wrap gap-x-5 gap-y-2 text-sm'>
        <div className='flex min-w-24 flex-col gap-1'>
          <dt className='text-muted-foreground'>{t('Concurrency')}</dt>
          <dd>
            <ChannelConcurrencyCell channelId={props.item.id} />
          </dd>
        </div>
        <div className='flex flex-col gap-1'>
          <dt className='text-muted-foreground'>{t('Priority')}</dt>
          <dd data-column-id='priority' className='font-mono'>
            <span data-slot='numeric-spinner-value'>
              {formatNumber(props.item.effective_priority, props.locale)}
            </span>
          </dd>
        </div>
        <div className='flex flex-col gap-1'>
          <dt className='text-muted-foreground'>{t('Weight')}</dt>
          <dd className='font-mono'>
            {formatNumber(props.item.weight, props.locale)}
          </dd>
        </div>
      </dl>
    </div>
  )
}
