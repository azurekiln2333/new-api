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
import type {
  GetModelsParams,
  ModelChannelPriorityQueryIdentity,
  SearchModelsParams,
} from '../types'

/**
 * React Query cache keys for models
 */
export const modelsQueryKeys = {
  all: ['models'] as const,
  lists: () => [...modelsQueryKeys.all, 'list'] as const,
  list: (filters: GetModelsParams | SearchModelsParams) =>
    [...modelsQueryKeys.lists(), filters] as const,
  detail: (id: number) => [...modelsQueryKeys.all, 'detail', id] as const,
  missing: () => [...modelsQueryKeys.all, 'missing'] as const,
}

/**
 * Model priority reads are isolated by exact scope and current authorization.
 */
export const modelChannelPriorityQueryKeys = {
  all: ['models', 'channel-priority'] as const,
  models: (identity: ModelChannelPriorityQueryIdentity) =>
    [
      ...modelChannelPriorityQueryKeys.all,
      'models',
      identity.userId,
      identity.role,
      identity.canRead,
      identity.canWrite,
    ] as const,
  orders: () => [...modelChannelPriorityQueryKeys.all, 'order'] as const,
  order: (
    model: string,
    group: string,
    identity: ModelChannelPriorityQueryIdentity,
    sessionId?: string
  ) =>
    [
      ...modelChannelPriorityQueryKeys.orders(),
      model,
      group,
      identity.userId,
      identity.role,
      identity.canRead,
      identity.canWrite,
      sessionId,
    ] as const,
}

/** Exact Key orders never share cache entries across scopes or sessions. */
export const modelKeyRouteQueryKeys = {
  all: ['models', 'key-route'] as const,
  model: (model: string) =>
    [...modelKeyRouteQueryKeys.all, 'order', model] as const,
  order: (
    model: string,
    group: string,
    identity: ModelChannelPriorityQueryIdentity,
    sessionId?: string
  ) =>
    [
      ...modelKeyRouteQueryKeys.model(model),
      group,
      identity.userId,
      identity.role,
      identity.canRead,
      identity.canWrite,
      sessionId,
    ] as const,
}

/**
 * React Query cache keys for vendors
 */
export const vendorsQueryKeys = {
  all: ['vendors'] as const,
  lists: () => [...vendorsQueryKeys.all, 'list'] as const,
  list: (filters?: Record<string, unknown>) =>
    [...vendorsQueryKeys.lists(), filters] as const,
  detail: (id: number) => [...vendorsQueryKeys.all, 'detail', id] as const,
}

/**
 * React Query cache keys for prefill groups
 */
export const prefillGroupsQueryKeys = {
  all: ['prefill-groups'] as const,
  lists: () => [...prefillGroupsQueryKeys.all, 'list'] as const,
  list: (type?: string) => [...prefillGroupsQueryKeys.lists(), type] as const,
}

/**
 * React Query cache keys for deployments
 */
export const deploymentsQueryKeys = {
  all: ['deployments'] as const,
  lists: () => [...deploymentsQueryKeys.all, 'list'] as const,
  list: (filters: {
    keyword?: string
    status?: string
    p?: number
    page_size?: number
  }) => [...deploymentsQueryKeys.lists(), filters] as const,
  detail: (id: string | number) =>
    [...deploymentsQueryKeys.all, 'detail', id] as const,
}
