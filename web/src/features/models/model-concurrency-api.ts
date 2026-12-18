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
import { z } from 'zod'

import { api } from '@/lib/api'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

import type {
  ModelCapacityBound,
  ModelConcurrencyData,
  ModelConcurrencyEntry,
  ModelConcurrencyMembership,
  ModelConcurrencyResource,
} from './types'

export const MODEL_CONCURRENCY_BATCH_SIZE = 200
const MODEL_CONCURRENCY_GRAPH_SIZE = 4096

// A Unicode regexp treats valid surrogate pairs as a single code point and
// rejects lone surrogates, which cannot represent an exact UTF-8 identifier.
const scopeStringSchema = z
  .string()
  .refine((value) => !value.includes('\0') && !/[\uD800-\uDFFF]/u.test(value))
const modelSchema = scopeStringSchema
  .min(1)
  .refine((value) => [...value].length <= 255)
const groupSchema = scopeStringSchema.refine(
  (value) => value !== 'auto' && [...value].length <= 64
)
const requestSchema = z
  .object({
    group: groupSchema,
    models: z.array(modelSchema).min(1).max(MODEL_CONCURRENCY_BATCH_SIZE),
  })
  .strict()
const countSchema = z.number().int().min(0).max(Number.MAX_SAFE_INTEGER)
const stateSchema = z.enum(['known', 'partial', 'unavailable'])
const errorClassSchema = z.enum([
  'coordinator_missing',
  'coordinator_unavailable',
  'invalid_response',
  'incomplete',
  'config_changed',
  'scope_unavailable',
  'graph_too_large',
  'configuration_unavailable',
  'count_out_of_range',
])
const boundSchema: z.ZodType<ModelCapacityBound> = z.discriminatedUnion(
  'kind',
  [
    z.object({ kind: z.literal('finite'), value: countSchema }).strict(),
    z.object({ kind: z.literal('unlimited') }).strict(),
    z.object({ kind: z.literal('unavailable') }).strict(),
  ]
)
const resourceFields = {
  id: z.string().min(1),
  current: countSchema.nullable(),
  // Stored policy zero means unlimited, not a finite zero resource.
  configured_limit: boundSchema.refine(
    (bound) => bound.kind !== 'finite' || bound.value > 0
  ),
  state: stateSchema,
  error_class: errorClassSchema.optional(),
}
const resourceSchema: z.ZodType<ModelConcurrencyResource> = z
  .discriminatedUnion('kind', [
    z
      .object({
        ...resourceFields,
        kind: z.literal('channel_pool'),
        channel_id: countSchema.positive(),
        pool_id: z
          .string()
          .refine(
            (value) =>
              /^(?:0|-?[1-9][0-9]*)$/.exec(value)?.[0] === value &&
              BigInt(value) >= -9223372036854775808n &&
              BigInt(value) <= 9223372036854775807n
          ),
      })
      .strict(),
    z
      .object({
        ...resourceFields,
        kind: z.literal('account'),
        account_id: countSchema.positive(),
      })
      .strict(),
  ])
  .refine((resource) => {
    if (resource.kind === 'channel_pool') {
      return (
        resource.id ===
        `channel:${resource.channel_id}:pool:${resource.pool_id}`
      )
    }
    return resource.id === `account:${resource.account_id}`
  })
const membershipSchema: z.ZodType<ModelConcurrencyMembership> = z
  .object({
    id: scopeStringSchema.min(1),
    channel_pool_id: z.string().min(1),
    account_resource_id: z.string().min(1).nullable(),
  })
  .strict()
const referenceIdsSchema = z
  .array(z.string().min(1))
  .max(MODEL_CONCURRENCY_GRAPH_SIZE)
const entrySchema: z.ZodType<ModelConcurrencyEntry> = z
  .object({
    model: modelSchema,
    group: groupSchema,
    config_revision: z.string(),
    current: countSchema.nullable(),
    configured_limit: boundSchema,
    configured_remaining: boundSchema,
    effective_limit: boundSchema,
    effective_remaining: boundSchema,
    scope: z.literal('cluster'),
    state: stateSchema,
    error_class: errorClassSchema.optional(),
    resource_ids: referenceIdsSchema,
    membership_ids: referenceIdsSchema,
  })
  .strict()
const responseSchema = z.object({
  success: z.literal(true),
  data: z
    .object({
      sample_time: countSchema.nullable(),
      enforcement: z.enum(['on', 'off']),
      resources: z.array(resourceSchema).max(MODEL_CONCURRENCY_GRAPH_SIZE),
      memberships: z.array(membershipSchema).max(MODEL_CONCURRENCY_GRAPH_SIZE),
      items: z.array(entrySchema).min(1).max(MODEL_CONCURRENCY_BATCH_SIZE),
    })
    .strict()
    .refine(hasValidModelConcurrencySnapshot),
})

function equalCapacityBounds(
  configured: ModelCapacityBound,
  effective: ModelCapacityBound
): boolean {
  if (configured.kind !== effective.kind) return false
  if (configured.kind === 'finite' && effective.kind === 'finite') {
    return configured.value === effective.value
  }
  return true
}

function isValidCapacityRemaining(
  limit: ModelCapacityBound,
  remaining: ModelCapacityBound
): boolean {
  if (remaining.kind === 'unavailable') return true
  if (limit.kind === 'unavailable') return false
  if (limit.kind === 'unlimited') return true
  return remaining.kind === 'finite' && remaining.value <= limit.value
}

function hasValidModelConcurrencySnapshot(data: ModelConcurrencyData): boolean {
  if (data.sample_time === 0) return false

  for (const sample of [...data.resources, ...data.items]) {
    if (sample.state === 'known' && sample.current === null) return false
    if (sample.state === 'known' && sample.error_class !== undefined) {
      return false
    }
    if (sample.current !== null && data.sample_time === null) return false
    if (sample.state !== 'known' && sample.current !== null) return false
  }

  const resources = new Map<string, ModelConcurrencyResource>()
  for (const resource of data.resources) {
    if (resources.has(resource.id)) return false
    resources.set(resource.id, resource)
  }

  const memberships = new Map<string, ModelConcurrencyMembership>()
  const alternatives = new Set<string>()
  for (const membership of data.memberships) {
    if (memberships.has(membership.id)) return false
    if (resources.get(membership.channel_pool_id)?.kind !== 'channel_pool') {
      return false
    }
    if (
      membership.account_resource_id !== null &&
      resources.get(membership.account_resource_id)?.kind !== 'account'
    ) {
      return false
    }
    const alternative = JSON.stringify([
      membership.channel_pool_id,
      membership.account_resource_id,
    ])
    if (alternatives.has(alternative)) return false
    alternatives.add(alternative)
    memberships.set(membership.id, membership)
  }

  for (const entry of data.items) {
    const resourceIds = new Set(entry.resource_ids)
    const membershipIds = new Set(entry.membership_ids)
    if (resourceIds.size !== entry.resource_ids.length) return false
    if (membershipIds.size !== entry.membership_ids.length) return false
    for (const id of resourceIds) {
      const resource = resources.get(id)
      if (!resource) return false
      if (
        entry.state === 'known' &&
        (resource.state !== 'known' ||
          resource.current === null ||
          resource.configured_limit.kind === 'unavailable')
      ) {
        return false
      }
    }
    const connectedResources = new Set<string>()
    for (const id of membershipIds) {
      const membership = memberships.get(id)
      if (!membership || !resourceIds.has(membership.channel_pool_id)) {
        return false
      }
      connectedResources.add(membership.channel_pool_id)
      if (membership.account_resource_id !== null) {
        if (!resourceIds.has(membership.account_resource_id)) return false
        connectedResources.add(membership.account_resource_id)
      }
    }
    if (connectedResources.size !== resourceIds.size) return false

    const bounds = [
      entry.configured_limit,
      entry.configured_remaining,
      entry.effective_limit,
      entry.effective_remaining,
    ]
    if (
      !isValidCapacityRemaining(
        entry.configured_limit,
        entry.configured_remaining
      ) ||
      !isValidCapacityRemaining(
        entry.effective_limit,
        entry.effective_remaining
      )
    ) {
      return false
    }
    // Residual capacity never exceeds its configured ceiling, even though
    // union occupancy U can exceed L and U + R need not equal L.
    if (
      membershipIds.size > 0 &&
      entry.configured_limit.kind === 'finite' &&
      entry.configured_limit.value === 0
    ) {
      return false
    }
    if (
      entry.state !== 'known' &&
      entry.configured_remaining.kind !== 'unavailable'
    ) {
      return false
    }
    if (entry.state === 'known') {
      if (bounds.some((bound) => bound.kind === 'unavailable')) return false
      if (
        membershipIds.size === 0 &&
        (entry.current !== 0 ||
          bounds.some((bound) => bound.kind !== 'finite' || bound.value !== 0))
      ) {
        return false
      }
    }
    if (
      data.enforcement === 'off' &&
      entry.state === 'known' &&
      membershipIds.size > 0 &&
      entry.configured_limit.kind !== 'unavailable' &&
      (entry.effective_limit.kind !== 'unlimited' ||
        entry.effective_remaining.kind !== 'unlimited')
    ) {
      return false
    }
    if (
      entry.configured_limit.kind === 'unavailable' &&
      (entry.effective_limit.kind !== 'unavailable' ||
        entry.effective_remaining.kind !== 'unavailable')
    ) {
      return false
    }
    if (
      data.enforcement === 'on' &&
      (!equalCapacityBounds(entry.configured_limit, entry.effective_limit) ||
        !equalCapacityBounds(
          entry.configured_remaining,
          entry.effective_remaining
        ))
    ) {
      return false
    }
    // Union occupancy and residual capacity are independent server facts:
    // neither U <= L nor U + R = L holds for every shared-resource graph.
  }
  return true
}

export async function getModelConcurrency(
  models: string[],
  group: string,
  signal?: AbortSignal
): Promise<ModelConcurrencyData> {
  const request = requestSchema.safeParse({ group, models })
  if (!request.success) {
    throw createServerError(
      { message: 'Invalid parameters' },
      'Invalid parameters'
    )
  }
  signal?.throwIfAborted()
  const response = await api.request<unknown>({
    method: 'POST',
    url: '/api/channel/model_key_route/concurrency',
    data: request.data,
    signal,
  })
  signal?.throwIfAborted()
  const payload = requireServerSuccess(response.data)
  const decoded = responseSchema.safeParse(payload)
  if (!decoded.success) {
    throw createServerError({ message: 'Invalid response' }, 'Invalid response')
  }

  // The page owns sorted model-set batching. Correlate exact IDs, without
  // trimming, case folding, substring matching or reordering the response.
  const requestedModels = new Set(request.data.models)
  const receivedModels = new Set<string>()
  for (const entry of decoded.data.data.items) {
    if (
      entry.group !== request.data.group ||
      !requestedModels.has(entry.model) ||
      receivedModels.has(entry.model)
    ) {
      throw createServerError(
        { message: 'Invalid response' },
        'Invalid response'
      )
    }
    receivedModels.add(entry.model)
  }
  if (receivedModels.size !== requestedModels.size) {
    throw createServerError({ message: 'Invalid response' }, 'Invalid response')
  }
  return decoded.data.data
}
