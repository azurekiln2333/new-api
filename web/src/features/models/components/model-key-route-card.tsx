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
import { ChevronDown } from 'lucide-react'
import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getLobeIcon } from '@/lib/lobe-icon'
import { resolveModelProvider } from '@/lib/model-provider'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { useModelKeyRouteOrder } from '../hooks/use-model-key-route-order'
import type { ModelChannelPriorityQueryIdentity } from '../types'
import { ModelKeyRouteList } from './model-key-route-list'

export function ModelKeyRouteCard(props: {
  model: string
  group: string
  identity: ModelChannelPriorityQueryIdentity
  sessionId?: string
  available: boolean
  refreshInterval: number
  onPollingChange: (model: string, active: boolean) => void
  /** Opens the channel editor for a Key's channel, when permitted. */
  onOpenChannel?: (channelId: number) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const headingId = useId()
  const article = useRef<HTMLElement>(null)
  const [visible, setVisible] = useState(
    () => typeof IntersectionObserver === 'undefined'
  )
  const [expanded, setExpanded] = useState(false)
  const [resetRevision, setResetRevision] = useState<string | null>(null)
  const order = useModelKeyRouteOrder({ ...props, expanded, visible })
  useEffect(() => {
    const target = article.current
    if (!target || typeof IntersectionObserver === 'undefined') return
    const observer = new IntersectionObserver(([entry]) => {
      if (entry) setVisible(entry.isIntersecting)
    })
    observer.observe(target)
    return () => observer.disconnect()
  }, [])
  const polling =
    expanded && visible && props.available && props.identity.canRead
  const onPollingChange = props.onPollingChange
  useEffect(() => {
    onPollingChange(props.model, polling)
    return () => onPollingChange(props.model, false)
  }, [props.model, polling, onPollingChange])
  const snapshot = order.snapshot
  const provider = resolveModelProvider(props.model)
  const canEdit =
    props.available &&
    props.identity.canWrite &&
    !!snapshot &&
    !order.saving &&
    resetRevision === null
  let source = t('Loading...')
  if (order.query.isError) {
    source = t('Failed to load Key routing')
  } else if (snapshot) {
    source = snapshot.custom ? t('Custom order') : t('Channel priority')
  }
  // Retain the snapshot for Reset, but do not present it as a live collapsed read.
  let keySummary = t('Expand to load routing order')
  if (expanded) {
    keySummary = snapshot
      ? `${t('Keys')}: ${formatNumber(snapshot.items.length, locale)}`
      : source
  }
  let body: ReactNode = <LoadingState className='min-h-24' />
  if (order.query.isError) {
    body = (
      <ErrorState
        className='min-h-24'
        description={getServerErrorMessage(
          order.query.error,
          t('Failed to load Key routing')
        )}
        onRetry={() => void order.query.refetch()}
      />
    )
  } else if (snapshot) {
    body = (
      <>
        <p className='text-muted-foreground mb-3 text-xs'>
          {props.identity.canWrite
            ? t(
                'Drag Keys to change routing order. Use arrow keys to move, Escape to cancel.'
              )
            : t('You do not have permission to edit channels')}
        </p>
        <ModelKeyRouteList
          model={props.model}
          order={snapshot}
          enabled={canEdit}
          save={order.save}
          onDraggingChange={order.setDragging}
          onOpenChannel={props.onOpenChannel}
        />
        {order.saving && (
          <p className='text-muted-foreground mt-2 text-xs' role='status'>
            {t('Saving...')}
          </p>
        )}
      </>
    )
  }

  return (
    <>
      <Collapsible
        open={expanded}
        onOpenChange={setExpanded}
        render={<article ref={article} aria-labelledby={headingId} />}
        className='bg-card w-full min-w-0 shrink-0 rounded-xl border'
      >
        <div className='flex min-w-0 items-center'>
          <h2 aria-labelledby={headingId} className='min-w-0 flex-1'>
            <CollapsibleTrigger
              render={
                <Button
                  type='button'
                  variant='ghost'
                  className='h-auto w-full min-w-0 cursor-pointer flex-wrap justify-start gap-3 rounded-xl p-4 text-left text-base font-normal whitespace-normal select-text'
                />
              }
              aria-label={
                expanded
                  ? t('Collapse Keys for {{model}}', { model: props.model })
                  : t('Expand Keys for {{model}}', { model: props.model })
              }
              aria-expanded={expanded}
            >
              <span
                aria-hidden='true'
                title={provider?.label ?? provider?.name}
                className='bg-muted/40 flex size-9 shrink-0 items-center justify-center rounded-lg'
              >
                {getLobeIcon(provider?.icon ?? props.model, 28)}
              </span>
              <span
                id={headingId}
                className='min-w-0 flex-1 font-medium wrap-anywhere'
              >
                {props.model}
              </span>
              <span className='text-muted-foreground text-xs'>
                {keySummary}
              </span>
              {expanded && snapshot && (
                <StatusBadge
                  label={source}
                  variant={snapshot.custom ? 'info' : 'neutral'}
                  copyable={false}
                />
              )}
              <ChevronDown
                aria-hidden='true'
                className={cn(
                  'size-4 transition-transform',
                  expanded && 'rotate-180'
                )}
              />
            </CollapsibleTrigger>
          </h2>
          {snapshot?.custom && (
            <Button
              type='button'
              size='sm'
              variant='outline'
              className='mr-4'
              disabled={!canEdit || order.dragging}
              onClick={() => setResetRevision(snapshot.revision)}
            >
              {t('Reset')}
            </Button>
          )}
        </div>
        <CollapsibleContent>
          {expanded && <div className='min-w-0 border-t p-4'>{body}</div>}
        </CollapsibleContent>
      </Collapsible>
      <ConfirmDialog
        open={resetRevision !== null}
        onOpenChange={(open) => {
          if (!open && !order.saving) setResetRevision(null)
        }}
        title={t('Reset Key routing?')}
        desc={t(
          'Reset Key routing for this model and group? The inherited order will apply.'
        )}
        confirmText={t('Reset')}
        disabled={!props.available || !props.identity.canWrite || !snapshot}
        isLoading={order.saving}
        handleConfirm={() => {
          if (resetRevision === null) return
          void order.reset(resetRevision).then(() => setResetRevision(null))
        }}
      />
    </>
  )
}
