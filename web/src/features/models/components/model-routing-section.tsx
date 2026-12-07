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
import { useId, useMemo, useState } from 'react'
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
import { ChannelMutateDrawer } from '@/features/channels/components/drawers/channel-mutate-drawer'
import { toIntlLocale } from '@/i18n/languages'
import { hasPermission } from '@/lib/admin-permissions'
import { formatNumber } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getVendors } from '../api'
import {
  modelChannelPriorityQueryKeys,
  vendorsQueryKeys,
} from '../lib/query-keys'
import { getModelChannelPriorityModels } from '../model-priority-api'
import type {
  ModelChannelPriorityModel,
  ModelChannelPriorityQueryIdentity,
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
  if (query.isPending) return <LoadingState />
  // Never leave privileged cards or mutation controls visible on read failure.
  if (query.isError) {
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
  if (!query.data?.length) {
    return <EmptyState title={t('No models available')} />
  }
  return (
    <ModelRoutingCatalogEditor
      models={query.data}
      identity={props.identity}
      sessionId={props.sessionId}
    />
  )
}

function ModelRoutingCatalogEditor(props: {
  models: ModelChannelPriorityModel[]
  identity: ModelChannelPriorityQueryIdentity
  sessionId?: string
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const searchId = useId()
  const groupId = useId()
  const vendorId = useId()
  const [search, setSearch] = useState('')
  const [selectedGroup, setSelectedGroup] = useState<string | null>(null)
  const [selectedVendor, setSelectedVendor] = useState('all')
  // The channel editor opens as a modal sheet on top of this page, so the
  // routing order behind it stays visible and draggable after saving.
  const [editingChannelId, setEditingChannelId] = useState<number | null>(null)
  // Reuse the catalog's own vendors contract and cache entry, exactly like the
  // Models list filter, so no second vendor endpoint is introduced.
  const vendors = useQuery({
    queryKey: vendorsQueryKeys.list(),
    queryFn: async () => getVendors({ page_size: 1000 }),
    staleTime: 5 * 60 * 1000,
    meta: { errorToast: false },
  })
  const vendorOptions = useMemo(
    () =>
      (vendors.data?.data?.items ?? [])
        .filter((vendor) => vendor.id > 0)
        .map((vendor) => ({ value: String(vendor.id), label: vendor.name }))
        .sort((left, right) => left.label.localeCompare(right.label)),
    [vendors.data]
  )
  const supplierOptions = useMemo(
    () => [{ value: 'all', label: t('All') }, ...vendorOptions],
    [vendorOptions, t]
  )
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
    selectedGroup !== null && groups.includes(selectedGroup)
      ? selectedGroup
      : (groups[0] ?? '')
  const needle = search.trim().toLowerCase()
  const filtered = props.models.filter(
    (item) =>
      item.groups.includes(group) &&
      item.model.toLowerCase().includes(needle) &&
      (selectedVendor === 'all' || String(item.vendor_id) === selectedVendor)
  )
  const shown = formatNumber(filtered.length, locale)
  const total = formatNumber(props.models.length, locale)
  const groupOptions = groups.map((value) => ({ value, label: value }))
  const canEditChannel = props.identity.canWrite

  return (
    <div className='flex h-full min-h-0 flex-col gap-4'>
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
            value={group || null}
            items={groupOptions}
            disabled={!groups.length}
            onValueChange={(value) => {
              if (value !== null) setSelectedGroup(value)
            }}
          >
            <SelectTrigger id={groupId} className='w-full'>
              <SelectValue placeholder={t('No group found.')} />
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
            value={selectedVendor}
            items={supplierOptions}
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
        <p className='text-muted-foreground py-2 text-sm' role='status'>
          {t('{{count}} models', {
            replace: { count: `${shown} / ${total}` },
            interpolation: { escapeValue: false },
          })}
        </p>
      </div>
      <ScrollArea className='min-h-0 flex-1'>
        <div className='flex min-w-0 flex-col gap-3 p-1'>
          {filtered.length ? (
            filtered.map((item) => (
              <ModelKeyRouteCard
                key={JSON.stringify([item.model, group])}
                model={item.model}
                group={group}
                identity={props.identity}
                sessionId={props.sessionId}
                available
                onOpenChannel={
                  canEditChannel ? setEditingChannelId : undefined
                }
              />
            ))
          ) : (
            <EmptyState title={t('No model found.')} />
          )}
        </div>
      </ScrollArea>
      {editingChannelId !== null && (
        <ChannelMutateDrawer
          key={editingChannelId}
          open
          onOpenChange={(open) => {
            if (!open) setEditingChannelId(null)
          }}
          currentRow={{ id: editingChannelId }}
        />
      )}
    </div>
  )
}
