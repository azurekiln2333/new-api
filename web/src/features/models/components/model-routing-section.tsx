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
import { useQuery } from '@tanstack/react-query'
import { useCallback, useEffect, useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { ScrollArea } from '@/components/ui/scroll-area'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { getChannel } from '@/features/channels/api'
import {
  ChannelsProvider,
  useChannels,
} from '@/features/channels/components/channels-provider'
import { ChannelMutateDrawer } from '@/features/channels/components/drawers/channel-mutate-drawer'
import { toIntlLocale } from '@/i18n/languages'
import { hasPermission } from '@/lib/admin-permissions'
import { formatNumber } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import {
  createServerError,
  getServerErrorMessage,
  getServerErrorStatus,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'
import { useModelRoutingPreferencesStore } from '@/stores/model-routing-preferences-store'

import { getVendors } from '../api'
import { useModelConcurrency } from '../hooks/use-model-concurrency'
import { MODEL_KEY_ROUTE_REFRESH_MS } from '../hooks/use-model-key-route-order'
import {
  modelChannelPriorityQueryKeys,
  vendorsQueryKeys,
} from '../lib/query-keys'
import { getModelChannelPriorityModels } from '../model-priority-api'
import type {
  ModelChannelPriorityModel,
  ModelChannelPriorityQueryIdentity,
  Vendor,
} from '../types'
import { ModelKeyRouteCard } from './model-key-route-card'

export function ModelRoutingSection() {
  const user = useAuthStore((state) => state.auth.user)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  const canRead =
    (user?.role ?? 0) >= ROLE.ADMIN && hasPermission(user, 'channel', 'read')
  const canWrite = canRead && hasPermission(user, 'channel', 'write')
  const identity = useMemo<ModelChannelPriorityQueryIdentity>(
    () => ({
      userId: user?.id ?? null,
      role: user?.role ?? 0,
      canRead,
      canWrite,
    }),
    [user?.id, user?.role, canRead, canWrite]
  )
  if (!canRead) return null
  return (
    <ModelRoutingCatalog
      key={JSON.stringify([identity, sessionId])}
      identity={identity}
      sessionId={sessionId}
    />
  )
}

function ModelRoutingCatalog(props: {
  identity: ModelChannelPriorityQueryIdentity
  sessionId?: string
}) {
  const { t } = useTranslation()
  const query = useQuery({
    queryKey: [
      ...modelChannelPriorityQueryKeys.models(props.identity),
      props.sessionId,
    ],
    queryFn: ({ signal }) => getModelChannelPriorityModels(signal),
    meta: { errorToast: false },
  })
  const models = query.data
  const status = getServerErrorStatus(query.error)
  const accessDenied = status === 401 || status === 403
  if (query.isPending) return <LoadingState />
  // Privileged rows stay hidden on every failure; authorization failures also
  // discard the editor. A transient refresh keeps scope and Undo for retry.
  if (query.isError && (accessDenied || !models?.length)) {
    return (
      <ErrorState
        description={getServerErrorMessage(
          query.error,
          t('Failed to load models')
        )}
        onRetry={() => void query.refetch()}
      />
    )
  }
  if (!models?.length) {
    return <EmptyState title={t('No models available')} />
  }
  return (
    <ModelRoutingCatalogEditor
      models={models}
      identity={props.identity}
      sessionId={props.sessionId}
      available={!query.isError}
      error={query.error}
      onRetry={() => void query.refetch()}
    />
  )
}

function ModelRoutingCatalogEditor(props: {
  models: ModelChannelPriorityModel[]
  identity: ModelChannelPriorityQueryIdentity
  sessionId?: string
  available: boolean
  error: unknown
  onRetry: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const searchId = useId()
  const groupId = useId()
  const vendorId = useId()
  const disabledKeysId = useId()
  const showDisabledKeys = useModelRoutingPreferencesStore(
    (state) => state.showDisabledKeys
  )
  const setShowDisabledKeys = useModelRoutingPreferencesStore(
    (state) => state.setShowDisabledKeys
  )
  const [search, setSearch] = useState('')
  const [selectedGroup, setSelectedGroup] = useState<string | null>(null)
  const [selectedVendor, setSelectedVendor] = useState('all')
  // The channel editor opens as a modal sheet on top of this page, so the
  // routing order behind it stays visible and draggable after saving.
  const [editingChannelId, setEditingChannelId] = useState<number | null>(null)
  const [pollingModels, setPollingModels] = useState<Set<string>>(
    () => new Set()
  )
  const updatePollingModel = useCallback((model: string, active: boolean) => {
    setPollingModels((previous) => {
      if (previous.has(model) === active) return previous
      const next = new Set(previous)
      if (active) next.add(model)
      else next.delete(model)
      return next
    })
  }, [])
  const [capacityScopes, setCapacityScopes] = useState<Set<string>>(
    () => new Set()
  )
  const updateCapacityVisibility = useCallback(
    (model: string, scopeGroup: string, active: boolean) => {
      // A new group's cards must register their own observed visibility before
      // sampling; the previous group's same model names are not subscriptions.
      const scope = JSON.stringify([model, scopeGroup])
      setCapacityScopes((previous) => {
        if (previous.has(scope) === active) return previous
        const next = new Set(previous)
        if (active) next.add(scope)
        else next.delete(scope)
        return next
      })
    },
    []
  )
  // Target 120 periodic order reads per three minutes across active cards.
  // Up to 20 visible expanded cards keep the existing 30-second cadence.
  const refreshInterval =
    MODEL_KEY_ROUTE_REFRESH_MS * Math.max(1, Math.ceil(pollingModels.size / 20))
  const vendors = useQuery({
    // This complete selector catalog must not share a single-page cache entry
    // with the Models table or the paginated Vendors page.
    queryKey: [
      ...vendorsQueryKeys.lists(),
      'routing-options',
      props.identity,
      props.sessionId,
    ],
    queryFn: async ({ signal }) => {
      const items: Vendor[] = []
      for (let page = 1; ; page += 1) {
        const response = requireServerSuccess(
          await getVendors({ p: page, page_size: 100 }, signal)
        )
        signal.throwIfAborted()
        const data = response.data
        if (
          !data ||
          !Array.isArray(data.items) ||
          !Number.isSafeInteger(data.total) ||
          data.total < 0
        ) {
          throw createServerError(response, t('Failed to load vendors'))
        }
        items.push(...data.items)
        if (items.length >= data.total) return items
        if (!data.items.length) {
          throw createServerError(response, t('Failed to load vendors'))
        }
      }
    },
    enabled: props.available,
    staleTime: 5 * 60 * 1000,
    meta: { errorToast: false },
  })
  const groups = useMemo(() => {
    const values = [...new Set(props.models.flatMap((item) => item.groups))]
      .filter((value) => value !== '' && value !== 'auto')
      .sort()
    return [
      ...values.filter((value) => value === 'default'),
      ...values.filter((value) => value !== 'default'),
    ]
  }, [props.models])
  const group =
    selectedGroup === '' ||
    (selectedGroup !== null && groups.includes(selectedGroup))
      ? selectedGroup
      : (groups[0] ?? '')
  const scopedModels = useMemo(
    () =>
      props.models.filter(
        (item) => group === '' || item.groups.includes(group)
      ),
    [props.models, group]
  )
  const knownVendorIds = useMemo(
    () =>
      new Set(
        (vendors.data ?? [])
          .filter((vendor) => vendor.id > 0)
          .map((vendor) => vendor.id)
      ),
    [vendors.data]
  )
  const vendorOptions = useMemo(() => {
    const scopedVendorIds = new Set(scopedModels.map((item) => item.vendor_id))
    return (vendors.data ?? [])
      .filter((vendor) => vendor.id > 0 && scopedVendorIds.has(vendor.id))
      .map((vendor) => ({ value: String(vendor.id), label: vendor.name }))
      .sort((left, right) => left.label.localeCompare(right.label))
  }, [vendors.data, scopedModels])
  const hasOther = scopedModels.some(
    (item) => !knownVendorIds.has(item.vendor_id)
  )
  const supplierOptions = useMemo(
    () => [
      { value: 'all', label: t('All') },
      ...vendorOptions,
      ...(hasOther ? [{ value: 'other', label: t('Other') }] : []),
    ],
    [vendorOptions, hasOther, t]
  )
  const effectiveVendor = supplierOptions.some(
    (option) => option.value === selectedVendor
  )
    ? selectedVendor
    : 'all'
  // Persist the fallback only after a complete vendor read, so an obsolete
  // selection cannot return when its old group becomes visible again.
  if (vendors.isSuccess && selectedVendor !== effectiveVendor) {
    setSelectedVendor(effectiveVendor)
  }
  const needle = search.trim().toLowerCase()
  const filtered = scopedModels.filter(
    (item) =>
      item.model.toLowerCase().includes(needle) &&
      (effectiveVendor === 'all' ||
        (effectiveVendor === 'other'
          ? !knownVendorIds.has(item.vendor_id)
          : String(item.vendor_id) === effectiveVendor))
  )
  const capacity = useModelConcurrency({
    models: filtered
      .filter((item) => capacityScopes.has(JSON.stringify([item.model, group])))
      .map((item) => item.model),
    group,
    identity: props.identity,
    sessionId: props.sessionId,
    available: props.available,
  })
  const shown = formatNumber(filtered.length, locale)
  const total = formatNumber(props.models.length, locale)
  const groupOptions = [
    { value: '', label: t('All Groups') },
    ...groups.map((value) => ({ value, label: value })),
  ]
  const canEditChannel = props.identity.canWrite

  return (
    <div className='flex h-full min-h-0 flex-col gap-4'>
      {props.available ? (
        <div className='flex shrink-0 flex-wrap items-end gap-3'>
          <div className='flex min-w-0 flex-1 flex-col gap-2 sm:max-w-md'>
            <Label htmlFor={searchId}>{t('Search models...')}</Label>
            <Input
              id={searchId}
              type='search'
              placeholder={t('Search models...')}
              value={search}
              onChange={(event) => setSearch(event.target.value)}
            />
          </div>
          <div className='flex min-w-0 flex-1 flex-col gap-2 sm:max-w-xs'>
            <Label htmlFor={groupId}>{t('Group')}</Label>
            <Select
              value={group}
              items={groupOptions}
              onValueChange={(value) => {
                if (value !== null) setSelectedGroup(value)
              }}
            >
              <SelectTrigger id={groupId} className='w-full'>
                <SelectValue>
                  {group === '' ? t('All Groups') : group}
                </SelectValue>
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  {groupOptions.map((option) => (
                    <SelectItem key={option.value} value={option.value}>
                      {option.label}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
          </div>
          <div className='flex min-w-0 flex-1 flex-col gap-2 sm:max-w-xs'>
            <Label htmlFor={vendorId}>{t('Supplier')}</Label>
            <Select
              value={effectiveVendor}
              items={supplierOptions}
              disabled={!vendors.isSuccess}
              onValueChange={(value) => {
                if (value !== null) setSelectedVendor(String(value))
              }}
            >
              <SelectTrigger id={vendorId} className='w-full'>
                <SelectValue placeholder={t('All')} />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  {supplierOptions.map((option) => (
                    <SelectItem key={option.value} value={option.value}>
                      {option.label}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
          </div>
          <div className='flex min-h-9 items-center gap-2 py-2'>
            <Switch
              id={disabledKeysId}
              size='sm'
              checked={showDisabledKeys}
              onCheckedChange={setShowDisabledKeys}
            />
            <Label htmlFor={disabledKeysId} className='cursor-pointer text-sm'>
              {t('Show disabled Keys')}
            </Label>
          </div>
          <p className='text-muted-foreground py-2 text-sm' role='status'>
            {t('{{count}} models', {
              replace: { count: `${shown} / ${total}` },
              interpolation: { escapeValue: false },
            })}
          </p>
          <p className='text-muted-foreground basis-full text-xs'>
            {group === ''
              ? t('All Groups is a configuration scope')
              : t('Models in this group')}
          </p>
        </div>
      ) : (
        <ErrorState
          description={getServerErrorMessage(
            props.error,
            t('Failed to load models')
          )}
          onRetry={props.onRetry}
        />
      )}
      {props.available && vendors.isError && (
        <ErrorState
          className='min-h-0 shrink-0 p-3'
          title={t('Failed to load vendors')}
          description={getServerErrorMessage(vendors.error)}
          onRetry={() => void vendors.refetch()}
        />
      )}
      {props.available && capacity.isError && (
        <ErrorState
          className='min-h-0 shrink-0 p-3'
          title={t('Failed to load model concurrency')}
          description={getServerErrorMessage(capacity.error)}
          onRetry={() => void capacity.refetch()}
        />
      )}
      <ScrollArea hidden={!props.available} className='min-h-0 flex-1'>
        <div className='flex min-w-0 flex-col gap-3 p-1'>
          {filtered.length ? (
            filtered.map((item) => (
              <ModelKeyRouteCard
                key={JSON.stringify([item.model, group])}
                model={item.model}
                group={group}
                groups={item.groups}
                overrideScopes={item.override_scopes}
                identity={props.identity}
                sessionId={props.sessionId}
                available={props.available}
                showDisabledKeys={showDisabledKeys}
                refreshInterval={refreshInterval}
                onPollingChange={updatePollingModel}
                onCapacityVisibility={updateCapacityVisibility}
                capacityReading={capacity.readings.get(item.model)}
                capacityPending={capacity.isPending}
                onOpenChannel={canEditChannel ? setEditingChannelId : undefined}
              />
            ))
          ) : (
            <EmptyState title={t('No model found.')} />
          )}
        </div>
      </ScrollArea>
      {props.available && editingChannelId !== null && (
        <ChannelsProvider key={editingChannelId}>
          <RoutingChannelEditor
            channelId={editingChannelId}
            onClose={() => setEditingChannelId(null)}
          />
        </ChannelsProvider>
      )}
    </div>
  )
}

/** Supply the same selected-channel context the shared editor has on Channels. */
function RoutingChannelEditor(props: {
  channelId: number
  onClose: () => void
}) {
  const { t } = useTranslation()
  const { currentRow, setCurrentRow } = useChannels()
  const openingId = useId()
  const detail = useQuery({
    queryKey: ['channels', 'routing-editor', props.channelId, openingId],
    queryFn: async ({ signal }) => {
      const response = requireServerSuccess(
        await getChannel(props.channelId, signal)
      )
      if (!response.data || response.data.id !== props.channelId) {
        throw createServerError(response, t('Failed to load channel'))
      }
      return response.data
    },
    gcTime: 0,
    staleTime: Infinity,
    meta: { errorToast: false },
  })
  useEffect(() => {
    if (detail.data?.id === props.channelId) setCurrentRow(detail.data)
  }, [detail.data, props.channelId, setCurrentRow])
  if (detail.isError) {
    return (
      <ErrorState
        className='min-h-0 shrink-0 p-3'
        title={t('Failed to load channel')}
        description={getServerErrorMessage(detail.error)}
        onRetry={() => void detail.refetch()}
      />
    )
  }
  if (!detail.isSuccess || currentRow?.id !== props.channelId) {
    return <LoadingState />
  }
  return (
    <ChannelMutateDrawer
      open
      currentRow={{ id: props.channelId }}
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
    />
  )
}
