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
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { KeyRoutingPolicyEditor } from '@/features/channels/components/dialogs/key-routing-policy-editor'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getLobeIcon } from '@/lib/lobe-icon'
import { resolveModelProvider } from '@/lib/model-provider'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import type { ModelConcurrencyReading } from '../hooks/use-model-concurrency'
import { useModelKeyRouteGlobalApply } from '../hooks/use-model-key-route-global-apply'
import { useModelKeyRouteOrder } from '../hooks/use-model-key-route-order'
import { planKeyRouteRenumber } from '../lib/key-route-priority'
import type {
  ModelChannelPriorityQueryIdentity,
  ModelKeyRoutePriorityChange,
} from '../types'
import { ModelConcurrencySummary } from './model-concurrency-summary'
import { ModelKeyRouteList } from './model-key-route-list'
import { ModelRoutingPriorityList } from './model-routing-priority-list'

export function ModelKeyRouteCard(props: {
  model: string
  group: string
  groups: string[]
  overrideScopes: string[]
  identity: ModelChannelPriorityQueryIdentity
  sessionId?: string
  available: boolean
  showDisabledKeys: boolean
  refreshInterval: number
  onPollingChange: (model: string, active: boolean) => void
  onCapacityVisibility: (model: string, group: string, active: boolean) => void
  capacityReading?: ModelConcurrencyReading
  capacityPending: boolean
  /** Opens the channel editor for a Key's channel, when permitted. */
  onOpenChannel?: (channelId: number) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const headingId = useId()
  const priorityScopeId = useId()
  const article = useRef<HTMLElement>(null)
  const [visible, setVisible] = useState(
    () => typeof IntersectionObserver === 'undefined'
  )
  const [expanded, setExpanded] = useState(false)
  const [selectedPriorityScope, setSelectedPriorityScope] = useState(
    props.group
  )
  const [resetRevision, setResetRevision] = useState<string | null>(null)
  const [routingEntryId, setRoutingEntryId] = useState<string | null>(null)
  const priorityScopes = [
    ...new Set(['', ...props.groups, ...props.overrideScopes]),
  ]
    .filter((value) => value !== 'auto')
    .sort((left, right) => {
      if (left === '') return -1
      if (right === '') return 1
      return left.localeCompare(right)
    })
  const priorityScope = priorityScopes.includes(selectedPriorityScope)
    ? selectedPriorityScope
    : props.group
  const hasPriorityOverrides = props.overrideScopes.some(
    (scope) => scope !== 'auto'
  )
  const priorityScopeOptions = priorityScopes.map((value) => ({
    value,
    label: value === '' ? t('All Groups') : value,
  }))
  const order = useModelKeyRouteOrder({
    ...props,
    expanded,
    visible,
    editing: routingEntryId !== null,
  })
  useEffect(() => {
    const target = article.current
    if (!target || typeof IntersectionObserver === 'undefined') return
    const observer = new IntersectionObserver(([entry]) => {
      if (entry) setVisible(entry.isIntersecting)
    })
    observer.observe(target)
    return () => observer.disconnect()
  }, [])
  const onCapacityVisibility = props.onCapacityVisibility
  const capacityVisible = visible && props.available && props.identity.canRead
  useEffect(() => {
    onCapacityVisibility(props.model, props.group, capacityVisible)
    return () => onCapacityVisibility(props.model, props.group, false)
  }, [props.model, props.group, capacityVisible, onCapacityVisibility])
  const polling =
    expanded && visible && props.available && props.identity.canRead
  const onPollingChange = props.onPollingChange
  useEffect(() => {
    onPollingChange(props.model, polling)
    return () => onPollingChange(props.model, false)
  }, [props.model, polling, onPollingChange])
  const snapshot = order.snapshot
  const provider = resolveModelProvider(props.model)
  const globalApply = useModelKeyRouteGlobalApply({
    model: props.model,
    group: props.group,
    snapshot,
    available: props.available && props.identity.canWrite,
    applyGlobal: order.applyGlobal,
  })
  const canEdit =
    props.available &&
    props.identity.canWrite &&
    !!snapshot &&
    !order.saving &&
    resetRevision === null
  const canRenumber =
    canEdit &&
    !order.dragging &&
    !globalApply.open &&
    !!snapshot &&
    snapshot.items.length > 0

  function handleRenumber() {
    if (!snapshot || !canRenumber) return
    const changes = planKeyRouteRenumber(snapshot.items)
    if (changes.length === 0) return
    const undoChanges: ModelKeyRoutePriorityChange[] = changes.map(
      (change) => ({
        entry_id: change.entryId,
        priority: change.previous,
      })
    )
    void order
      .renumber(
        snapshot.items.map((item) => item.entry_id),
        snapshot.revision,
        changes.map((change) => ({
          entry_id: change.entryId,
          priority: change.priority,
        }))
      )
      .then((saved) => {
        if (!saved) return
        toast.success(t('Key priorities renumbered'), {
          action: {
            label: t('Undo'),
            onClick: () => {
              void order
                .renumber(
                  saved.items.map((item) => item.entry_id),
                  saved.revision,
                  undoChanges
                )
                .then((reverted) => {
                  if (reverted) {
                    toast.success(t('Key priority renumber undone'))
                  }
                })
            },
          },
        })
      })
  }

  const routingEntry = snapshot?.items.find(
    (item) => item.entry_id === routingEntryId
  )
  useEffect(() => {
    if (!props.available || !props.identity.canWrite || !snapshot) {
      setRoutingEntryId(null)
    }
  }, [props.available, props.identity.canWrite, snapshot])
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
          showDisabledKeys={props.showDisabledKeys}
          enabled={canEdit}
          save={order.save}
          setPriorityBatch={order.settingsBatch}
          onDraggingChange={order.setDragging}
          onOpenChannel={props.onOpenChannel}
          onEditRouting={
            canEdit ? (entryId) => setRoutingEntryId(entryId) : undefined
          }
        />
        {routingEntryId !== null && snapshot && (
          <Dialog
            open
            onOpenChange={(open) => {
              if (!open && !order.saving) setRoutingEntryId(null)
            }}
            onOpenChangeComplete={(open) => {
              if (!open) setRoutingEntryId(null)
            }}
            title={t('Edit Model Key routing')}
            description={`${t('Model')}: ${props.model} · ${t('Group')}: ${props.group || t('All Groups')}`}
          >
            {routingEntry && (
              <KeyRoutingPolicyEditor
                key={`${props.model}:${props.group}:${routingEntry.entry_id}`}
                priority={routingEntry.priority_override ?? null}
                weight={routingEntry.weight_override ?? null}
                priorityLabel={t('Key priority')}
                weightLabel={t('Key weight')}
                description={t(
                  "Blank inherits this Key's within-channel defaults; 0 remains an explicit override."
                )}
                isSaving={order.saving}
                onCancel={() => setRoutingEntryId(null)}
                onSave={(priority, weight) => {
                  void order
                    .settings(
                      routingEntry.entry_id,
                      snapshot.revision,
                      priority,
                      weight
                    )
                    .then((saved) => {
                      if (saved) setRoutingEntryId(null)
                    })
                }}
              />
            )}
          </Dialog>
        )}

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
        <div className='flex min-w-0 flex-wrap items-center'>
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
              {hasPriorityOverrides && (
                <StatusBadge
                  label={t('Model priority override')}
                  variant='info'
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
          <ModelConcurrencySummary
            model={props.model}
            reading={props.capacityReading}
            pending={props.capacityPending}
          />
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
          {expanded && snapshot && snapshot.items.length > 0 && (
            <div className='flex min-w-0 flex-wrap justify-end gap-2 pr-4 max-sm:basis-full max-sm:pb-3'>
              <Tooltip>
                <TooltipTrigger
                  render={
                    <Button
                      type='button'
                      size='sm'
                      variant='outline'
                      aria-label={t('Renumber Key priorities')}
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
                disabled={!canEdit || order.dragging || globalApply.open}
                onClick={globalApply.requestPreview}
              >
                {t('Apply to global')}
              </Button>
            </div>
          )}
        </div>
        <CollapsibleContent>
          {expanded && (
            <div className='min-w-0 space-y-4 border-t p-4'>
              {body}
              <section
                aria-label={t('Channel priority')}
                className='min-w-0 space-y-3 border-t pt-4'
              >
                <h3 className='text-sm font-medium'>{t('Channel priority')}</h3>
                {props.available &&
                  props.group === '' &&
                  priorityScopeOptions.length > 1 && (
                    <div className='flex max-w-xs flex-col gap-2'>
                      <Label htmlFor={priorityScopeId}>{t('Scope')}</Label>
                      <Select
                        value={priorityScope}
                        items={priorityScopeOptions}
                        onValueChange={(value) => {
                          if (value !== null) setSelectedPriorityScope(value)
                        }}
                      >
                        <SelectTrigger id={priorityScopeId} className='w-full'>
                          <SelectValue>
                            {priorityScope === ''
                              ? t('All Groups')
                              : priorityScope}
                          </SelectValue>
                        </SelectTrigger>
                        <SelectContent>
                          <SelectGroup>
                            {priorityScopes.map((value) => (
                              <SelectItem key={value} value={value}>
                                {value === '' ? t('All Groups') : value}
                              </SelectItem>
                            ))}
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                    </div>
                  )}
                {priorityScope !== '' &&
                  !props.groups.includes(priorityScope) && (
                    <p className='text-muted-foreground text-xs'>
                      {t('This saved scope has no current model channels')}
                    </p>
                  )}
                <ModelRoutingPriorityList
                  key={JSON.stringify([props.model, priorityScope])}
                  model={props.model}
                  group={priorityScope}
                  identity={props.identity}
                  sessionId={props.sessionId}
                  hasOverrides={props.overrideScopes.includes(priorityScope)}
                  available={props.available}
                  active={visible}
                />
              </section>
            </div>
          )}
        </CollapsibleContent>
      </Collapsible>
      <ConfirmDialog
        open={props.available && resetRevision !== null}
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
      <ConfirmDialog
        open={props.available && globalApply.open}
        onOpenChange={(open) => {
          if (!open && !order.saving) globalApply.close()
        }}
        title={t('Apply to global?')}
        desc={t(
          'Overwrites the Key order, priority and weight for every group of {{model}}. Each group keeps its own access permissions; Keys missing from this group keep their original global settings.',
          { model: props.model }
        )}
        confirmText={t('Apply to global')}
        disabled={
          !props.available ||
          !props.identity.canWrite ||
          !globalApply.canConfirm
        }
        isLoading={order.saving}
        handleConfirm={() => void globalApply.confirm()}
      >
        {globalApply.previewError && (
          <p role='alert' className='text-destructive mt-3 text-sm font-normal'>
            {globalApply.previewError}
          </p>
        )}
        {globalApply.previewStale && (
          <p role='alert' className='text-destructive mt-3 text-sm font-normal'>
            {t('Key route changed. Refresh and try again.')}
          </p>
        )}
      </ConfirmDialog>
    </>
  )
}
