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
import { ModelSelector } from '@/components/model-group-selector'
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
  // Unmount old selections, Undo, confirmations and requests on access changes.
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
    <ModelPriorityEditor
      identity={props.identity}
      models={models}
      available={!modelsQuery.isError}
      error={modelsQuery.error}
      onRetry={() => void modelsQuery.refetch()}
    />
  )
}

function ModelPriorityEditor(props: {
  identity: ModelChannelPriorityQueryIdentity
  models: ModelChannelPriorityModel[]
  available: boolean
  error: unknown
  onRetry: () => void
}) {
  const { t } = useTranslation()
  const modelId = useId()
  const scopeId = useId()
  const [model, setModel] = useState(props.models[0].model)
  const [group, setGroup] = useState('')
  const selected = props.models.find((item) => item.model === model)
  const options = useMemo(
    () =>
      props.models.map((item) => ({
        label: item.model,
        value: item.model,
      })),
    [props.models]
  )
  const groups = [
    ...new Set([
      ...(selected?.groups ?? []),
      ...(selected?.override_scopes ?? []),
    ]),
  ].filter((value) => value !== '' && value !== 'auto')
  const scopeAvailable = group === '' || groups.includes(group)
  const scopeOptions = [
    { value: '', label: t('All Groups') },
    ...groups.map((value) => ({ value, label: value })),
  ]

  return (
    <div className='flex h-full min-h-0 flex-col gap-4'>
      {props.available ? (
        <div className='flex shrink-0 flex-wrap items-end gap-3'>
          <div className='flex min-w-0 flex-1 flex-col gap-2 sm:max-w-md'>
            <Label htmlFor={modelId}>{t('Model')}</Label>
            <ModelSelector
              triggerId={modelId}
              selectedModel={model}
              models={options}
              onModelChange={(value) => {
                setModel(value)
                setGroup('')
              }}
              className='w-full justify-start sm:w-full'
            />
          </div>
          <div className='flex min-w-0 flex-1 flex-col gap-2 sm:max-w-xs'>
            <Label htmlFor={scopeId}>{t('Scope')}</Label>
            <Select
              value={group}
              items={scopeOptions}
              disabled={!selected}
              onValueChange={(value) => {
                if (value !== null) setGroup(value)
              }}
            >
              <SelectTrigger id={scopeId} className='w-full'>
                <SelectValue>
                  {group === '' ? t('All Groups') : group}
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
      {selected && scopeAvailable ? (
        <ModelPriorityList
          key={JSON.stringify([model, group])}
          model={model}
          group={group}
          identity={props.identity}
          hasOverrides={selected.override_scopes.includes(group)}
          available={props.available}
        />
      ) : (
        props.available && <EmptyState title={t('No channels found')} />
      )}
    </div>
  )
}
