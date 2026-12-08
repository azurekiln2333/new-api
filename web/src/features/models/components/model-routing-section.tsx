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
import { toIntlLocale } from '@/i18n/languages'
import { hasPermission } from '@/lib/admin-permissions'
import { formatNumber } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import {
  getServerErrorMessage,
  getServerErrorStatus,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { modelChannelPriorityQueryKeys } from '../lib/query-keys'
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
  const [search, setSearch] = useState('')
  const [selectedGroup, setSelectedGroup] = useState<string | null>(null)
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
  const needle = search.trim().toLowerCase()
  const filtered = props.models.filter(
    (item) =>
      (group === '' || item.groups.includes(group)) &&
      item.model.toLowerCase().includes(needle)
  )
  const shown = formatNumber(filtered.length, locale)
  const total = formatNumber(props.models.length, locale)
  const groupOptions = [
    { value: '', label: t('All Groups') },
    ...groups.map((value) => ({ value, label: value })),
  ]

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
              />
            ))
          ) : (
            <EmptyState title={t('No model found.')} />
          )}
        </div>
      </ScrollArea>
    </div>
  )
}
