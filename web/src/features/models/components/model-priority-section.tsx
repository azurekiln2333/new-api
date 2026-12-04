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
import { ChevronDown } from 'lucide-react'
import { useEffect, useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { hasPermission } from '@/lib/admin-permissions'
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
import { ModelPriorityList } from './model-priority-list'

export function ModelPrioritySection() {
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
    <ModelPriorityCatalog
      key={JSON.stringify([identity, sessionId])}
      identity={identity}
    />
  )
}

function ModelPriorityCatalog(props: {
  identity: ModelChannelPriorityQueryIdentity
}) {
  const { t } = useTranslation()
  const modelsQuery = useQuery({
    queryKey: modelChannelPriorityQueryKeys.models(props.identity),
    queryFn: ({ signal }) => getModelChannelPriorityModels(signal),
    enabled: props.identity.canRead,
    meta: { errorToast: false },
  })
  const models = modelsQuery.data
  const errorStatus = getServerErrorStatus(modelsQuery.error)
  const accessDenied = errorStatus === 401 || errorStatus === 403

  if (modelsQuery.isPending) return <LoadingState />
  if (modelsQuery.isError && (accessDenied || !models?.length)) {
    return (
      <ErrorState
        description={getServerErrorMessage(
          modelsQuery.error,
          t('Failed to load models')
        )}
        onRetry={() => void modelsQuery.refetch()}
      />
    )
  }
  if (!models?.length) {
    return <EmptyState title={t('No models available')} />
  }

  return (
    <ModelPriorityCatalogView
      identity={props.identity}
      models={models}
      available={!modelsQuery.isError}
      error={modelsQuery.error}
      onRetry={() => void modelsQuery.refetch()}
    />
  )
}

function ModelPriorityCatalogView(props: {
  identity: ModelChannelPriorityQueryIdentity
  models: ModelChannelPriorityModel[]
  available: boolean
  error: unknown
  onRetry: () => void
}) {
  const { t } = useTranslation()
  const groupId = useId()
  const searchId = useId()
  const [group, setGroup] = useState('')
  const [search, setSearch] = useState('')
  const [expandedModel, setExpandedModel] = useState<string | null>(
    props.models[0]?.model ?? null
  )

  const groups = useMemo(
    () =>
      [
        ...new Set(
          props.models
            .flatMap((model) => model.groups)
            .filter((value) => value !== 'auto')
        ),
      ].sort((a, b) => a.localeCompare(b)),
    [props.models]
  )
  const groupOptions = useMemo(
    () => [
      { value: '', label: t('All Groups') },
      ...groups.map((value) => ({ value, label: value })),
    ],
    [groups, t]
  )
  const visibleModels = useMemo(() => {
    const keyword = search.trim().toLowerCase()
    return props.models.filter((model) => {
      if (group !== '' && !model.groups.includes(group)) return false
      return !keyword || model.model.toLowerCase().includes(keyword)
    })
  }, [group, props.models, search])

  useEffect(() => {
    if (
      expandedModel !== null &&
      !visibleModels.some((model) => model.model === expandedModel)
    ) {
      setExpandedModel(null)
    }
  }, [expandedModel, visibleModels])

  return (
    <div className='flex h-full min-h-0 flex-col gap-4'>
      {props.available ? (
        <div className='flex shrink-0 flex-wrap items-end gap-3'>
          <div className='flex min-w-40 flex-1 flex-col gap-2 sm:max-w-xs'>
            <Label htmlFor={groupId}>{t('Group')}</Label>
            <Select
              value={group}
              items={groupOptions}
              onValueChange={(value) => {
                if (value !== null) {
                  setGroup(value)
                  setExpandedModel(null)
                }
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
          <div className='flex min-w-48 flex-1 flex-col gap-2 sm:max-w-md'>
            <Label htmlFor={searchId}>{t('Search models')}</Label>
            <Input
              id={searchId}
              value={search}
              placeholder={t('Search models...')}
              onChange={(event) => setSearch(event.target.value)}
            />
          </div>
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

      {visibleModels.length ? (
        <div
          hidden={!props.available}
          className='min-h-0 flex-1 overflow-auto rounded-lg border px-3'
        >
          {visibleModels.map((model) => (
            <ModelPriorityRow
              key={JSON.stringify([group, model.model])}
              model={model}
              group={group}
              identity={props.identity}
              expanded={expandedModel === model.model}
              available={props.available}
              onOpenChange={(open) =>
                setExpandedModel(open ? model.model : null)
              }
            />
          ))}
        </div>
      ) : (
        props.available && <EmptyState title={t('No models found')} />
      )}
    </div>
  )
}

function ModelPriorityRow(props: {
  model: ModelChannelPriorityModel
  group: string
  identity: ModelChannelPriorityQueryIdentity
  expanded: boolean
  available: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const scopeId = useId()
  const [scope, setScope] = useState(props.group)

  const canManageSavedScopes = props.group === ''
  const scopeOptions = useMemo(() => {
    const values = canManageSavedScopes
      ? [
          ...new Set([
            '',
            ...props.model.groups,
            ...props.model.override_scopes,
          ]),
        ]
          .filter((value) => value !== 'auto')
          .sort((left, right) => {
            if (left === '') return -1
            if (right === '') return 1
            return left.localeCompare(right)
          })
      : [props.group]
    return values.map((value) => ({
      value,
      label: value === '' ? t('All Groups') : value,
    }))
  }, [canManageSavedScopes, props.group, props.model, t])

  return (
    <Collapsible
      open={props.expanded}
      onOpenChange={props.onOpenChange}
      className='border-b last:border-b-0'
    >
      <CollapsibleTrigger className='focus-visible:ring-ring/50 flex w-full items-center gap-3 py-3 text-left text-sm font-medium outline-none hover:underline focus-visible:ring-3'>
        <span className='min-w-0 flex-1 truncate font-semibold'>
          {props.model.model}
        </span>
        <ChevronDown
          aria-hidden='true'
          className='text-muted-foreground size-4 shrink-0 transition-transform data-[state=open]:rotate-180'
        />
      </CollapsibleTrigger>
      <CollapsibleContent className='pt-1 pb-4'>
        {props.expanded && canManageSavedScopes && scopeOptions.length > 1 ? (
          <div className='mb-3 flex max-w-xs flex-col gap-2'>
            <Label htmlFor={scopeId}>{t('Scope')}</Label>
            <Select
              value={scope}
              items={scopeOptions}
              onValueChange={(value) => {
                if (value !== null) setScope(value)
              }}
            >
              <SelectTrigger id={scopeId} className='w-full'>
                <SelectValue>
                  {scope === '' ? t('All Groups') : scope}
                </SelectValue>
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  {scopeOptions.map((option) => (
                    <SelectItem key={option.value} value={option.value}>
                      {option.label}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
          </div>
        ) : null}
        {props.expanded ? (
          <>
            {scope !== '' && !props.model.groups.includes(scope) ? (
              <p className='text-muted-foreground mb-3 text-xs'>
                {t('This saved scope has no current model channels')}
              </p>
            ) : null}
            <ModelPriorityList
              key={JSON.stringify([props.model.model, scope])}
              model={props.model.model}
              group={scope}
              identity={props.identity}
              hasOverrides={props.model.override_scopes.includes(scope)}
              available={props.available}
            />
          </>
        ) : null}
      </CollapsibleContent>
    </Collapsible>
  )
}
