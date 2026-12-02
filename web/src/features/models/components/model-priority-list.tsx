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
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { ScrollArea } from '@/components/ui/scroll-area'
import { ChannelPriorityContext } from '@/features/channels/components/channel-priority-context'
import {
  ChannelPriorityHandle,
  ChannelPriorityStatus,
} from '@/features/channels/components/channel-priority-controls'
import { ChannelPriorityDropHint } from '@/features/channels/components/channel-priority-drop-hint'
import { ChannelTypeLogo } from '@/features/channels/components/channel-type-badge'
import { useChannelPriorityDrag } from '@/features/channels/hooks/use-channel-priority-drag'
import {
  getChannelStatusBadge,
  getChannelTypeLabel,
} from '@/features/channels/lib/channel-utils'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { useModelPriorityOrder } from '../hooks/use-model-priority-order'
import type { ModelChannelPriorityQueryIdentity } from '../types'

export function ModelPriorityList(props: {
  model: string
  group: string
  identity: ModelChannelPriorityQueryIdentity
  hasOverrides: boolean
  available: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const order = useModelPriorityOrder(props)
  const [resetRevision, setResetRevision] = useState<string | null>(null)
  const scope = JSON.stringify([
    props.identity,
    props.model,
    props.group,
    order.snapshot?.revision,
  ])
  const drag = useChannelPriorityDrag({
    items: order.channels,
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
  let reason: 'permission' | 'busy' | null = null
  if (!props.identity.canWrite) reason = 'permission'
  else if (order.saving || !order.snapshot || resetRevision !== null) {
    reason = 'busy'
  }
  const controls = useMemo(
    () => ({ reason, start: drag.start, keyDown: drag.keyDown }),
    [reason, drag.start, drag.keyDown]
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

  return (
    <ChannelPriorityContext.Provider value={controls}>
      <div className='flex min-h-0 flex-1 flex-col gap-3'>
        <div className='flex shrink-0 flex-wrap items-center justify-between gap-2'>
          <p className='text-muted-foreground min-w-0 text-sm'>
            {props.identity.canWrite
              ? t(
                  'Drag to change priority. Use arrow keys to move, Escape to cancel.'
                )
              : t('You do not have permission to edit channels')}
          </p>
          <div className='flex shrink-0 flex-wrap gap-2'>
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
          channels={order.channels}
        />
        <div
          ref={drag.root}
          role='region'
          aria-label={t('Model priority')}
          {...drag.rootEvents}
          className='relative min-h-0 flex-1 data-[priority-dragging=true]:select-none data-[priority-dragging=true]:[&_[data-sortable-id]]:pointer-events-none'
        >
          <ScrollArea className='h-full min-h-0'>
            {order.items.length ? (
              <ol aria-label={t('Channels')} className='flex flex-col gap-2 p-1'>
                {order.items.map((item) => {
                  const status = getChannelStatusBadge(item.status)
                  let source = t('Channel priority')
                  if (item.source === 'group') source = t('Model + group')
                  else if (item.source === 'all_groups') {
                    source = t('Model + all groups')
                  }
                  return (
                    <li
                      key={item.id}
                      data-sortable-id={`channel:${item.id}`}
                      className='bg-card flex min-w-0 flex-wrap items-center gap-3 rounded-lg border p-3'
                    >
                      <ChannelPriorityHandle id={item.id} />
                      <div className='flex min-w-0 flex-1 flex-col gap-2'>
                        <div className='flex min-w-0 flex-wrap items-center gap-2'>
                          <ChannelTypeLogo type={item.type} />
                          <span className='min-w-0 font-medium wrap-anywhere'>
                            {item.name}
                          </span>
                          <StatusBadge
                            label={t(status.label)}
                            variant={status.variant}
                            copyable={false}
                          />
                        </div>
                        <div className='text-muted-foreground flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-xs'>
                          <span>{t(getChannelTypeLabel(item.type))}</span>
                          <span>
                            {t('ID')}: {formatNumber(item.id, locale)}
                          </span>
                          <StatusBadge
                            label={source}
                            variant={
                              item.source === 'channel' ? 'neutral' : 'info'
                            }
                            copyable={false}
                          />
                        </div>
                      </div>
                      <dl className='flex flex-wrap gap-x-5 gap-y-2 text-sm'>
                        <div className='flex flex-col gap-1'>
                          <dt className='text-muted-foreground'>
                            {t('Priority')}
                          </dt>
                          <dd data-column-id='priority' className='font-mono'>
                            <span data-slot='numeric-spinner-value'>
                              {formatNumber(item.effective_priority, locale)}
                            </span>
                          </dd>
                        </div>
                        <div className='flex flex-col gap-1'>
                          <dt className='text-muted-foreground'>
                            {t('Weight')}
                          </dt>
                          <dd className='font-mono'>
                            {formatNumber(item.weight, locale)}
                          </dd>
                        </div>
                      </dl>
                    </li>
                  )
                })}
              </ol>
            ) : (
              <EmptyState title={t('No channels found')} />
            )}
          </ScrollArea>
        </div>
        <ChannelPriorityStatus
          order={order}
          savedMessage={t('Model priorities saved')}
          undoDisabled={resetRevision !== null}
        />
      </div>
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
        disabled={!props.identity.canWrite}
        isLoading={order.saving}
        handleConfirm={() => {
          if (resetRevision === null) return
          void order.reset(resetRevision, () => setResetRevision(null))
        }}
      />
    </ChannelPriorityContext.Provider>
  )
}
