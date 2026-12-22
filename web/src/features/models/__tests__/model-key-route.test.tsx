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
import {
  focusManager,
  notifyManager,
  QueryClient,
  QueryClientProvider,
} from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance, type i18n as I18nInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { Toaster, toast } from 'sonner'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import type { TaskPluginOption } from '@/features/channels/api'
import { ChannelPriorityGuide } from '@/features/channels/components/channel-priority-guide'
import { invalidateChannelRoutingQueries } from '@/features/channels/lib/channel-route-invalidation'
import type { Channel } from '@/features/channels/types'
import { Models } from '@/features/models'
import { MODEL_KEY_ROUTE_REFRESH_MS } from '@/features/models/hooks/use-model-key-route-order'
import {
  modelChannelPriorityQueryKeys,
  modelKeyRouteQueryKeys,
} from '@/features/models/lib/query-keys'
import type {
  ModelChannelPriorityItem,
  ModelChannelPriorityModel,
  ModelChannelPriorityMove,
  ModelChannelPriorityOrder,
  ModelChannelPriorityReset,
  ModelKeyRouteItem,
  ModelKeyRouteOrder,
  ModelKeyRouteReset,
  ModelKeyRouteSave,
} from '@/features/models/types'
import enLocale from '@/i18n/locales/en.json'
import frLocale from '@/i18n/locales/fr.json'
import jaLocale from '@/i18n/locales/ja.json'
import ruLocale from '@/i18n/locales/ru.json'
import viLocale from '@/i18n/locales/vi.json'
import zhTwLocale from '@/i18n/locales/zh-TW.json'
import zhLocale from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { createAppQueryClient } from '@/lib/query-client'
import { Route as ModelsSectionRoute } from '@/routes/_authenticated/models/$section'
import { Route as ModelsIndexRoute } from '@/routes/_authenticated/models/index'
import { useAuthStore } from '@/stores/auth-store'
import { useModelRoutingPreferencesStore } from '@/stores/model-routing-preferences-store'

type ModelsBeforeLoad = (context: {
  params: { section: string }
  search: { section?: 'priority'; filter?: string }
}) => void

type ModelsIndexBeforeLoad = (context: {
  search: { section?: 'priority'; filter?: string }
}) => void

function intersectionEntry(
  target: Element,
  isIntersecting: boolean
): IntersectionObserverEntry {
  const rect = target.getBoundingClientRect()
  return {
    target,
    isIntersecting,
    boundingClientRect: rect,
    intersectionRatio: isIntersecting ? 1 : 0,
    intersectionRect: rect,
    rootBounds: null,
    time: 0,
  }
}

const catalog: ModelChannelPriorityModel[] = [
  {
    model: 'model-alpha',
    channel_count: 2,
    groups: ['default', 'premium', 'auto'],
    override_scopes: ['archived'],
    vendor_id: 1,
  },
  {
    model: 'model-beta',
    channel_count: 1,
    groups: ['default'],
    override_scopes: [],
    vendor_id: 2,
  },
]

const vendors = [
  { id: 1, name: 'Acme Labs' },
  { id: 2, name: 'Other Supplier' },
]

const firstKey: ModelKeyRouteItem = {
  channel_id: 1,
  channel_name: 'Channel One',
  channel_type: 1,
  channel_status: 1,
  channel_priority: 20,
  entry_priority: null,
  entry_weight: null,
  priority_override: null,
  weight_override: null,
  effective_priority: 0,
  effective_weight: 1,
  entry_id: '9007199254740993',
  key_index: 0,
  key_name: 'Primary',
  key_status: 1,
  bound_user_id: 0,
  new: false,
  concurrency_current: 0,
  concurrency_limit: 5,
  concurrency_scope: 'instance',
}
const secondKey: ModelKeyRouteItem = {
  ...firstKey,
  channel_id: 2,
  channel_name: 'Channel Two',
  channel_priority: 10,
  entry_id: '9007199254740995',
  key_name: 'Backup',
}
const initialOrder: ModelKeyRouteOrder = {
  model: 'model-alpha',
  group: 'default',
  custom: false,
  custom_scope: '',
  revision: 'alpha-default-v1',
  items: [firstKey, secondKey],
}
const priorityOrder: ModelChannelPriorityOrder = {
  model: 'model-alpha',
  group: 'default',
  revision: 'alpha-default-priority-v1',
  items: [
    {
      id: 10,
      name: 'Channel 10',
      type: 1,
      status: 1,
      weight: 1,
      channel_priority: 30,
      all_groups_priority: null,
      group_priority: null,
      effective_priority: 30,
      source: 'channel',
    },
    {
      id: 20,
      name: 'Channel 20',
      type: 1,
      status: 1,
      weight: 3,
      channel_priority: 30,
      all_groups_priority: null,
      group_priority: null,
      effective_priority: 30,
      source: 'channel',
    },
    {
      id: 30,
      name: 'Channel 30',
      type: 1,
      status: 1,
      weight: 1,
      channel_priority: 10,
      all_groups_priority: null,
      group_priority: null,
      effective_priority: 10,
      source: 'channel',
    },
    {
      id: 40,
      name: 'Channel 40',
      type: 1,
      status: 2,
      weight: 1,
      channel_priority: 100,
      all_groups_priority: null,
      group_priority: null,
      effective_priority: 100,
      source: 'channel',
    },
  ],
  changes: [],
}
const clients: QueryClient[] = []
const renderCapacityRead = vi.fn()

// Frozen R44 HTTP fixtures, not a second occupancy/max-flow implementation.
// The outside-account case deliberately has U=3,L=3,R=2.
function modelConcurrencyFixture(
  model: string,
  group = 'default',
  overrides: Record<string, unknown> = {}
): Record<string, unknown> & {
  model: string
  group: string
  resource_ids: string[]
  membership_ids: string[]
} {
  return {
    model,
    group,
    config_revision: 'capacity-config-v1',
    current: 3,
    configured_limit: { kind: 'finite', value: 3 },
    configured_remaining: { kind: 'finite', value: 2 },
    effective_limit: { kind: 'finite', value: 3 },
    effective_remaining: { kind: 'finite', value: 2 },
    scope: 'cluster',
    state: 'known',
    resource_ids: ['channel:1:pool:0', 'account:42'],
    membership_ids: ['pool-account-edge'],
    ...overrides,
  }
}

function modelConcurrencyBatch(
  items: ReturnType<typeof modelConcurrencyFixture>[]
): {
  sample_time: number | null
  enforcement: string
  resources: Array<Record<string, unknown>>
  memberships: Array<{
    id: string
    channel_pool_id: string
    account_resource_id: string | null
  }>
  items: ReturnType<typeof modelConcurrencyFixture>[]
} {
  return {
    sample_time: 1,
    enforcement: 'on',
    resources: [
      {
        id: 'channel:1:pool:0',
        kind: 'channel_pool',
        channel_id: 1,
        pool_id: '0',
        current: 2,
        configured_limit: { kind: 'finite', value: 10 },
        state: 'known',
      },
      {
        id: 'account:42',
        kind: 'account',
        account_id: 42,
        current: 1,
        configured_limit: { kind: 'finite', value: 3 },
        state: 'known',
      },
    ],
    memberships: [
      {
        id: 'pool-account-edge',
        channel_pool_id: 'channel:1:pool:0',
        account_resource_id: 'account:42',
      },
    ],
    items,
  }
}

interface CapacityRead {
  config: { data: { group: string; models: string[] }; signal?: AbortSignal }
  respond: (status: number) => void
}

/** Minimal channel row for the editor's detail read. */
function channelRow(id: number): Channel {
  return {
    id,
    type: 1,
    key: '',
    status: 1,
    name: `Channel ${id}`,
    weight: 0,
    created_time: 0,
    test_time: 0,
    response_time: 0,
    other: '',
    balance: 0,
    balance_updated_time: 0,
    models: 'model-alpha',
    group: 'default',
    used_quota: 0,
    remark: '',
    max_input_tokens: 0,
    other_info: '',
    channel_info: {
      is_multi_key: true,
      multi_key_size: 2,
      multi_key_polling_index: 0,
      multi_key_mode: 'random',
    },
    settings: '{}',
  }
}

function renderModelsPage(
  options: {
    canRead?: boolean
    canWrite?: boolean
    order?: ModelKeyRouteOrder
    models?: ModelChannelPriorityModel[]
    vendors?: Array<{ id: number; name: string }>
    failVendorPage?: number
    channelDetails?: Record<number, Channel>
    taskPlugins?: TaskPluginOption[]
    canManageKeys?: boolean
    routedModel?: string
    failSave?: boolean
    failKeySettings?: boolean
    holdSave?: boolean
    holdReads?: boolean
    failRead?: boolean
    priorityOrder?: ModelChannelPriorityOrder
    priorityFixtures?: ModelChannelPriorityOrder[]
    priorityConflict?: boolean
    failPrioritySave?: boolean
    holdPrioritySave?: boolean
    holdPriorityReset?: boolean
    priorityMoves?: ModelChannelPriorityOrder[]
    keyOrderAfterPriority?: ModelKeyRouteOrder
    initialPath?: string
    i18n?: I18nInstance
    capacityData?: ReturnType<typeof modelConcurrencyBatch>
    holdCapacity?: boolean
    failCapacity?: boolean
    /** Capacity HTTP status for each successive read; the last one repeats. */
    capacityStatusSequence?: number[]
    /** Use the application Query client, including its retry and 500 policy. */
    appQueryClient?: boolean
    onInternalServerError?: () => void
    /** Forces the All Groups preview to answer with an outdated source revision. */
    globalPreviewRevision?: string
  } = {}
) {
  useAuthStore.getState().auth.setUser({
    id: 7,
    username: 'routing-admin',
    role: 90,
    permissions: {
      admin_permissions: {
        channel: {
          read: options.canRead ?? true,
          write: options.canWrite ?? true,
          operate: options.canManageKeys ?? false,
          sensitive_write: options.canManageKeys ?? false,
        },
        // The /models route guard admits model:read or account_key:read in
        // addition to the channel permissions the routing data needs.
        model: { read: true },
        account_key: { read: true },
        task_plugin: { bind: options.canManageKeys ?? false },
      },
    },
  })
  let serverOrder = options.order ?? initialOrder
  let serverModels = options.models ?? catalog
  const appliedGlobals: Array<{
    model: string
    group: string
    revision: string
    global_revision: string
  }> = []
  const priorityOrders = new Map<string, ModelChannelPriorityOrder>()
  if (options.priorityOrder) {
    priorityOrders.set(
      JSON.stringify([
        options.priorityOrder.model,
        options.priorityOrder.group,
      ]),
      options.priorityOrder
    )
  }
  for (const fixture of options.priorityFixtures ?? []) {
    priorityOrders.set(JSON.stringify([fixture.model, fixture.group]), fixture)
  }
  let conflictPriority = options.priorityConflict ?? false
  const priorityMoves = [...(options.priorityMoves ?? [])]
  let holdPrioritySave = options.holdPrioritySave ?? false
  let releasePrioritySave: (() => void) | undefined
  const prioritySaveGate = holdPrioritySave
    ? new Promise<void>((resolve) => {
        releasePrioritySave = resolve
      })
    : undefined
  let releasePriorityReset: (() => void) | undefined
  const priorityResetGate = options.holdPriorityReset
    ? new Promise<void>((resolve) => {
        releasePriorityReset = resolve
      })
    : undefined
  let catalogFailure: number | null | undefined
  let catalogGate: Promise<void> | undefined
  let releaseCatalog: (() => void) | undefined
  let priorityReadGate: Promise<void> | undefined
  let releasePriorityRead: (() => void) | undefined
  let rejectRead = options.failRead ?? false
  let releaseSave: (() => void) | undefined
  const saveGate = options.holdSave
    ? new Promise<void>((resolve) => {
        releaseSave = resolve
      })
    : undefined
  let releaseReads: (() => void) | undefined
  const readGate = options.holdReads
    ? new Promise<void>((resolve) => {
        releaseReads = resolve
      })
    : undefined
  const primaryModel = options.models?.[0]?.model ?? initialOrder.model
  let capacityData = options.capacityData
  let failCapacity = options.failCapacity ?? false
  const capacityStatusSequence = [...(options.capacityStatusSequence ?? [])]
  let capacityGate: Promise<void> | undefined
  let releaseCapacity: (() => void) | undefined
  if (options.holdCapacity) {
    capacityGate = new Promise<void>((resolve) => {
      releaseCapacity = resolve
    })
  }
  let capacitySequence = 0
  const capacityRead = vi
    .spyOn(api, 'request')
    .mockImplementation(async (config) => {
      if (renderCapacityRead.getMockImplementation()) {
        return renderCapacityRead(config)
      }
      if (
        config.url !== '/api/channel/model_key_route/concurrency' ||
        config.method !== 'POST'
      ) {
        throw new Error(
          `Unexpected capacity request ${config.method} ${config.url}`
        )
      }
      const request = config.data as { group: string; models: string[] }
      // Capture at dispatch, so a released obsolete read cannot borrow new data.
      const response =
        capacityData ??
        modelConcurrencyBatch(
          request.models.map((model) =>
            modelConcurrencyFixture(model, request.group)
          )
        )
      if (!capacityData) {
        response.sample_time = 1704067200000 + capacitySequence++ * 86_400_000
      }
      const status =
        capacityStatusSequence.length > 1
          ? capacityStatusSequence.shift()
          : capacityStatusSequence[0]
      const settled = status ?? 200
      await capacityGate
      if (settled === 500) {
        throw Object.assign(new Error('Internal Server Error'), {
          response: { status: 500 },
        })
      }
      if (settled !== 200) {
        throw Object.assign(new Error('Capacity read failed'), {
          response: { status: settled },
        })
      }
      if (failCapacity) {
        return { data: { success: false, message: 'Capacity refresh failed' } }
      }
      return { data: { success: true, data: response } }
    })
  let failVendorPage = options.failVendorPage
  let vendorReadGate: Promise<void> | undefined
  let releaseVendorRead: (() => void) | undefined
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/channel/model_priority/models') {
      if (catalogFailure !== undefined) {
        const failure = catalogFailure
        catalogFailure = undefined
        if (failure !== null) {
          throw Object.assign(new Error('Forbidden'), {
            response: { status: failure },
          })
        }
        return { data: { success: false, message: 'Catalog refresh failed' } }
      }
      await catalogGate
      return { data: { success: true, data: serverModels } }
    }
    if (url === '/api/channel/model_priority/order') {
      const params = config?.params as { model: string; group: string }
      if (params.model === 'model-alpha' && params.group === 'default') {
        await priorityReadGate
      }
      const scope = JSON.stringify([params.model, params.group])
      const model = serverModels.find((item) => item.model === params.model)
      const order = priorityOrders.get(scope) ?? {
        ...priorityOrder,
        ...params,
        items: model?.channel_count === 0 ? [] : priorityOrder.items,
      }
      priorityOrders.set(scope, order)
      return { data: { success: true, data: order } }
    }
    if (url === '/api/channel/concurrency') {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: 10,
                current: 2,
                limit: 5,
                scope: 'cluster',
                sample_time: 1,
              },
              {
                id: 20,
                current: null,
                limit: 8,
                scope: 'instance',
                sample_time: 1,
              },
              {
                id: 30,
                current: 4,
                limit: null,
                scope: 'cluster',
                sample_time: 1,
              },
              {
                id: 40,
                current: 0,
                limit: 8,
                scope: 'cluster',
                sample_time: 1,
              },
            ],
          },
        },
      }
    }
    if (url === '/api/channel/model_key_route/order') {
      await readGate
      if (rejectRead) {
        return { data: { success: false, message: 'Route read failed' } }
      }
      const params = config?.params as {
        model: string
        group: string
        global_preview?: string
      }
      const order =
        params.model === primaryModel
          ? serverOrder
          : { ...initialOrder, items: [firstKey] }
      const base = {
        ...order,
        model: options.routedModel ?? params.model,
        group: params.group,
      }
      if (params.global_preview === 'true') {
        return {
          data: {
            success: true,
            data: {
              ...base,
              revision: options.globalPreviewRevision ?? base.revision,
              global_revision: `global-${base.revision}`,
            },
          },
        }
      }
      return { data: { success: true, data: base } }
    }
    // Metadata fallback uses the real table and its ordinary API contracts.
    if (url === '/api/models/') {
      return {
        data: {
          success: true,
          data: { items: [], total: 0, page: 1, page_size: 10 },
        },
      }
    }
    // Match the endpoint's 100-row cap, including its returned page size.
    if (url === '/api/vendors/') {
      await vendorReadGate
      const params = config?.params as
        | { p?: number; page_size?: number }
        | undefined
      const page = params?.p ?? 1
      if (page === failVendorPage) {
        return { data: { success: false, message: 'Supplier page failed' } }
      }
      const pageSize = Math.min(params?.page_size ?? 10, 100)
      const allVendors = options.vendors ?? vendors
      return {
        data: {
          success: true,
          data: {
            items: allVendors.slice((page - 1) * pageSize, page * pageSize),
            total: allVendors.length,
            page,
            page_size: pageSize,
          },
        },
      }
    }
    // The channel editor loads the full row through its ordinary detail route.
    if (/^\/api\/channel\/\d+$/.test(String(url))) {
      const id = Number(String(url).split('/').pop())
      return {
        data: {
          success: true,
          data: {
            ...channelRow(id),
            name: `Edited Channel ${id}`,
            ...options.channelDetails?.[id],
          },
        },
      }
    }
    // The editor's supporting reads keep their ordinary contracts.
    if (url === '/api/channel/default_base_urls') {
      return { data: { success: true, data: {} } }
    }
    if (url === '/api/group/') {
      return { data: { success: true, data: ['default'] } }
    }
    if (url === '/api/channel/models') {
      return { data: { success: true, data: [{ id: 'model-alpha' }] } }
    }
    if (url === '/api/prefill_group') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/task_plugin_options') {
      return { data: { success: true, data: options.taskPlugins ?? [] } }
    }
    if (/^\/api\/channel\/\d+\/plugin_credentials$/.test(String(url))) {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                index: 0,
                label: 'Routing account',
                account_id: 'routing-account',
              },
            ],
          },
        },
      }
    }
    if (url === '/api/request_plugin/instances') {
      return { data: { success: true, data: { instances: [] } } }
    }
    return { data: { success: true, data: [] } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
    if (url === '/api/channel/model_priority/reorder') {
      const request = body as ModelChannelPriorityMove
      if (!request.preview && holdPrioritySave) {
        holdPrioritySave = false
        await prioritySaveGate
      }
      if (conflictPriority && !request.preview) {
        conflictPriority = false
        return {
          data: {
            success: false,
            message: 'Model priorities changed. Refresh and try again.',
          },
        }
      }
      if (options.failPrioritySave && !request.preview && !request.restore) {
        return {
          data: {
            success: false,
            message: 'Model priorities could not be saved.',
          },
        }
      }
      const scope = JSON.stringify([request.model, request.group])
      const previous = priorityOrders.get(scope)
      if (!previous) throw new Error('Priority scope was not loaded')
      const priorityItem = previous.items.find((item) => item.id === 30)
      if (!priorityItem) throw new Error('Priority channel was not loaded')
      const items: ModelChannelPriorityItem[] = request.restore
        ? previous.items.map((item) =>
            request.restore?.some((change) => change.id === item.id)
              ? {
                  ...item,
                  all_groups_priority: null,
                  group_priority: null,
                  effective_priority: item.channel_priority,
                  source: 'channel',
                }
              : item
          )
        : [
            {
              ...priorityItem,
              all_groups_priority: request.group === '' ? 40 : null,
              group_priority: request.group === '' ? null : 40,
              effective_priority: 40,
              source: request.group === '' ? 'all_groups' : 'group',
            },
            ...previous.items.filter((item) => item.id !== 30),
          ]
      items.sort(
        (left, right) => right.effective_priority - left.effective_priority
      )
      const result: ModelChannelPriorityOrder = (request.preview
        ? priorityMoves[0]
        : priorityMoves.shift()) ?? {
        ...previous,
        revision: `${request.revision}-saved`,
        items,
        changes: request.restore
          ? []
          : [{ id: 30, previous: null, priority: 40 }],
      }
      if (!request.preview) {
        if (options.keyOrderAfterPriority) {
          serverOrder = options.keyOrderAfterPriority
        }
        priorityOrders.set(scope, result)
        serverModels = serverModels.map((item) =>
          item.model === request.model
            ? {
                ...item,
                override_scopes: request.restore
                  ? item.override_scopes.filter(
                      (value) => value !== request.group
                    )
                  : [...new Set([...item.override_scopes, request.group])],
              }
            : item
        )
      }
      return { data: { success: true, data: result } }
    }
    if (url === '/api/channel/model_priority/reset') {
      const request = body as ModelChannelPriorityReset
      await priorityResetGate
      const scope = JSON.stringify([request.model, request.group])
      const previous = priorityOrders.get(scope)
      if (!previous) throw new Error('Priority scope was not loaded')
      const result: ModelChannelPriorityOrder = {
        ...previous,
        revision: `${request.revision}-reset`,
        items: previous.items.map((item) => {
          const inherited =
            request.group === '' ? null : item.all_groups_priority
          return {
            ...item,
            all_groups_priority: inherited,
            group_priority: null,
            effective_priority: inherited ?? item.channel_priority,
            source: inherited === null ? 'channel' : 'all_groups',
          }
        }),
        changes: [],
      }
      priorityOrders.set(scope, result)
      serverModels = serverModels.map((item) =>
        item.model === request.model
          ? {
              ...item,
              override_scopes: item.override_scopes.filter(
                (value) => value !== request.group
              ),
            }
          : item
      )
      return { data: { success: true, data: result } }
    }
    if (url === '/api/channel/multi_key/manage') {
      const request = body as { action: string; channel_id: number }
      if (request.action === 'get_key_status') {
        return {
          data: {
            success: true,
            data: {
              revision: 3,
              keys: [
                {
                  id: '301',
                  rev: 2,
                  index: 0,
                  status: 1,
                  key_preview: '****',
                  remark: 'Routing allocation',
                },
              ],
              total: 1,
              page: 1,
              page_size: 10,
              total_pages: 1,
              enabled_count: 1,
              manual_disabled_count: 0,
              auto_disabled_count: 0,
              quota_supported: false,
            },
          },
        }
      }
      throw new Error(`Unexpected Key action ${request.action}`)
    }
    if (url === '/api/channel/model_key_route/settings/batch') {
      if (options.failKeySettings) {
        return {
          data: {
            success: false,
            message: 'Key route changed. Refresh and try again.',
          },
        }
      }
      const request = body as {
        model: string
        group: string
        revision: string
        entry_ids: string[]
        priority: number | null
        weight: number | null
      }
      if (request.revision !== serverOrder.revision) {
        return {
          data: {
            success: false,
            message: 'Key route changed. Refresh and try again.',
          },
        }
      }
      serverOrder = {
        ...serverOrder,
        revision: `${request.revision}-batch`,
        items: serverOrder.items.map((item) =>
          request.entry_ids.includes(item.entry_id)
            ? {
                ...item,
                priority_override: request.priority,
                weight_override: request.weight,
                effective_priority:
                  request.priority ?? item.entry_priority ?? 0,
                effective_weight: request.weight ?? item.entry_weight ?? 1,
              }
            : item
        ),
      }
      return { data: { success: true, data: serverOrder } }
    }
    if (url === '/api/channel/model_key_route/settings') {
      if (options.failKeySettings) {
        return {
          data: {
            success: false,
            message: 'Key route changed. Refresh and try again.',
          },
        }
      }
      const request = body as {
        model: string
        group: string
        revision: string
        entry_id: string
        priority: number | null
        weight: number | null
      }
      if (request.revision !== serverOrder.revision) {
        return {
          data: {
            success: false,
            message: 'Key route changed. Refresh and try again.',
          },
        }
      }
      serverOrder = {
        ...serverOrder,
        // A settings write publishes a new snapshot that the server stamps, and
        // the next mutation carries the revision the server returns here.
        revision: `${request.revision}-settings`,
        items: serverOrder.items.map((item) =>
          item.entry_id === request.entry_id
            ? {
                ...item,
                priority_override: request.priority,
                weight_override: request.weight,
                effective_priority:
                  request.priority ?? item.entry_priority ?? 0,
                effective_weight: request.weight ?? item.entry_weight ?? 1,
              }
            : item
        ),
      }
      return { data: { success: true, data: serverOrder } }
    }
    if (url === '/api/channel/model_key_route/order') {
      await saveGate
      if (options.failSave) {
        return {
          data: {
            success: false,
            message_key: 'Key route changed. Refresh and try again.',
            message: 'Key route changed. Refresh and try again.',
          },
        }
      }
      const request = body as ModelKeyRouteSave
      // Order and priorities arrive in one request, so the mock applies both
      // before it answers: the saved snapshot already carries the new tiers.
      const priorities = new Map(
        (request.priority_changes ?? []).map((change) => [
          change.entry_id,
          change.priority,
        ])
      )
      serverOrder = {
        ...serverOrder,
        model: options.routedModel ?? request.model,
        group: request.group,
        custom: true,
        custom_scope: 'group',
        revision: 'alpha-default-v2',
        items: request.entry_ids.map((id) => {
          const item = serverOrder.items.find((entry) => entry.entry_id === id)
          if (!item) throw new Error('Unexpected Key ID')
          if (!priorities.has(id)) return item
          const priority = priorities.get(id) as number | null
          return {
            ...item,
            priority_override: priority,
            effective_priority: priority ?? item.entry_priority ?? 0,
          }
        }),
      }
      return { data: { success: true, data: serverOrder } }
    }
    if (url === '/api/channel/model_key_route/apply_global') {
      const request = body as {
        model: string
        group: string
        revision: string
        global_revision: string
      }
      appliedGlobals.push(request)
      if (request.revision !== serverOrder.revision) {
        return {
          data: {
            success: false,
            message: 'Key route changed. Refresh and try again.',
          },
        }
      }
      serverOrder = {
        ...serverOrder,
        custom: true,
        group: request.group,
        custom_scope: 'all',
        revision: `${request.revision}-global`,
      }
      return { data: { success: true, data: serverOrder } }
    }
    if (url === '/api/channel/model_key_route/reset') {
      const request = body as ModelKeyRouteReset
      serverOrder = {
        ...initialOrder,
        model: request.model,
        group: request.group,
        revision: 'alpha-default-reset',
      }
      return { data: { success: true, data: serverOrder } }
    }
    throw new Error(`Unexpected POST ${url}`)
  })
  const client = options.appQueryClient
    ? createAppQueryClient(options.onInternalServerError)
    : new QueryClient({
        defaultOptions: {
          queries: { retry: false },
          mutations: { retry: false },
        },
      })
  clients.push(client)
  const root = createRootRoute()
  const authenticated = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const modelsRoute = createRoute({
    getParentRoute: () => authenticated,
    path: 'models/$section',
    beforeLoad: ModelsSectionRoute.options.beforeLoad as ModelsBeforeLoad,
    validateSearch: ModelsSectionRoute.options.validateSearch,
    component: Models,
  })
  const indexRoute = createRoute({
    getParentRoute: () => authenticated,
    path: 'models/',
    beforeLoad: ModelsIndexRoute.options.beforeLoad as ModelsIndexBeforeLoad,
    validateSearch: ModelsIndexRoute.options.validateSearch,
  })
  const router = createRouter({
    routeTree: root.addChildren([
      authenticated.addChildren([indexRoute, modelsRoute]),
    ]),
    history: createMemoryHistory({
      initialEntries: [options.initialPath ?? '/models/'],
    }),
  })
  const page = (
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
      <Toaster />
    </QueryClientProvider>
  )
  render(
    options.i18n ? (
      <I18nextProvider i18n={options.i18n}>{page}</I18nextProvider>
    ) : (
      page
    )
  )
  return {
    get,
    post,
    router,
    client,
    capacityRead,
    appliedGlobals,
    get capacityStatusSequence() {
      return capacityStatusSequence
    },
    setCapacity: (data: ReturnType<typeof modelConcurrencyBatch>) => {
      capacityData = data
    },
    failCapacity: () => {
      failCapacity = true
    },
    allowCapacity: () => {
      failCapacity = false
    },
    holdCapacity: () => {
      capacityGate = new Promise<void>((resolve) => {
        releaseCapacity = resolve
      })
    },
    releaseCapacity: () => {
      releaseCapacity?.()
      capacityGate = undefined
    },
    releaseReads: () => releaseReads?.(),
    releaseSave: () => releaseSave?.(),
    releasePrioritySave: () => releasePrioritySave?.(),
    releasePriorityReset: () => releasePriorityReset?.(),
    releasePriorityRead: () => releasePriorityRead?.(),
    holdPriorityReads: () => {
      priorityReadGate = new Promise<void>((resolve) => {
        releasePriorityRead = resolve
      })
    },
    failCatalog: (status: number | null = null) => {
      catalogFailure = status
    },
    holdCatalog: () => {
      catalogGate = new Promise<void>((resolve) => {
        releaseCatalog = resolve
      })
    },
    releaseCatalog: () => releaseCatalog?.(),
    allowReads: () => {
      rejectRead = false
    },
    failVendorPages: () => {
      failVendorPage = 1
    },
    holdVendorReads: () => {
      vendorReadGate = new Promise<void>((resolve) => {
        releaseVendorRead = resolve
      })
    },
    releaseVendorReads: () => releaseVendorRead?.(),
    allowVendorPages: () => {
      failVendorPage = undefined
    },
    setCatalog: (models: ModelChannelPriorityModel[]) => {
      serverModels = models
    },
  }
}

beforeEach(() => {
  useModelRoutingPreferencesStore.setState({ showDisabledKeys: false })
  localStorage.clear()
})

afterEach(() => {
  cleanup()
  renderCapacityRead.mockReset()
  clients.splice(0).forEach((client) => client.clear())
  notifyManager.setNotifyFunction((callback) => callback())
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  useModelRoutingPreferencesStore.setState({ showDisabledKeys: false })
  useAuthStore.getState().auth.reset()
  focusManager.setFocused(true)
  localStorage.clear()
  toast.dismiss()
  vi.useRealTimers()
  Reflect.deleteProperty(HTMLElement.prototype, 'setPointerCapture')
})

const visibilityRouteKeys: Record<string, ModelKeyRouteItem> = {
  H0: { ...firstKey, entry_id: '101', key_name: 'H0', key_status: 2 },
  A: { ...firstKey, entry_id: '102', key_name: 'A' },
  H1: { ...firstKey, entry_id: '103', key_name: 'H1', key_status: 3 },
  B: { ...secondKey, entry_id: '104', key_name: 'B' },
  C: { ...secondKey, entry_id: '105', key_name: 'C' },
  H2: { ...secondKey, entry_id: '106', key_name: 'H2', channel_status: 2 },
}

function routeListIDs(list: HTMLElement): string[] {
  return within(list)
    .getAllByRole('listitem')
    .map((item) => item.getAttribute('data-route-entry-id') ?? '')
}

test('disabled Keys are hidden by default and the browser preference reveals each reason without writing the route', async () => {
  const user = userEvent.setup()
  const items = ['H0', 'A', 'H1', 'B', 'H2'].map(
    (name) => visibilityRouteKeys[name]
  )
  const original = items.map((item) => ({ ...item }))
  const fixture = renderModelsPage({
    order: { ...initialOrder, custom: true, custom_scope: 'group', items },
  })
  const visibility = await screen.findByRole('switch', {
    name: 'Show disabled Keys',
  })
  expect(visibility).not.toBeChecked()
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  expect(routeListIDs(list)).toEqual(['102', '104'])
  expect(screen.getByText('Custom order')).toBeVisible()
  await user.click(visibility)
  expect(visibility).toBeChecked()
  expect(routeListIDs(list)).toEqual(['101', '102', '103', '104', '106'])
  for (const [name, reason] of [
    ['H0', 'Key disabled (manual)'],
    ['H1', 'Key auto-disabled'],
    ['H2', 'Channel disabled'],
  ]) {
    const card = within(list).getByText(name).closest('li')
    expect(card).toHaveClass('bg-muted/50', 'text-muted-foreground')
    expect(within(card as HTMLElement).getByText(reason)).toBeVisible()
  }
  expect(
    JSON.parse(localStorage.getItem('model-routing-preferences') ?? '{}')
  ).toMatchObject({ state: { showDisabledKeys: true } })
  await act(async () => {
    await fixture.router.navigate({
      to: '/models/$section',
      params: { section: 'metadata' },
    })
  })
  await act(async () => {
    await fixture.router.navigate({
      to: '/models/$section',
      params: { section: 'routing' },
    })
  })
  const restored = await screen.findByRole('switch', {
    name: 'Show disabled Keys',
  })
  expect(restored).toBeChecked()
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  expect(
    routeListIDs(
      await screen.findByRole('list', { name: 'Keys for model-alpha' })
    )
  ).toEqual(['101', '102', '103', '104', '106'])
  await user.click(restored)
  expect(
    JSON.parse(localStorage.getItem('model-routing-preferences') ?? '{}')
  ).toMatchObject({ state: { showDisabledKeys: false } })
  expect(fixture.post).not.toHaveBeenCalled()
  expect(items).toEqual(original)
})

test('hiding every disabled Key shows the shared empty state and can reveal the saved route again', async () => {
  const user = userEvent.setup()
  const fixture = renderModelsPage({
    order: {
      ...initialOrder,
      items: [
        visibilityRouteKeys.H0,
        visibilityRouteKeys.H1,
        visibilityRouteKeys.H2,
      ],
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  expect(await screen.findByText('No Keys available')).toBeVisible()
  expect(
    screen.queryByRole('list', { name: 'Keys for model-alpha' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('switch', { name: 'Show disabled Keys' }))
  expect(
    routeListIDs(
      await screen.findByRole('list', { name: 'Keys for model-alpha' })
    )
  ).toEqual(['101', '103', '106'])
  expect(fixture.post).not.toHaveBeenCalled()
})

test.each([
  {
    name: 'first visible to last with hidden head middle and tail',
    source: 'A',
    target: 'C',
    side: 'after',
    expected: ['101', '103', '104', '105', '102', '106'],
  },
  {
    name: 'forward across a hidden middle Key',
    source: 'A',
    target: 'B',
    side: 'after',
    expected: ['101', '103', '104', '102', '105', '106'],
  },
  {
    name: 'backward across a hidden middle Key',
    source: 'B',
    target: 'A',
    side: 'before',
    expected: ['101', '104', '102', '103', '105', '106'],
  },
  {
    name: 'last visible to first before hidden head and middle',
    source: 'C',
    target: 'A',
    side: 'before',
    expected: ['101', '105', '102', '103', '104', '106'],
  },
])(
  'hidden-Key pointer reorder preserves the full untouched subsequence: $name',
  async (scenario) => {
    const user = userEvent.setup()
    // R49-ORDER: [H0,A,H1,B,C,H2]; only the dragged Key may be removed/inserted.
    // Hidden numeric indices may shift; swapping only the visible slots is wrong.
    const items = ['H0', 'A', 'H1', 'B', 'C', 'H2'].map(
      (name) => visibilityRouteKeys[name]
    )
    const fixture = renderModelsPage({ order: { ...initialOrder, items } })
    await user.click(
      await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
    )
    const list = await screen.findByRole('list', {
      name: 'Keys for model-alpha',
    })
    expect(routeListIDs(list)).toEqual(['102', '104', '105'])
    class KeyRoutePointerEvent extends MouseEvent {
      pointerId: number
      constructor(type: string, init: PointerEventInit) {
        super(type, init)
        this.pointerId = init.pointerId ?? 1
      }
    }
    vi.stubGlobal('PointerEvent', KeyRoutePointerEvent)
    for (const method of [
      'setPointerCapture',
      'releasePointerCapture',
      'hasPointerCapture',
    ]) {
      Object.defineProperty(list, method, {
        configurable: true,
        value: () => false,
      })
    }
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
      function (this: HTMLElement) {
        const index = [
          ...list.querySelectorAll('[data-route-entry-id]'),
        ].indexOf(this)
        return index < 0
          ? new DOMRect(0, 0, 1000, 500)
          : new DOMRect(index * 240, 100, 200, 100)
      }
    )
    const sourceIndex = ['A', 'B', 'C'].indexOf(scenario.source)
    const targetIndex = ['A', 'B', 'C'].indexOf(scenario.target)
    const x = targetIndex * 240 + (scenario.side === 'before' ? 20 : 180)
    const handle = within(list).getByRole('button', {
      name: `Reorder Key ${scenario.source}`,
    })
    fireEvent.pointerDown(handle, {
      pointerId: 1,
      button: 0,
      clientX: sourceIndex * 240 + 100,
      clientY: 150,
    })
    fireEvent.pointerMove(list, { pointerId: 1, clientX: x, clientY: 150 })
    fireEvent.pointerUp(list, { pointerId: 1, clientX: x, clientY: 150 })
    await waitFor(() =>
      expect(fixture.post).toHaveBeenCalledWith(
        '/api/channel/model_key_route/order',
        expect.objectContaining({
          model: 'model-alpha',
          group: 'default',
          revision: 'alpha-default-v1',
          entry_ids: scenario.expected,
        }),
        expect.anything()
      )
    )
    expect(fixture.post).toHaveBeenCalledTimes(1)
    const moved = visibilityRouteKeys[scenario.source].entry_id
    expect(scenario.expected.filter((id) => id !== moved)).toEqual(
      items.map((item) => item.entry_id).filter((id) => id !== moved)
    )
    await waitFor(() => expect(handle).toBeEnabled())
    await user.click(screen.getByRole('switch', { name: 'Show disabled Keys' }))
    expect(routeListIDs(list)).toEqual(scenario.expected)
    expect(screen.getByText('Custom order')).toBeVisible()
  }
)

test('returning a Key drag to its origin cancels the pending drop', async () => {
  const user = userEvent.setup()
  const items = ['H0', 'A', 'H1', 'B', 'C', 'H2'].map(
    (name) => visibilityRouteKeys[name]
  )
  const fixture = renderModelsPage({ order: { ...initialOrder, items } })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', {
    name: 'Keys for model-alpha',
  })
  expect(routeListIDs(list)).toEqual(['102', '104', '105'])
  class KeyRoutePointerEvent extends MouseEvent {
    pointerId: number
    constructor(type: string, init: PointerEventInit) {
      super(type, init)
      this.pointerId = init.pointerId ?? 1
    }
  }
  vi.stubGlobal('PointerEvent', KeyRoutePointerEvent)
  for (const method of [
    'setPointerCapture',
    'releasePointerCapture',
    'hasPointerCapture',
  ]) {
    Object.defineProperty(list, method, {
      configurable: true,
      value: () => false,
    })
  }
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
    function (this: HTMLElement) {
      const index = [...list.querySelectorAll('[data-route-entry-id]')].indexOf(
        this
      )
      return index < 0
        ? new DOMRect(0, 0, 1000, 500)
        : new DOMRect(index * 240, 100, 200, 100)
    }
  )
  const handle = within(list).getByRole('button', { name: 'Reorder Key A' })
  fireEvent.pointerDown(handle, {
    pointerId: 1,
    button: 0,
    clientX: 100,
    clientY: 150,
  })
  fireEvent.pointerMove(list, { pointerId: 1, clientX: 660, clientY: 150 })
  fireEvent.pointerMove(list, { pointerId: 1, clientX: 100, clientY: 150 })
  fireEvent.pointerUp(list, { pointerId: 1, clientX: 100, clientY: 150 })

  expect(fixture.post).not.toHaveBeenCalled()
  expect(routeListIDs(list)).toEqual(['102', '104', '105'])
  await user.click(screen.getByRole('switch', { name: 'Show disabled Keys' }))
  expect(routeListIDs(list)).toEqual(['101', '102', '103', '104', '105', '106'])
  expect(fixture.post).not.toHaveBeenCalled()
  expect(items.map((item) => item.entry_id)).toEqual([
    '101',
    '102',
    '103',
    '104',
    '105',
    '106',
  ])
})

test('keyboard reorder skips hidden neighbours and respects both hidden route boundaries', async () => {
  const user = userEvent.setup()
  const items = ['H0', 'A', 'H1', 'B', 'C', 'H2'].map(
    (name) => visibilityRouteKeys[name]
  )
  const fixture = renderModelsPage({ order: { ...initialOrder, items } })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  const handle = within(list).getByRole('button', { name: 'Reorder Key A' })
  act(() => handle.focus())
  await user.keyboard('{ArrowLeft}')
  expect(fixture.post).not.toHaveBeenCalled()
  const last = within(list).getByRole('button', { name: 'Reorder Key C' })
  act(() => last.focus())
  await user.keyboard('{ArrowRight}')
  expect(fixture.post).not.toHaveBeenCalled()
  expect(last).toHaveFocus()
  expect(routeListIDs(list)).toEqual(['102', '104', '105'])
  act(() => handle.focus())
  await user.keyboard('{ArrowRight}')
  const expected = ['101', '103', '104', '102', '105', '106']
  await waitFor(() =>
    expect(fixture.post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/order',
      expect.objectContaining({
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1',
        entry_ids: expected,
      }),
      expect.anything()
    )
  )
  await waitFor(() => {
    expect(handle).toBeEnabled()
    expect(handle).toHaveFocus()
  })
  await user.click(screen.getByRole('switch', { name: 'Show disabled Keys' }))
  expect(routeListIDs(list)).toEqual(expected)
  expect(expected.filter((id) => id !== '102')).toEqual([
    '101',
    '103',
    '104',
    '105',
    '106',
  ])
})

test('a rejected hidden-Key reorder restores every saved Key instead of a filtered permutation', async () => {
  const user = userEvent.setup()
  const items = ['H0', 'A', 'H1', 'B', 'C', 'H2'].map(
    (name) => visibilityRouteKeys[name]
  )
  const fixture = renderModelsPage({
    failSave: true,
    order: { ...initialOrder, items },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  fireEvent.keyDown(
    within(list).getByRole('button', { name: 'Reorder Key A' }),
    { key: 'ArrowRight' }
  )
  expect(
    await screen.findByText('Key route changed. Refresh and try again.')
  ).toBeVisible()
  await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
  expect(routeListIDs(list)).toEqual(['102', '104', '105'])
  await user.click(screen.getByRole('switch', { name: 'Show disabled Keys' }))
  expect(routeListIDs(list)).toEqual(['101', '102', '103', '104', '105', '106'])
  expect(fixture.post).toHaveBeenCalledWith(
    '/api/channel/model_key_route/order',
    expect.objectContaining({
      model: 'model-alpha',
      group: 'default',
      revision: 'alpha-default-v1',
      entry_ids: ['101', '103', '104', '102', '105', '106'],
    }),
    expect.anything()
  )
})

test.each([
  { name: 'true', state: { showDisabledKeys: true }, expected: true },
  { name: 'false', state: { showDisabledKeys: false }, expected: false },
  { name: 'string', state: { showDisabledKeys: 'true' }, expected: false },
  { name: 'number', state: { showDisabledKeys: 1 }, expected: false },
  { name: 'missing', state: {}, expected: false },
  { name: 'null', state: null, expected: false },
  { name: 'corrupt JSON', state: undefined, expected: false },
])(
  'routing restores only a boolean disabled-Key preference: $name',
  async ({ state, expected }) => {
    const saved =
      state === undefined ? '{bad json' : JSON.stringify({ state, version: 0 })
    localStorage.setItem('model-routing-preferences', saved)
    await useModelRoutingPreferencesStore.persist.rehydrate()
    const fixture = renderModelsPage({
      order: {
        ...initialOrder,
        items: [visibilityRouteKeys.H0, visibilityRouteKeys.A],
      },
    })
    const visibility = await screen.findByRole('switch', {
      name: 'Show disabled Keys',
    })
    expect(visibility).toHaveAttribute('aria-checked', String(expected))
    await userEvent
      .setup()
      .click(
        screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
      )
    expect(
      routeListIDs(
        await screen.findByRole('list', { name: 'Keys for model-alpha' })
      )
    ).toEqual(expected ? ['101', '102'] : ['102'])
    expect(fixture.post).not.toHaveBeenCalled()
  }
)

test('blocked browser storage keeps the disabled-Key filter usable without writing routing data', async () => {
  const read = vi.fn<Storage['getItem']>(() => {
    throw new DOMException('Storage is blocked', 'SecurityError')
  })
  const write = vi.fn<Storage['setItem']>(() => {
    throw new DOMException('Storage is blocked', 'QuotaExceededError')
  })
  const storage: Storage = {
    length: 0,
    clear: vi.fn(),
    getItem: read,
    setItem: write,
    key: () => null,
    removeItem: vi.fn(),
  }
  vi.stubGlobal('localStorage', storage)
  await useModelRoutingPreferencesStore.persist.rehydrate()
  const fixture = renderModelsPage({
    order: {
      ...initialOrder,
      items: [visibilityRouteKeys.H0, visibilityRouteKeys.A],
    },
  })
  const user = userEvent.setup()
  const visibility = await screen.findByRole('switch', {
    name: 'Show disabled Keys',
  })
  expect(visibility).not.toBeChecked()
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  expect(routeListIDs(list)).toEqual(['102'])
  await user.click(visibility)
  expect(visibility).toBeChecked()
  expect(routeListIDs(list)).toEqual(['101', '102'])
  await user.click(visibility)
  expect(visibility).not.toBeChecked()
  expect(routeListIDs(list)).toEqual(['102'])
  expect(read).toHaveBeenCalledWith('model-routing-preferences')
  expect(write).toHaveBeenCalledWith(
    'model-routing-preferences',
    expect.any(String)
  )
  expect(fixture.post).not.toHaveBeenCalled()
})

test('disabled-Key labels respond to language changes without changing the browser preference or route', async () => {
  const i18n = createInstance()
  await i18n.init({
    lng: 'en',
    fallbackLng: 'en',
    initAsync: false,
    interpolation: { escapeValue: false },
    resources: { en: enLocale, zhCN: zhLocale },
  })
  const fixture = renderModelsPage({
    i18n,
    order: {
      ...initialOrder,
      items: [
        visibilityRouteKeys.H0,
        visibilityRouteKeys.H1,
        visibilityRouteKeys.H2,
      ],
    },
  })
  const user = userEvent.setup()
  const visibility = await screen.findByRole('switch', {
    name: 'Show disabled Keys',
  })
  await user.click(visibility)
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  for (const key of [
    'Key disabled (manual)',
    'Key auto-disabled',
    'Channel disabled',
  ]) {
    expect(within(list).getByText(key)).toBeVisible()
  }
  await act(async () => {
    await i18n.changeLanguage('zhCN')
  })
  expect(screen.getByRole('switch', { name: '显示已禁用的密钥' })).toBe(
    visibility
  )
  expect(visibility).toBeChecked()
  for (const reason of ['密钥已手动禁用', '密钥已自动禁用', '渠道已禁用']) {
    expect(within(list).getByText(reason)).toBeVisible()
  }
  expect(routeListIDs(list)).toEqual(['101', '103', '106'])
  expect(fixture.post).not.toHaveBeenCalled()
})

test.each([
  { name: 'revealing hidden Keys', show: false, source: 'A', target: 'C' },
  {
    name: 'hiding the disabled drag source',
    show: true,
    source: 'H0',
    target: 'C',
  },
])(
  'changing disabled-Key visibility cancels the pointer gesture when $name',
  async (scenario) => {
    const user = userEvent.setup()
    const items = ['H0', 'A', 'H1', 'B', 'C', 'H2'].map(
      (name) => visibilityRouteKeys[name]
    )
    const fixture = renderModelsPage({ order: { ...initialOrder, items } })
    const visibility = await screen.findByRole('switch', {
      name: 'Show disabled Keys',
    })
    if (scenario.show) await user.click(visibility)
    await user.click(
      screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
    )
    const list = await screen.findByRole('list', {
      name: 'Keys for model-alpha',
    })
    class KeyRoutePointerEvent extends MouseEvent {
      pointerId: number
      constructor(type: string, init: PointerEventInit) {
        super(type, init)
        this.pointerId = init.pointerId ?? 1
      }
    }
    vi.stubGlobal('PointerEvent', KeyRoutePointerEvent)
    for (const method of [
      'setPointerCapture',
      'releasePointerCapture',
      'hasPointerCapture',
    ]) {
      Object.defineProperty(list, method, {
        configurable: true,
        value: () => false,
      })
    }
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
      function (this: HTMLElement) {
        const index = [
          ...list.querySelectorAll('[data-route-entry-id]'),
        ].indexOf(this)
        return index < 0
          ? new DOMRect(0, 0, 1600, 500)
          : new DOMRect(index * 240, 100, 200, 100)
      }
    )
    const before = routeListIDs(list)
    const sourceIndex = before.indexOf(
      visibilityRouteKeys[scenario.source].entry_id
    )
    const targetIndex = before.indexOf(
      visibilityRouteKeys[scenario.target].entry_id
    )
    const source = within(list).getByRole('button', {
      name: `Reorder Key ${scenario.source}`,
    })
    fireEvent.pointerDown(source, {
      pointerId: 1,
      button: 0,
      clientX: sourceIndex * 240 + 100,
      clientY: 150,
    })
    fireEvent.pointerMove(list, {
      pointerId: 1,
      clientX: targetIndex * 240 + 180,
      clientY: 150,
    })
    expect(source.closest('li')).toHaveClass('opacity-50')
    // Keyboard activation changes the controlled projection during the captured gesture.
    fireEvent.click(visibility)
    expect(visibility).toHaveAttribute('aria-checked', String(!scenario.show))
    expect(list.querySelector('.opacity-50')).toBeNull()
    fireEvent.pointerUp(list, {
      pointerId: 1,
      clientX: targetIndex * 240 + 180,
      clientY: 150,
    })
    expect(fixture.post).not.toHaveBeenCalled()
    expect(routeListIDs(list)).toEqual(
      scenario.show
        ? ['102', '104', '105']
        : ['101', '102', '103', '104', '105', '106']
    )
    if (scenario.show) await user.click(visibility)
    expect(routeListIDs(list)).toEqual([
      '101',
      '102',
      '103',
      '104',
      '105',
      '106',
    ])
  }
)

test('a collapsed routing card requests no Key order and shows the expand hint', async () => {
  const { get, client } = renderModelsPage()
  const tab = await screen.findByRole('tab', { name: 'Model routing' })
  expect(tab).toHaveAttribute('aria-selected', 'true')
  expect(screen.getAllByRole('tab')[0]).toBe(tab)
  const alpha = await screen.findByRole('button', {
    name: 'Expand Keys for model-alpha',
  })
  const beta = screen.getByRole('button', {
    name: 'Expand Keys for model-beta',
  })
  expect(alpha).toHaveAttribute('aria-expanded', 'false')
  expect(beta).toHaveAttribute('aria-expanded', 'false')
  expect(within(alpha).getByText('Expand to load routing order')).toBeVisible()
  expect(within(beta).getByText('Expand to load routing order')).toBeVisible()
  expect(screen.queryByText('Keys: 2')).not.toBeInTheDocument()
  expect(
    screen.queryByRole('list', { name: /Keys for/ })
  ).not.toBeInTheDocument()
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(0)
})

test('an expanded card loads its saved custom source', async () => {
  const user = userEvent.setup()
  const { get, client } = renderModelsPage({
    order: { ...initialOrder, custom: true, custom_scope: 'group' },
  })
  const trigger = await screen.findByRole('button', {
    name: 'Expand Keys for model-alpha',
  })
  expect(
    within(trigger).getByText('Expand to load routing order')
  ).toBeVisible()
  expect(within(trigger).queryByText('Custom order')).not.toBeInTheDocument()
  await user.click(trigger)
  expect(await within(trigger).findByText('Custom order')).toBeVisible()
  expect(within(trigger).getByText('Keys: 2')).toBeVisible()
  expect(trigger).toHaveAttribute('aria-expanded', 'true')
  // Collapsing hides the cached summary but preserves the order for reopening.
  await user.click(trigger)
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  expect(
    within(trigger).getByText('Expand to load routing order')
  ).toBeVisible()
  expect(within(trigger).queryByText('Custom order')).not.toBeInTheDocument()
  await user.click(trigger)
  expect(await within(trigger).findByText('Custom order')).toBeVisible()
  expect(within(trigger).getByText('Keys: 2')).toBeVisible()
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(1)
})

test('a known model renders its shared provider icon beside the name', async () => {
  renderModelsPage({ models: [{ ...catalog[0], model: 'gpt-4o' }] })
  const trigger = await screen.findByRole('button', {
    name: 'Expand Keys for gpt-4o',
  })
  // Settle the shared icon's real lazy import before checking its SVG.
  await act(async () => {
    await vi.dynamicImportSettled()
  })
  await waitFor(() => {
    const currentTrigger = screen.getByRole('button', {
      name: 'Expand Keys for gpt-4o',
    })
    // The icon wrapper and its SVG title both carry the provider name.
    const icon = within(currentTrigger).getAllByTitle('OpenAI')[0]
    expect(icon).toHaveAttribute('aria-hidden', 'true')
    expect(icon.querySelector('svg')).not.toBeNull()
  })
  expect(screen.getByRole('heading', { name: 'gpt-4o' })).toBeVisible()
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
})

test('only expanded cards request routing order, one request each', async () => {
  const user = userEvent.setup()
  const models = [
    'route-one',
    'route-two',
    'route-three',
    'route-four',
    'route-five',
    'route-six',
  ].map((model) => ({ ...catalog[1], model }))
  const { get, releaseReads, client } = renderModelsPage({
    models,
    holdReads: true,
  })
  try {
    const firstHeader = await screen.findByRole('button', {
      name: 'Expand Keys for route-one',
    })
    const lastHeader = screen.getByRole('button', {
      name: 'Expand Keys for route-six',
    })
    await user.click(firstHeader)
    await waitFor(() =>
      expect(
        get.mock.calls.filter(
          ([url]) => url === '/api/channel/model_key_route/order'
        )
      ).toHaveLength(1)
    )
    await user.click(lastHeader)
    await waitFor(() =>
      expect(
        get.mock.calls.filter(
          ([url]) => url === '/api/channel/model_key_route/order'
        )
      ).toHaveLength(2)
    )
    expect(
      within(
        screen.getByRole('button', { name: 'Collapse Keys for route-one' })
      ).getByText('Loading...')
    ).toBeVisible()
    await act(async () => releaseReads())
    await waitFor(() => expect(client.isFetching()).toBe(0))
    expect(
      get.mock.calls
        .filter(([url]) => url === '/api/channel/model_key_route/order')
        .map(
          ([, config]) =>
            (config?.params as { model?: string } | undefined)?.model
        )
    ).toEqual(['route-one', 'route-six'])
    for (const model of ['route-two', 'route-three', 'route-four']) {
      expect(
        get.mock.calls.some(
          ([url, config]) =>
            url === '/api/channel/model_key_route/order' &&
            (config?.params as { model?: string } | undefined)?.model === model
        )
      ).toBe(false)
    }
  } finally {
    await act(async () => releaseReads())
    await waitFor(() => expect(client.isFetching()).toBe(0))
  }
})

test('filtering away an expanded model cancels its pending read', async () => {
  const user = userEvent.setup()
  const models = ['route-five', 'route-six'].map((model) => ({
    ...catalog[1],
    model,
  }))
  const { get, releaseReads, client } = renderModelsPage({
    models,
    holdReads: true,
  })
  try {
    await user.click(
      await screen.findByRole('button', { name: 'Expand Keys for route-five' })
    )
    await waitFor(() =>
      expect(
        get.mock.calls.filter(
          ([url]) => url === '/api/channel/model_key_route/order'
        )
      ).toHaveLength(1)
    )
    await user.type(screen.getByRole('searchbox'), 'six')
    expect(
      screen.queryByRole('heading', { name: 'route-five' })
    ).not.toBeInTheDocument()
    const startedReads = get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
    expect(startedReads).toHaveLength(1)
    expect(startedReads[0][1]?.signal?.aborted).toBe(true)
    await act(async () => releaseReads())
    await waitFor(() => expect(client.isFetching()).toBe(0))
  } finally {
    await act(async () => releaseReads())
    await waitFor(() => expect(client.isFetching()).toBe(0))
  }
})

test('only expanded cards poll and expansion uses the cached order', async () => {
  // Keep user-event, observer notifications and animation frames on real time.
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  const user = userEvent.setup()
  const { get, client } = renderModelsPage()
  const alpha = await screen.findByRole('button', {
    name: 'Expand Keys for model-alpha',
  })
  const beta = screen.getByRole('button', {
    name: 'Expand Keys for model-beta',
  })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  // Idle collapsed page: no order request, no timer.
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(0)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(MODEL_KEY_ROUTE_REFRESH_MS * 3)
  })
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(0)

  await user.click(alpha)
  expect(
    await screen.findByRole('list', { name: 'Keys for model-alpha' })
  ).toBeVisible()
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(1)
  // Expanding a second card is one more request; collapsing is none.
  await user.click(beta)
  expect(
    await screen.findByRole('list', { name: 'Keys for model-beta' })
  ).toBeVisible()
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(2)
  await user.click(beta)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(MODEL_KEY_ROUTE_REFRESH_MS - 1)
  })
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(2)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1)
  })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(
    get.mock.calls
      .filter(([url]) => url === '/api/channel/model_key_route/order')
      .map(
        ([, config]) =>
          (config?.params as { model?: string } | undefined)?.model
      )
  ).toEqual(['model-alpha', 'model-beta', 'model-alpha'])
  expect(beta).toHaveAttribute('aria-expanded', 'false')

  await user.click(alpha)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(MODEL_KEY_ROUTE_REFRESH_MS * 2)
  })
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(3)
})

test('clicking the model name and header summary expands and collapses Keys', async () => {
  const user = userEvent.setup()
  const { get } = renderModelsPage()
  const heading = await screen.findByRole('heading', { name: 'model-alpha' })
  await user.click(within(heading).getByText('model-alpha'))
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  const keys = within(list).getAllByRole('listitem')
  expect(list).toHaveClass('flex', 'flex-wrap', 'gap-2')
  expect(keys[0]).toHaveClass('sm:w-52')
  expect(within(keys[0]).getByText('Channel One')).toBeVisible()
  expect(within(keys[0]).getByText('#1')).toBeVisible()
  expect(within(keys[0]).getByText('Primary')).toBeVisible()
  expect(within(keys[0]).getByText('0/5')).toBeVisible()
  expect(within(keys[1]).getByText('Channel Two')).toBeVisible()
  expect(within(keys[1]).getByText('#2')).toBeVisible()
  expect(get).toHaveBeenCalledWith(
    '/api/channel/model_key_route/order',
    expect.objectContaining({
      params: { model: 'model-alpha', group: 'default' },
    })
  )
  const collapse = screen.getByRole('button', {
    name: 'Collapse Keys for model-alpha',
  })
  expect(collapse).toHaveAttribute('aria-expanded', 'true')
  await user.click(within(collapse).getByText('Keys: 2'))
  expect(collapse).toHaveAttribute('aria-expanded', 'false')
  expect(
    screen.queryByRole('list', { name: 'Keys for model-alpha' })
  ).not.toBeInTheDocument()
  expect(screen.queryByText('Channel One')).not.toBeInTheDocument()
})

test.each(['{Enter}', ' '])(
  'the focused header toggles with %s without a separate chevron trigger',
  async (key) => {
    const user = userEvent.setup()
    renderModelsPage()
    const trigger = await screen.findByRole('button', {
      name: 'Expand Keys for model-alpha',
    })
    expect(within(trigger).getByText('model-alpha')).toBeVisible()
    expect(
      within(screen.getByRole('heading', { name: 'model-alpha' })).getAllByRole(
        'button'
      )
    ).toEqual([trigger])
    act(() => trigger.focus())
    await user.keyboard(key)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(
      await screen.findByRole('list', { name: 'Keys for model-alpha' })
    ).toBeVisible()
    expect(trigger).toHaveFocus()
    await user.keyboard(key)
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(
      screen.queryByRole('list', { name: 'Keys for model-alpha' })
    ).not.toBeInTheDocument()
  }
)

test.each(['ArrowLeft', 'ArrowUp', 'ArrowRight', 'ArrowDown'])(
  '%s saves a cross-channel Key permutation with exact IDs and revision',
  async (key) => {
    const user = userEvent.setup()
    const { post, releaseSave } = renderModelsPage({ holdSave: true })
    await user.click(
      await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
    )
    const name = ['ArrowLeft', 'ArrowUp'].includes(key) ? 'Backup' : 'Primary'
    const handle = await screen.findByRole('button', {
      name: `Reorder Key ${name}`,
    })
    act(() => handle.focus())
    fireEvent.keyDown(handle, { key })
    const list = screen.getByRole('list', { name: 'Keys for model-alpha' })
    await waitFor(() => {
      const keys = within(list).getAllByRole('listitem')
      expect(within(keys[0]).getByText('Backup')).toBeVisible()
      expect(within(keys[1]).getByText('Primary')).toBeVisible()
    })
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/model_key_route/order',
        {
          model: 'model-alpha',
          group: 'default',
          revision: 'alpha-default-v1',
          entry_ids: ['9007199254740995', '9007199254740993'],
          priority_changes: [
            name === 'Backup'
              ? { entry_id: '9007199254740995', priority: 10 }
              : { entry_id: '9007199254740993', priority: -10 },
          ],
        },
        expect.anything()
      )
    )
    expect(handle).toBeDisabled()
    await act(async () => releaseSave())
    await waitFor(() => {
      expect(handle).toBeEnabled()
      expect(handle).toHaveFocus()
    })
    expect(screen.getByText('Custom order')).toBeVisible()
  }
)

test('renumbering keys writes N down to 1 and its undo restores the previous overrides', async () => {
  const user = userEvent.setup()
  const order: ModelKeyRouteOrder = {
    ...initialOrder,
    custom: true,
    custom_scope: 'group',
    items: [
      { ...firstKey, priority_override: 3, effective_priority: 3 },
      { ...secondKey, priority_override: null, effective_priority: 0 },
      {
        ...firstKey,
        entry_id: '9007199254740997',
        key_name: 'Third',
        priority_override: 0,
        effective_priority: 0,
      },
    ],
  }
  const { post } = renderModelsPage({ order })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await user.click(
    await screen.findByRole('button', { name: 'Renumber Key priorities' })
  )
  // Complete list is renumbered N..1 so the visible order never changes.
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/order',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1',
        entry_ids: ['9007199254740993', '9007199254740995', '9007199254740997'],
        priority_changes: [
          { entry_id: '9007199254740995', priority: 2 },
          { entry_id: '9007199254740997', priority: 1 },
        ],
      },
      expect.anything()
    )
  )
  const undo = await screen.findByRole('button', { name: 'Undo' })
  // jsdom has no pointer capture; clicking the sonner action calls it.
  Object.defineProperty(HTMLElement.prototype, 'setPointerCapture', {
    configurable: true,
    value: () => undefined,
  })
  await user.click(undo)
  await waitFor(() =>
    expect(post).toHaveBeenLastCalledWith(
      '/api/channel/model_key_route/order',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v2',
        entry_ids: ['9007199254740993', '9007199254740995', '9007199254740997'],
        // Undo writes back the overrides the renumber replaced, null included.
        priority_changes: [
          { entry_id: '9007199254740995', priority: null },
          { entry_id: '9007199254740997', priority: 0 },
        ],
      },
      expect.anything()
    )
  )
})

test('renumbering keys numbers the full saved list even when a filter hides entries', async () => {
  const user = userEvent.setup()
  const order: ModelKeyRouteOrder = {
    ...initialOrder,
    custom: true,
    custom_scope: 'group',
    items: [firstKey, { ...secondKey, key_status: 2 }],
  }
  const { post } = renderModelsPage({ order })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  // The disabled filter hides Backup, yet the complete list is what gets numbered.
  await user.click(
    await screen.findByRole('button', { name: 'Renumber Key priorities' })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/order',
      expect.objectContaining({
        entry_ids: ['9007199254740993', '9007199254740995'],
        priority_changes: [
          { entry_id: '9007199254740993', priority: 2 },
          { entry_id: '9007199254740995', priority: 1 },
        ],
      }),
      expect.anything()
    )
  )
})

test('a rejected key renumber reports the conflict and refreshes the route', async () => {
  const user = userEvent.setup()
  const { get, post } = renderModelsPage({
    failSave: true,
    order: { ...initialOrder, custom: true, custom_scope: 'group' },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const readsBefore = get.mock.calls.filter(
    ([url]) => url === '/api/channel/model_key_route/order'
  ).length
  await user.click(
    await screen.findByRole('button', { name: 'Renumber Key priorities' })
  )
  expect(
    await screen.findByText('Key route changed. Refresh and try again.')
  ).toBeVisible()
  expect(post).toHaveBeenCalledTimes(1)
  await waitFor(() =>
    expect(
      get.mock.calls.filter(
        ([url]) => url === '/api/channel/model_key_route/order'
      ).length
    ).toBeGreaterThan(readsBefore)
  )
  expect(screen.queryByRole('button', { name: 'Undo' })).not.toBeInTheDocument()
})

test('renumbering channel priorities writes N down to 1 and its Undo restores the previous scope', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({
    priorityOrder: {
      ...priorityOrder,
      items: priorityOrder.items.map((item) => ({
        ...item,
        effective_priority: 0,
        group_priority: null,
        all_groups_priority: null,
      })),
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await screen.findByRole('region', { name: 'Model priority' })
  // The existing mock's restore branch clears overrides, so assert the exact
  // restore payload in both directions and verify the committed order.
  await user.click(
    screen.getByRole('button', { name: 'Renumber channel priorities' })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_priority/reorder',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-priority-v1',
        restore: [
          { id: 10, previous: null, priority: 4 },
          { id: 20, previous: null, priority: 3 },
          { id: 30, previous: null, priority: 2 },
          { id: 40, previous: null, priority: 1 },
        ],
      },
      expect.anything()
    )
  )
  expect(await screen.findByText('Channel priorities renumbered')).toBeVisible()
  expect(screen.queryByText('Model priorities saved')).not.toBeInTheDocument()
  const undo = await screen.findByRole('button', { name: 'Undo' })
  // jsdom has no pointer capture; clicking the sonner action calls it.
  Object.defineProperty(HTMLElement.prototype, 'setPointerCapture', {
    configurable: true,
    value: () => undefined,
  })
  await user.click(undo)
  await waitFor(() =>
    expect(post).toHaveBeenLastCalledWith(
      '/api/channel/model_priority/reorder',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-priority-v1-saved',
        restore: [
          { id: 10, previous: 4, priority: null },
          { id: 20, previous: 3, priority: null },
          { id: 30, previous: 2, priority: null },
          { id: 40, previous: 1, priority: null },
        ],
      },
      expect.anything()
    )
  )
  expect(
    await screen.findByText('Channel priority renumber undone')
  ).toBeVisible()
  expect(screen.queryByText('Model priorities saved')).not.toBeInTheDocument()
})

test('renumbering channel priorities follows the write permission', async () => {
  const user = userEvent.setup()
  renderModelsPage({ canWrite: false })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await screen.findByRole('region', { name: 'Model priority' })
  expect(
    await screen.findByRole('button', { name: 'Renumber channel priorities' })
  ).toBeDisabled()
})

test('renumbering is unavailable without write permission or while saving', async () => {
  const user = userEvent.setup()
  renderModelsPage({
    canWrite: false,
    order: { ...initialOrder, custom: true, custom_scope: 'group' },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  expect(
    await screen.findByRole('button', { name: 'Renumber Key priorities' })
  ).toBeDisabled()
})

test('fallback responses preserve the requested model scope', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({ routedModel: 'model-family' })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const handle = await screen.findByRole('button', {
    name: 'Reorder Key Backup',
  })
  fireEvent.keyDown(handle, { key: 'ArrowLeft' })
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/order',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1',
        entry_ids: ['9007199254740995', '9007199254740993'],
        priority_changes: [{ entry_id: '9007199254740995', priority: 10 }],
      },
      expect.anything()
    )
  )
  await waitFor(() => expect(handle).toBeEnabled())
  expect(screen.getByText('Custom order')).toBeVisible()
})

test('failed saves report the conflict and restore server order', async () => {
  const user = userEvent.setup()
  const { get, releaseSave } = renderModelsPage({
    failSave: true,
    holdSave: true,
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const handle = await screen.findByRole('button', {
    name: 'Reorder Key Backup',
  })
  fireEvent.keyDown(handle, { key: 'ArrowUp' })
  const list = screen.getByRole('list', { name: 'Keys for model-alpha' })
  await waitFor(() =>
    expect(
      within(within(list).getAllByRole('listitem')[0]).getByText('Backup')
    ).toBeVisible()
  )
  await act(async () => releaseSave())
  expect(
    await screen.findByText('Key route changed. Refresh and try again.')
  ).toBeVisible()
  await waitFor(() => {
    expect(
      get.mock.calls.filter(
        ([url, config]) =>
          url === '/api/channel/model_key_route/order' &&
          (config?.params as { model?: string } | undefined)?.model ===
            'model-alpha'
      )
    ).toHaveLength(2)
    const keys = within(list).getAllByRole('listitem')
    expect(within(keys[0]).getByText('Primary')).toBeVisible()
    expect(within(keys[1]).getByText('Backup')).toBeVisible()
  })
  expect(screen.queryByText('Custom order')).not.toBeInTheDocument()
})

test('the supplier filter narrows cards to one vendor and defaults to All', async () => {
  const user = userEvent.setup()
  renderModelsPage()
  const count = await screen.findByText('2 / 2 models')
  const supplier = screen.getByRole('combobox', { name: 'Supplier' })
  expect(supplier).toHaveTextContent('All')
  await waitFor(() => expect(supplier).toBeEnabled())
  await user.click(supplier)
  expect(
    screen.getAllByRole('option').map((option) => option.textContent?.trim())
  ).toEqual(['All', 'Acme Labs', 'Other Supplier'])
  await user.click(screen.getByRole('option', { name: 'Acme Labs' }))
  expect(count).toHaveTextContent('1 / 2 models')
  expect(screen.getByRole('heading', { name: 'model-alpha' })).toBeVisible()
  expect(
    screen.queryByRole('heading', { name: 'model-beta' })
  ).not.toBeInTheDocument()
  await user.click(supplier)
  await user.click(screen.getByRole('option', { name: 'All' }))
  expect(count).toHaveTextContent('2 / 2 models')
  expect(screen.getByRole('heading', { name: 'model-beta' })).toBeVisible()
})

test('the supplier filter lists only current-model suppliers by name and uses Other for missing or stale assignments', async () => {
  const user = userEvent.setup()
  renderModelsPage({
    vendors: [{ id: 3, name: 'Zulu Labs' }, ...vendors],
    models: [
      { ...catalog[0], vendor_id: 1 },
      { ...catalog[1], model: 'model-zulu', vendor_id: 3 },
      { ...catalog[1], model: 'model-unassigned', vendor_id: 0 },
      { ...catalog[1], model: 'model-stale-vendor', vendor_id: 999 },
    ],
  })
  const supplier = await screen.findByRole('combobox', { name: 'Supplier' })
  await waitFor(() => expect(supplier).toBeEnabled())
  await user.click(supplier)
  expect(
    screen.getAllByRole('option').map((option) => option.textContent?.trim())
  ).toEqual(['All', 'Acme Labs', 'Zulu Labs', 'Other'])
  expect(
    screen.queryByRole('option', { name: 'Other Supplier' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('option', { name: 'Other' }))
  expect(screen.getByText('2 / 4 models')).toBeVisible()
  expect(
    screen.getByRole('heading', { name: 'model-unassigned' })
  ).toBeVisible()
  expect(
    screen.getByRole('heading', { name: 'model-stale-vendor' })
  ).toBeVisible()
  expect(
    screen.queryByRole('heading', { name: 'model-alpha' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('heading', { name: 'model-zulu' })
  ).not.toBeInTheDocument()
})

test('changing groups refreshes supplier candidates and resets a stale supplier selection to All', async () => {
  const user = userEvent.setup()
  renderModelsPage({
    models: [
      { ...catalog[0], groups: ['default'], vendor_id: 1 },
      { ...catalog[1], groups: ['default'], vendor_id: 2 },
      {
        ...catalog[1],
        model: 'premium-unassigned',
        groups: ['premium'],
        vendor_id: 0,
      },
      {
        ...catalog[1],
        model: 'premium-stale',
        groups: ['premium'],
        vendor_id: 999,
      },
    ],
  })
  const supplier = await screen.findByRole('combobox', { name: 'Supplier' })
  const group = screen.getByRole('combobox', { name: 'Group' })
  await waitFor(() => expect(supplier).toBeEnabled())
  await user.click(supplier)
  await user.click(screen.getByRole('option', { name: 'Acme Labs' }))
  expect(screen.getByText('1 / 4 models')).toBeVisible()
  await user.click(group)
  await user.click(screen.getByRole('option', { name: 'premium' }))
  expect(supplier).toHaveTextContent('All')
  expect(screen.getByText('2 / 4 models')).toBeVisible()
  expect(
    screen.getByRole('heading', { name: 'premium-unassigned' })
  ).toBeVisible()
  expect(screen.getByRole('heading', { name: 'premium-stale' })).toBeVisible()
  await user.click(supplier)
  expect(
    screen.getAllByRole('option').map((option) => option.textContent?.trim())
  ).toEqual(['All', 'Other'])
  await user.click(screen.getByRole('option', { name: 'Other' }))
  await user.click(group)
  await user.click(screen.getByRole('option', { name: 'default' }))
  expect(supplier).toHaveTextContent('All')
  expect(screen.getByText('2 / 4 models')).toBeVisible()
  expect(screen.getByRole('heading', { name: 'model-alpha' })).toBeVisible()
  expect(screen.getByRole('heading', { name: 'model-beta' })).toBeVisible()
  await user.click(supplier)
  expect(
    screen.getAllByRole('option').map((option) => option.textContent?.trim())
  ).toEqual(['All', 'Acme Labs', 'Other Supplier'])
  await user.click(screen.getByRole('option', { name: 'All' }))
})

test.each(['refetch error', 'pending Retry'] as const)(
  'a supplier invalidated by a group change stays All after returning during %s',
  async (phase) => {
    const user = userEvent.setup()
    const fixture = renderModelsPage({
      models: [
        { ...catalog[0], groups: ['default'] },
        catalog[1],
        {
          ...catalog[1],
          model: 'premium-unassigned',
          groups: ['premium'],
          vendor_id: 0,
        },
      ],
    })
    try {
      const supplier = await screen.findByRole('combobox', {
        name: 'Supplier',
      })
      const group = screen.getByRole('combobox', { name: 'Group' })
      await waitFor(() => expect(supplier).toBeEnabled())
      await user.click(supplier)
      await user.click(screen.getByRole('option', { name: 'Acme Labs' }))
      expect(screen.getByText('1 / 3 models')).toBeVisible()

      // Refetch the real query after its first complete catalog succeeded.
      fixture.failVendorPages()
      await act(async () => {
        await fixture.client.invalidateQueries({ queryKey: ['vendors'] })
      })
      expect(await screen.findByText('Supplier page failed')).toBeVisible()
      expect(supplier).toBeDisabled()
      expect(supplier).toHaveTextContent('Acme Labs')
      expect(screen.getByRole('heading', { name: 'model-alpha' })).toBeVisible()
      expect(
        screen.queryByRole('heading', { name: 'model-beta' })
      ).not.toBeInTheDocument()
      if (phase === 'pending Retry') {
        fixture.holdVendorReads()
        fixture.allowVendorPages()
        await user.click(screen.getByRole('button', { name: 'Retry' }))
        await waitFor(() =>
          expect(fixture.client.isFetching({ queryKey: ['vendors'] })).toBe(1)
        )
      }

      await user.click(group)
      await user.click(screen.getByRole('option', { name: 'premium' }))
      expect(supplier).toHaveTextContent('All')
      expect(screen.getByText('1 / 3 models')).toBeVisible()
      expect(
        screen.getByRole('heading', { name: 'premium-unassigned' })
      ).toBeVisible()
      await user.click(group)
      await user.click(screen.getByRole('option', { name: 'default' }))
      expect(supplier).toHaveTextContent('All')
      expect(supplier).toBeDisabled()
      expect(screen.getByText('2 / 3 models')).toBeVisible()
      expect(screen.getByRole('heading', { name: 'model-alpha' })).toBeVisible()
      expect(screen.getByRole('heading', { name: 'model-beta' })).toBeVisible()

      if (phase === 'refetch error') {
        fixture.allowVendorPages()
        await user.click(screen.getByRole('button', { name: 'Retry' }))
      } else {
        await act(async () => fixture.releaseVendorReads())
      }
      await waitFor(() => expect(supplier).toBeEnabled())
      expect(screen.queryByText('Supplier page failed')).not.toBeInTheDocument()
      expect(supplier).toHaveTextContent('All')
      expect(screen.getByText('2 / 3 models')).toBeVisible()
      await user.click(supplier)
      await user.click(screen.getByRole('option', { name: 'Acme Labs' }))
      expect(screen.getByText('1 / 3 models')).toBeVisible()
    } finally {
      await act(async () => fixture.releaseVendorReads())
    }
  }
)

test('a valid Other selection survives group changes during a failed supplier refresh and Retry', async () => {
  const user = userEvent.setup()
  const fixture = renderModelsPage({
    models: [
      { ...catalog[0], groups: ['default'], vendor_id: 0 },
      catalog[1],
      {
        ...catalog[1],
        model: 'premium-unassigned',
        groups: ['premium'],
        vendor_id: 999,
      },
    ],
  })
  const supplier = await screen.findByRole('combobox', { name: 'Supplier' })
  const group = screen.getByRole('combobox', { name: 'Group' })
  await waitFor(() => expect(supplier).toBeEnabled())
  await user.click(supplier)
  await user.click(screen.getByRole('option', { name: 'Other' }))
  expect(screen.getByText('1 / 3 models')).toBeVisible()
  fixture.failVendorPages()
  await act(async () => {
    await fixture.client.invalidateQueries({ queryKey: ['vendors'] })
  })
  expect(await screen.findByText('Supplier page failed')).toBeVisible()
  expect(supplier).toBeDisabled()
  for (const scope of ['premium', 'default']) {
    await user.click(group)
    await user.click(screen.getByRole('option', { name: scope }))
    expect(supplier).toHaveTextContent('Other')
    expect(screen.getByText('1 / 3 models')).toBeVisible()
    expect(
      screen.getByRole('heading', {
        name: scope === 'premium' ? 'premium-unassigned' : 'model-alpha',
      })
    ).toBeVisible()
    expect(
      screen.queryByRole('heading', { name: 'model-beta' })
    ).not.toBeInTheDocument()
  }
  fixture.allowVendorPages()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() => expect(supplier).toBeEnabled())
  expect(supplier).toHaveTextContent('Other')
  expect(screen.queryByText('Supplier page failed')).not.toBeInTheDocument()
  expect(screen.getByText('1 / 3 models')).toBeVisible()
})

test('an empty supplier catalog still filters unassigned and unknown IDs through Other', async () => {
  const user = userEvent.setup()
  renderModelsPage({
    vendors: [],
    models: [{ ...catalog[0], vendor_id: 0 }, catalog[1]],
  })
  const supplier = await screen.findByRole('combobox', { name: 'Supplier' })
  await waitFor(() => expect(supplier).toBeEnabled())
  await user.click(supplier)
  expect(
    screen.getAllByRole('option').map((option) => option.textContent?.trim())
  ).toEqual(['All', 'Other'])
  await user.click(screen.getByRole('option', { name: 'Other' }))
  expect(screen.getByText('2 / 2 models')).toBeVisible()
  expect(screen.getByRole('heading', { name: 'model-alpha' })).toBeVisible()
  expect(screen.getByRole('heading', { name: 'model-beta' })).toBeVisible()
})

test('the supplier filter combines with search and the group selector', async () => {
  const user = userEvent.setup()
  renderModelsPage({
    models: [
      { ...catalog[0], vendor_id: 1 },
      { ...catalog[1], vendor_id: 1 },
      { ...catalog[1], model: 'model-gamma', vendor_id: 2 },
    ],
  })
  const count = await screen.findByText('3 / 3 models')
  const supplier = screen.getByRole('combobox', { name: 'Supplier' })
  await waitFor(() => expect(supplier).toBeEnabled())
  await user.click(supplier)
  await user.click(screen.getByRole('option', { name: 'Acme Labs' }))
  expect(count).toHaveTextContent('2 / 3 models')
  await user.type(screen.getByRole('searchbox'), 'beta')
  expect(count).toHaveTextContent('1 / 3 models')
  expect(screen.getByRole('heading', { name: 'model-beta' })).toBeVisible()
  // A model of another supplier does not appear under this filter.
  await user.clear(screen.getByRole('searchbox'))
  await user.type(screen.getByRole('searchbox'), 'gamma')
  expect(count).toHaveTextContent('0 / 3 models')
  expect(screen.getByText('No model found.')).toBeVisible()
})

test('a Key card opens the channel editor for its channel, not for a drag', async () => {
  const user = userEvent.setup()
  const { get, post } = renderModelsPage()
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  const [firstCard, secondCard] = within(list).getAllByRole('listitem')
  expect(firstCard.tagName).toBe('LI')
  expect(firstCard).not.toHaveAttribute('role')
  expect(firstCard).not.toHaveAttribute('tabindex')
  const edit = within(firstCard).getByRole('button', {
    name: 'Edit Channel: Channel One · Primary',
  })
  const editRouting = within(firstCard).getByRole('button', {
    name: 'Edit routing for Key Primary',
  })
  const handle = within(firstCard).getByRole('button', {
    name: 'Reorder Key Primary',
  })
  expect(edit.tagName).toBe('BUTTON')
  expect(edit).toHaveAttribute('type', 'button')
  expect(edit).toHaveAttribute('aria-haspopup', 'dialog')
  expect(edit).toHaveClass('absolute', 'inset-0', 'size-full')
  expect(editRouting).not.toHaveAttribute('aria-haspopup')
  expect(edit).not.toContainElement(handle)
  expect(handle).not.toContainElement(edit)
  expect(within(firstCard).getAllByRole('button')).toEqual([
    edit,
    editRouting,
    handle,
  ])
  expect(edit.querySelector('button, a, input, [tabindex]')).toBeNull()

  // The drag handle keeps its own behaviour and never opens the editor.
  // A click is dispatched directly because the gesture itself needs pointer
  // capture, which jsdom does not implement.
  fireEvent.click(
    within(secondCard).getByRole('button', { name: 'Reorder Key Backup' })
  )
  expect(get).not.toHaveBeenCalledWith('/api/channel/2', expect.anything())

  // The card-wide native button opens the shared editor for that channel.
  await user.click(
    within(secondCard).getByRole('button', {
      name: 'Edit Channel: Channel Two · Backup',
    })
  )
  const editor = await screen.findByRole('dialog', { name: 'Edit Channel' })
  expect(get).toHaveBeenCalledWith('/api/channel/2', expect.anything())
  expect(
    await within(editor).findByRole('button', { name: 'Update Channel' })
  ).toBeVisible()
  expect(post).not.toHaveBeenCalled()

  // Escape closes it and the routing order is still there.
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Channel' })
    ).not.toBeInTheDocument()
  )
  expect(
    screen.getByRole('list', { name: 'Keys for model-alpha' })
  ).toBeVisible()

  // Enter on the focused card control opens the same editor.
  act(() => edit.focus())
  await user.keyboard('{Enter}')
  const otherEditor = await screen.findByRole('dialog', {
    name: 'Edit Channel',
  })
  expect(
    await within(otherEditor).findByRole('button', { name: 'Update Channel' })
  ).toBeVisible()
  expect(get).toHaveBeenCalledWith('/api/channel/1', expect.anything())
})

test('an identity-only Key card edits the loaded channel instead of creating a new one', async () => {
  const user = userEvent.setup()
  const { get, post } = renderModelsPage()
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await user.click(
    await screen.findByRole('button', {
      name: 'Edit Channel: Channel Two · Backup',
    })
  )
  const editor = await screen.findByRole('dialog', { name: 'Edit Channel' })
  const name = await within(editor).findByDisplayValue('Edited Channel 2')
  await user.clear(name)
  await user.type(name, 'Updated from routing')
  await user.click(
    within(editor).getByRole('button', { name: 'Update Channel' })
  )
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/channel/',
      expect.objectContaining({ id: 2, name: 'Updated from routing' }),
      expect.anything()
    )
  )
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Channel' })
    ).not.toBeInTheDocument()
  )
  expect(post).not.toHaveBeenCalled()
  expect(get).toHaveBeenCalledWith('/api/channel/2', expect.anything())
  expect(
    screen.getByRole('list', { name: 'Keys for model-alpha' })
  ).toBeVisible()
})

test('the drag handle never opens the channel editor', async () => {
  // The pointer gesture itself needs pointer capture, which jsdom does not
  // implement; this covers the click that ends a press on the handle.
  const user = userEvent.setup()
  const { get, post } = renderModelsPage()
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  const [firstCard, secondCard] = within(list).getAllByRole('listitem')
  for (const card of [firstCard, secondCard]) {
    const handle = within(card).getByRole('button', { name: /Reorder Key/ })
    fireEvent.click(handle)
    act(() => handle.focus())
    await user.keyboard('{Enter} ')
  }
  expect(
    screen.queryByRole('dialog', { name: 'Edit Channel' })
  ).not.toBeInTheDocument()
  expect(
    get.mock.calls.some(([url]) => /^\/api\/channel\/\d+$/.test(String(url)))
  ).toBe(false)
  expect(post).not.toHaveBeenCalled()
})

test('a card without channel edit permission is not a button', async () => {
  const user = userEvent.setup()
  renderModelsPage({ canWrite: false })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  const [firstCard] = within(list).getAllByRole('listitem')
  expect(firstCard).not.toHaveAttribute('role')
  expect(firstCard).not.toHaveAttribute('tabindex')
  expect(
    within(firstCard).queryByRole('button', { name: /Edit Channel/ })
  ).not.toBeInTheDocument()
  expect(
    within(firstCard).queryByRole('button', { name: /Edit routing/ })
  ).not.toBeInTheDocument()
  await user.click(within(firstCard).getByText('Channel One'))
  expect(
    screen.queryByRole('dialog', { name: 'Edit Channel' })
  ).not.toBeInTheDocument()
})

test('search and concrete group selection update filtered and total model counts', async () => {
  const user = userEvent.setup()
  const { get } = renderModelsPage()
  const search = await screen.findByRole('searchbox', {
    name: 'Search models...',
  })
  const count = screen.getByText('2 / 2 models')
  expect(count).toHaveAttribute('role', 'status')
  await user.type(search, 'BETA')
  expect(count).toHaveTextContent('1 / 2 models')
  expect(
    screen.queryByRole('heading', { name: 'model-alpha' })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('heading', { name: 'model-beta' })).toBeVisible()
  await user.type(search, '-missing')
  expect(screen.getByText('No model found.')).toBeVisible()
  expect(count).toHaveTextContent('0 / 2 models')
  await user.clear(search)
  expect(count).toHaveTextContent('2 / 2 models')
  await user.click(screen.getByRole('combobox', { name: 'Group' }))
  expect(
    screen.getAllByRole('option').map((option) => option.textContent?.trim())
  ).toEqual(['All Groups', 'default', 'premium'])
  await user.click(screen.getByRole('option', { name: 'premium' }))
  expect(count).toHaveTextContent('1 / 2 models')
  expect(screen.getByRole('heading', { name: 'model-alpha' })).toBeVisible()
  expect(
    screen.queryByRole('heading', { name: 'model-beta' })
  ).not.toBeInTheDocument()
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await screen.findByText('Primary')
  expect(get).toHaveBeenCalledWith(
    '/api/channel/model_key_route/order',
    expect.objectContaining({
      params: { model: 'model-alpha', group: 'premium' },
    })
  )
})

test('a refreshed catalog removes a deleted group from both routing selectors and cancels its pending read', async () => {
  const user = userEvent.setup()
  const fixture = renderModelsPage({
    models: [
      {
        ...catalog[0],
        groups: ['default', 'premium'],
        override_scopes: ['premium', ''],
      },
    ],
    holdReads: true,
  })
  const group = await screen.findByRole('combobox', { name: 'Group' })
  await user.click(group)
  await user.click(screen.getByRole('option', { name: 'premium' }))
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  let obsoleteSignal: AbortSignal | undefined
  await waitFor(() => {
    const request = fixture.get.mock.calls.find(([url, config]) => {
      return (
        url === '/api/channel/model_key_route/order' &&
        (config?.params as { group?: string })?.group === 'premium'
      )
    })
    obsoleteSignal = request?.[1]?.signal as AbortSignal | undefined
    expect(obsoleteSignal).toBeDefined()
  })
  fixture.setCatalog([
    { ...catalog[0], groups: ['default'], override_scopes: [''] },
  ])
  await act(async () => {
    await fixture.client.invalidateQueries({
      queryKey: modelChannelPriorityQueryKeys.models({
        userId: 7,
        role: 90,
        canRead: true,
        canWrite: true,
      }),
    })
  })
  await waitFor(() => expect(group).toHaveTextContent('default'))
  await waitFor(() => expect(obsoleteSignal?.aborted).toBe(true))
  await act(async () => fixture.releaseReads())
  await user.click(group)
  expect(
    screen.getAllByRole('option').map((option) => option.textContent?.trim())
  ).toEqual(['All Groups', 'default'])
  await user.click(screen.getByRole('option', { name: 'All Groups' }))
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const scope = await screen.findByRole('combobox', { name: 'Scope' })
  await user.click(scope)
  expect(
    screen.getAllByRole('option').map((option) => option.textContent?.trim())
  ).toEqual(['All Groups', 'default'])
  await user.click(screen.getByRole('option', { name: 'default' }))
  expect(fixture.post).not.toHaveBeenCalled()
})

test.each([
  ['en', '2 / 1,234 models'],
  ['zhCN', '2 / 1,234 个模型'],
  ['zhTW', '2 / 1,234 個模型'],
  ['fr', '2 / 1\u202f234 modèles'],
  ['ru', 'моделей: 2 / 1\u00a0234'],
  ['ja', '2 / 1,234 モデル'],
  ['vi', '2 / 1.234 mô hình'],
  ['invalid_locale', '2 / 1,234 models'],
])(
  'model counts follow a language change to %s',
  async (language, expected) => {
    const i18n = createInstance()
    await i18n.init({
      lng: 'en',
      fallbackLng: 'en',
      initAsync: false,
      interpolation: { escapeValue: false },
      resources: {
        en: enLocale,
        zhCN: zhLocale,
        zhTW: zhTwLocale,
        fr: frLocale,
        ru: ruLocale,
        ja: jaLocale,
        vi: viLocale,
      },
    })
    // A four-digit catalog with only two visible cards exercises number grouping
    // without mounting or fetching routes for thousands of filtered-out models.
    renderModelsPage({
      i18n,
      models: [
        ...catalog,
        ...Array.from({ length: 1232 }, (_, index) => ({
          model: `retired-model-${index}`,
          channel_count: 0,
          groups: [],
          override_scopes: [],
          vendor_id: 0,
        })),
      ],
    })
    const count = await screen.findByText('2 / 1,234 models')
    await act(async () => {
      await i18n.changeLanguage(language)
    })
    expect(count.textContent).toBe(expected)
  }
)

test('Apply to global confirms against the source group preview and writes once', async () => {
  const user = userEvent.setup()
  const { get, post, appliedGlobals } = renderModelsPage({
    order: {
      ...initialOrder,
      custom: true,
      custom_scope: 'group',
      items: [secondKey, firstKey],
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const apply = await screen.findByRole('button', { name: 'Apply to global' })
  await user.click(apply)
  expect(post).not.toHaveBeenCalled()
  const dialog = within(await screen.findByRole('alertdialog'))
  await waitFor(() =>
    expect(
      dialog.getByRole('button', { name: 'Apply to global' })
    ).toBeEnabled()
  )
  expect(get).toHaveBeenCalledWith(
    '/api/channel/model_key_route/order',
    expect.objectContaining({
      params: {
        model: 'model-alpha',
        group: 'default',
        global_preview: 'true',
      },
    })
  )
  await user.click(dialog.getByRole('button', { name: 'Apply to global' }))
  await waitFor(() => expect(appliedGlobals).toHaveLength(1))
  expect(appliedGlobals[0]).toEqual({
    model: 'model-alpha',
    group: 'default',
    revision: 'alpha-default-v1',
    global_revision: 'global-alpha-default-v1',
  })
  expect(post).toHaveBeenCalledWith(
    '/api/channel/model_key_route/apply_global',
    {
      model: 'model-alpha',
      group: 'default',
      revision: 'alpha-default-v1',
      global_revision: 'global-alpha-default-v1',
    },
    expect.anything()
  )
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  // A second confirmation is never sent for the same view.
  expect(appliedGlobals).toHaveLength(1)
})

test('Apply to global stays closed and is disabled without channel write', async () => {
  const user = userEvent.setup()
  const { post, appliedGlobals } = renderModelsPage({ canWrite: false })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const apply = await screen.findByRole('button', { name: 'Apply to global' })
  expect(apply).toBeDisabled()
  await user.click(apply)
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(post).not.toHaveBeenCalled()
  expect(appliedGlobals).toHaveLength(0)
})

test('Apply to global refuses a preview carried by another revision', async () => {
  const user = userEvent.setup()
  const { appliedGlobals } = renderModelsPage({
    globalPreviewRevision: 'alpha-default-other',
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await user.click(
    await screen.findByRole('button', { name: 'Apply to global' })
  )
  const dialog = within(await screen.findByRole('alertdialog'))
  await waitFor(() =>
    expect(
      dialog.getByText('Key route changed. Refresh and try again.')
    ).toBeVisible()
  )
  expect(dialog.getByRole('button', { name: 'Apply to global' })).toBeDisabled()
  expect(appliedGlobals).toHaveLength(0)
})

test('confirmed reset replaces custom order without collapsing the card', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({
    order: {
      ...initialOrder,
      custom: true,
      custom_scope: 'group',
      items: [secondKey, firstKey],
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const collapse = screen.getByRole('button', {
    name: 'Collapse Keys for model-alpha',
  })
  const reset = await screen.findByRole('button', { name: 'Reset' })
  expect(collapse).not.toContainElement(reset)
  await user.click(reset)
  expect(collapse).toHaveAttribute('aria-expanded', 'true')
  expect(post).not.toHaveBeenCalled()
  const dialog = within(await screen.findByRole('alertdialog'))
  await user.click(dialog.getByRole('button', { name: 'Reset' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/reset',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1',
      },
      expect.anything()
    )
  )
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(within(collapse).getByText('Channel priority')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Reset' })
  ).not.toBeInTheDocument()
  const list = screen.getByRole('list', { name: 'Keys for model-alpha' })
  expect(
    within(within(list).getAllByRole('listitem')[0]).getByText('Primary')
  ).toBeVisible()
})

test('Reset on a collapsed header opens confirmation without a stale order read', async () => {
  const user = userEvent.setup()
  const { get, post } = renderModelsPage({
    order: { ...initialOrder, custom: true, custom_scope: 'group' },
  })
  const trigger = await screen.findByRole('button', {
    name: 'Expand Keys for model-alpha',
  })
  await user.click(trigger)
  await screen.findByRole('list', { name: 'Keys for model-alpha' })
  await user.click(trigger)
  await user.click(screen.getByRole('button', { name: 'Reset' }))
  const confirmation = await screen.findByRole('alertdialog')
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  expect(
    screen.queryByRole('list', { name: 'Keys for model-alpha', hidden: true })
  ).not.toBeInTheDocument()
  expect(post).not.toHaveBeenCalled()
  await user.click(within(confirmation).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(confirmation).not.toBeInTheDocument())
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  // A collapsed card must not poll or refetch on its own.
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(1)
})

test('read-only cards preserve status and concurrency', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({
    canWrite: false,
    order: {
      ...initialOrder,
      custom: true,
      custom_scope: 'group',
      items: [
        {
          ...firstKey,
          channel_status: 2,
          key_status: 3,
          key_name: '',
          concurrency_current: null,
          new: true,
        },
        { ...secondKey, concurrency_limit: 0 },
      ],
    },
  })
  await user.click(
    await screen.findByRole('switch', { name: 'Show disabled Keys' })
  )
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  expect(await screen.findByText('Key #1')).toBeVisible()
  const keys = screen.getByRole('list', { name: 'Keys for model-alpha' })
  expect(within(keys).getByText('Channel disabled')).toBeVisible()
  expect(within(keys).getByText('Key auto-disabled')).toBeVisible()
  expect(screen.getByText('New')).toBeVisible()
  expect(screen.getByText('Unknown/5')).toBeVisible()
  expect(screen.getByText('0/∞')).toBeVisible()
  const handle = screen.getByRole('button', { name: 'Reorder Key Key #1' })
  expect(handle).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Reset' })).toBeDisabled()
  fireEvent.keyDown(handle, { key: 'ArrowRight' })
  expect(post).not.toHaveBeenCalled()
})

test('routing cards mark an inherited Key shared and never show an unknown limit as unlimited', async () => {
  const user = userEvent.setup()
  renderModelsPage({
    order: {
      ...initialOrder,
      items: [
        {
          ...firstKey,
          concurrency_current: 2,
          concurrency_limit: 10,
          concurrency_limit_known: true,
          concurrency_pool: 'shared',
        },
        {
          ...secondKey,
          concurrency_current: null,
          concurrency_limit: 0,
          concurrency_limit_known: false,
          concurrency_pool: 'key',
        },
      ],
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const keys = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  const cards = within(keys).getAllByRole('listitem')
  expect(within(cards[0]).getByText('2/10')).toBeVisible()
  expect(within(cards[0]).getByText('Shared pool')).toBeVisible()
  expect(within(cards[1]).getByText('Unknown/Unknown')).toBeVisible()
  expect(within(cards[1]).queryByText('Shared pool')).toBeNull()
})

test('an uncapped Key card shows its count against an open cap, and Unknown when no count is available', async () => {
  const user = userEvent.setup()
  renderModelsPage({
    order: {
      ...initialOrder,
      items: [
        {
          ...firstKey,
          concurrency_current: 3,
          concurrency_limit: 0,
          concurrency_limit_known: true,
          concurrency_pool: 'unlimited',
        },
        {
          ...secondKey,
          concurrency_current: null,
          concurrency_limit: 0,
          concurrency_limit_known: true,
          concurrency_pool: 'unlimited',
        },
      ],
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const keys = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  const cards = within(keys).getAllByRole('listitem')
  expect(within(cards[0]).getByText('3/∞')).toBeVisible()
  expect(within(cards[1]).getByText('Unknown/∞')).toBeVisible()
})
test('model Key routing overrides preserve explicit zero, blank inheritance, cancel and stable entry identity', async () => {
  const user = userEvent.setup()
  const order: ModelKeyRouteOrder = {
    ...initialOrder,
    items: [
      {
        ...firstKey,
        entry_priority: 5,
        entry_weight: 2,
        priority_override: 5,
        weight_override: 2,
        effective_priority: 5,
        effective_weight: 2,
      },
      secondKey,
    ],
  }
  const { post } = renderModelsPage({ order })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  const row = within(list).getAllByRole('listitem')[0] as HTMLElement
  await user.click(
    within(row).getByRole('button', { name: 'Edit routing for Key Primary' })
  )
  let editor = await screen.findByRole('dialog', {
    name: 'Edit Model Key routing',
  })
  let priority = within(editor).getByRole('textbox', { name: 'Key priority' })
  let weight = within(editor).getByRole('textbox', { name: 'Key weight' })
  expect(priority).toHaveValue('5')
  expect(weight).toHaveValue('2')
  await user.clear(priority)
  await user.type(priority, '99')
  await user.click(within(editor).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Model Key routing' })
    ).not.toBeInTheDocument()
  )
  expect(post).not.toHaveBeenCalled()

  await user.click(
    within(row).getByRole('button', { name: 'Edit routing for Key Primary' })
  )
  editor = await screen.findByRole('dialog', { name: 'Edit Model Key routing' })
  priority = within(editor).getByRole('textbox', { name: 'Key priority' })
  weight = within(editor).getByRole('textbox', { name: 'Key weight' })
  await user.clear(priority)
  await user.type(priority, '0')
  await user.clear(weight)
  await user.type(weight, '0')
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/settings',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1',
        entry_id: '9007199254740993',
        priority: 0,
        weight: 0,
      },
      expect.anything()
    )
  )
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Model Key routing' })
    ).not.toBeInTheDocument()
  )
  expect(within(row).getByText('Key priority: 5')).toBeVisible()
  expect(within(row).getByText('Key weight: 2')).toBeVisible()
  expect(within(row).getByText('Effective priority: 0')).toBeVisible()
  expect(within(row).getByText('Effective weight: 0')).toBeVisible()
  expect(within(row).getByText('Channel priority: 20')).toBeVisible()
  fireEvent.keyDown(
    within(list).getByRole('button', { name: 'Reorder Key Primary' }),
    { key: 'ArrowRight' }
  )
  await waitFor(() =>
    expect(post).toHaveBeenLastCalledWith(
      '/api/channel/model_key_route/order',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1-settings',
        entry_ids: ['9007199254740995', '9007199254740993'],
        priority_changes: [{ entry_id: '9007199254740993', priority: -10 }],
      },
      expect.anything()
    )
  )
  await waitFor(() =>
    expect(within(row).getByText('Effective priority: -10')).toBeVisible()
  )
  expect(within(row).getByText('Effective weight: 0')).toBeVisible()

  await user.click(
    within(row).getByRole('button', { name: 'Edit routing for Key Primary' })
  )
  editor = await screen.findByRole('dialog', { name: 'Edit Model Key routing' })
  priority = within(editor).getByRole('textbox', { name: 'Key priority' })
  weight = within(editor).getByRole('textbox', { name: 'Key weight' })
  await user.clear(priority)
  await user.clear(weight)
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenLastCalledWith(
      '/api/channel/model_key_route/settings',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v2',
        entry_id: '9007199254740993',
        priority: null,
        weight: null,
      },
      expect.anything()
    )
  )
})

test('the card weight input saves the effective weight on blur and Enter without opening the channel editor', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage()
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  const row = within(list).getAllByRole('listitem')[0] as HTMLElement
  const weight = within(row).getByRole('spinbutton', {
    name: 'Weight for Key Primary',
  })
  expect(weight).toHaveValue(1)
  await user.clear(weight)
  await user.type(weight, '4')
  await user.tab()
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/settings/batch',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1',
        entry_ids: ['9007199254740993'],
        priority: null,
        weight: 4,
      },
      expect.anything()
    )
  )
  // The empty intermediate state must stay editable, then Enter commits.
  await waitFor(() =>
    expect(
      within(row).getByRole('spinbutton', { name: 'Weight for Key Primary' })
    ).toHaveValue(4)
  )
  const refreshed = within(row).getByRole('spinbutton', {
    name: 'Weight for Key Primary',
  })
  await user.clear(refreshed)
  await user.type(refreshed, '0')
  await user.keyboard('{Enter}')
  await waitFor(() =>
    expect(post).toHaveBeenLastCalledWith(
      '/api/channel/model_key_route/settings/batch',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1-batch',
        entry_ids: ['9007199254740993'],
        priority: null,
        weight: 0,
      },
      expect.anything()
    )
  )
  expect(
    screen.queryByRole('dialog', { name: 'Edit Model Key routing' })
  ).not.toBeInTheDocument()
})

test('selecting Keys exposes one bulk priority toolbar and applies the shared priority', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage()
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  expect(screen.queryByRole('toolbar')).not.toBeInTheDocument()
  const [first, second] = within(list).getAllByRole('listitem')
  await user.click(
    within(first as HTMLElement).getByRole('checkbox', {
      name: 'Select Key Primary',
    })
  )
  const toolbar = screen.getByRole('toolbar', { name: 'Selected Keys' })
  expect(within(toolbar).getByText('1 selected')).toBeVisible()
  await user.click(
    within(second as HTMLElement).getByRole('checkbox', {
      name: 'Select Key Backup',
    })
  )
  expect(within(toolbar).getByText('2 selected')).toBeVisible()
  const priority = within(toolbar).getByRole('spinbutton', {
    name: 'Batch priority',
  })
  await user.type(priority, '7')
  await user.click(
    within(toolbar).getByRole('button', { name: 'Set same priority' })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/settings/batch',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1',
        entry_ids: ['9007199254740993', '9007199254740995'],
        priority: 7,
        weight: null,
      },
      expect.anything()
    )
  )
  // Both Keys must now render in the same visible tier.
  await waitFor(() =>
    expect(
      within(list)
        .getAllByText('7')
        .some((node) => node.hasAttribute('data-key-route-tier'))
    ).toBe(true)
  )
  await user.click(within(toolbar).getByRole('button', { name: 'Select all' }))
  expect(
    within(toolbar).getByRole('button', { name: 'Select all' })
  ).toBeDisabled()
  await user.click(
    within(toolbar).getByRole('button', { name: 'Clear selection' })
  )
  expect(screen.queryByRole('toolbar')).not.toBeInTheDocument()
})

test('dragging a Key into a lower tier saves the order and the matching priority', async () => {
  const user = userEvent.setup()
  const high: ModelKeyRouteItem = {
    ...firstKey,
    priority_override: 20,
    effective_priority: 20,
  }
  const low: ModelKeyRouteItem = {
    ...secondKey,
    priority_override: 10,
    effective_priority: 10,
  }
  const { post } = renderModelsPage({
    order: {
      ...initialOrder,
      custom: true,
      custom_scope: 'group',
      items: [high, low],
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  class KeyRoutePointerEvent extends MouseEvent {
    pointerId: number
    constructor(type: string, init: PointerEventInit) {
      super(type, init)
      this.pointerId = init.pointerId ?? 1
    }
  }
  vi.stubGlobal('PointerEvent', KeyRoutePointerEvent)
  for (const method of [
    'setPointerCapture',
    'releasePointerCapture',
    'hasPointerCapture',
  ]) {
    Object.defineProperty(list, method, {
      configurable: true,
      value: () => false,
    })
  }
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
    function (this: HTMLElement) {
      const index = [...list.querySelectorAll('[data-route-entry-id]')].indexOf(
        this
      )
      return index < 0
        ? new DOMRect(0, 0, 1000, 500)
        : new DOMRect(index * 240, 100, 200, 100)
    }
  )
  const handle = within(list).getByRole('button', {
    name: 'Reorder Key Primary',
  })
  fireEvent.pointerDown(handle, {
    pointerId: 1,
    button: 0,
    clientX: 100,
    clientY: 150,
  })
  // Drop after the lower tier: the dragged Key must outrank nothing and lose.
  fireEvent.pointerMove(list, { pointerId: 1, clientX: 340, clientY: 150 })
  fireEvent.pointerUp(list, { pointerId: 1, clientX: 340, clientY: 150 })
  // The tier the drop implies travels with the permutation in one save, so the
  // server never sees an order without its priority or the reverse.
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/order',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1',
        entry_ids: ['9007199254740995', '9007199254740993'],
        priority_changes: [{ entry_id: '9007199254740993', priority: 0 }],
      },
      expect.anything()
    )
  )
  expect(
    post.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/settings'
    )
  ).toHaveLength(0)
})

test('dragging a Key between siblings of one tier splits the tier so the drop takes effect', async () => {
  const user = userEvent.setup()
  const siblingA: ModelKeyRouteItem = {
    ...firstKey,
    priority_override: 30,
    effective_priority: 30,
    key_name: 'Sibling A',
  }
  const siblingB: ModelKeyRouteItem = {
    ...firstKey,
    entry_id: '9007199254740994',
    priority_override: 30,
    effective_priority: 30,
    key_name: 'Sibling B',
  }
  const siblingC: ModelKeyRouteItem = {
    ...secondKey,
    priority_override: 30,
    effective_priority: 30,
    key_name: 'Sibling C',
  }
  const { post } = renderModelsPage({
    order: {
      ...initialOrder,
      custom: true,
      custom_scope: 'group',
      items: [siblingA, siblingB, siblingC],
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  expect(routeListIDs(list)).toEqual([
    siblingA.entry_id,
    siblingB.entry_id,
    siblingC.entry_id,
  ])
  // Pointer drag: drop Sibling A after Sibling B, inside the same 30 tier.
  class KeyRoutePointerEvent extends MouseEvent {
    pointerId: number
    constructor(type: string, init: PointerEventInit) {
      super(type, init)
      this.pointerId = init.pointerId ?? 1
    }
  }
  vi.stubGlobal('PointerEvent', KeyRoutePointerEvent)
  for (const method of [
    'setPointerCapture',
    'releasePointerCapture',
    'hasPointerCapture',
  ]) {
    Object.defineProperty(list, method, {
      configurable: true,
      value: () => false,
    })
  }
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
    function (this: HTMLElement) {
      const index = [...list.querySelectorAll('[data-route-entry-id]')].indexOf(
        this
      )
      return index < 0
        ? new DOMRect(0, 0, 1000, 500)
        : new DOMRect(index * 240, 100, 200, 100)
    }
  )
  const handle = within(list).getByRole('button', {
    name: 'Reorder Key Sibling A',
  })
  fireEvent.pointerDown(handle, {
    pointerId: 1,
    button: 0,
    clientX: 100,
    clientY: 150,
  })
  fireEvent.pointerMove(list, { pointerId: 1, clientX: 420, clientY: 150 })
  fireEvent.pointerUp(list, { pointerId: 1, clientX: 420, clientY: 150 })
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/order',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1',
        entry_ids: [siblingB.entry_id, siblingA.entry_id, siblingC.entry_id],
        priority_changes: [
          { entry_id: siblingA.entry_id, priority: 31 },
          { entry_id: siblingB.entry_id, priority: 32 },
        ],
      },
      expect.anything()
    )
  )
  expect(
    post.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(1)
  expect(routeListIDs(list)).toEqual([
    siblingB.entry_id,
    siblingA.entry_id,
    siblingC.entry_id,
  ])
  expect(within(list).getByText('Sibling A')).toBeVisible()
  expect(
    post.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/settings'
    )
  ).toHaveLength(0)
})

test('a saved cross-tier drag survives a refetch with its order and tiers intact', async () => {
  const user = userEvent.setup()
  const high: ModelKeyRouteItem = {
    ...firstKey,
    priority_override: 20,
    effective_priority: 20,
    key_name: 'High',
  }
  const low: ModelKeyRouteItem = {
    ...secondKey,
    priority_override: 10,
    effective_priority: 10,
    key_name: 'Low',
  }
  const fixture = renderModelsPage({
    order: {
      ...initialOrder,
      custom: true,
      custom_scope: 'group',
      items: [high, low],
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  expect(routeListIDs(list)).toEqual([high.entry_id, low.entry_id])
  fireEvent.keyDown(
    within(list).getByRole('button', { name: 'Reorder Key Low' }),
    { key: 'ArrowLeft' }
  )
  await waitFor(() =>
    expect(fixture.post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/order',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1',
        entry_ids: [low.entry_id, high.entry_id],
        // A fresh tier above the previous top, not a fraction.
        priority_changes: [{ entry_id: low.entry_id, priority: 30 }],
      },
      expect.anything()
    )
  )
  await waitFor(() =>
    expect(routeListIDs(list)).toEqual([low.entry_id, high.entry_id])
  )
  // Read the saved route back the way a reload does, then show every Key so
  // the stored tier each one ended in stays visible.
  await act(async () => {
    await fixture.client.invalidateQueries({
      queryKey: modelKeyRouteQueryKeys.all,
    })
  })
  await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
  expect(routeListIDs(list)).toEqual([low.entry_id, high.entry_id])
  await user.click(screen.getByRole('switch', { name: 'Show disabled Keys' }))
  expect(routeListIDs(list)).toEqual([low.entry_id, high.entry_id])
  // Exactly one write carried both halves of the drop.
  expect(
    fixture.post.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(1)
})

test('a channel edit refreshes the expanded routing cards without a reload', async () => {
  const user = userEvent.setup()
  const { get, client } = renderModelsPage()
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await screen.findByRole('list', { name: 'Keys for model-alpha' })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  const orderReads = () =>
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    ).length
  expect(orderReads()).toBe(1)
  act(() => invalidateChannelRoutingQueries(client))
  await waitFor(() => expect(orderReads()).toBe(2))
  await waitFor(() => expect(client.isFetching()).toBe(0))
  // A collapsed card stays quiet after the invalidation.
  expect(
    get.mock.calls.filter(
      ([url, config]) =>
        url === '/api/channel/model_key_route/order' &&
        (config?.params as { model?: string } | undefined)?.model ===
          'model-beta'
    )
  ).toHaveLength(0)
})

test('a login-plugin Key opens its own account manager without a channel-page provider', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({
    canManageKeys: true,
    channelDetails: {
      2: {
        ...channelRow(2),
        type: 61,
        name: 'Routing plugin channel',
        base_url: 'https://routing-plugin.example.test',
        setting: JSON.stringify({ task_plugin_key: 'routing-login' }),
      },
    },
    taskPlugins: [
      {
        key: 'routing-login',
        name: 'Routing Login',
        models: ['model-alpha'],
        login: true,
      },
    ],
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await user.click(
    await screen.findByRole('button', {
      name: 'Edit Channel: Channel Two · Backup',
    })
  )
  const editor = await screen.findByRole('dialog', { name: 'Edit Channel' })
  expect(
    await within(editor).findByDisplayValue('Routing plugin channel')
  ).toBeVisible()
  expect(await within(editor).findByText('Routing account')).toBeVisible()
  await user.click(within(editor).getByRole('button', { name: 'Manage Keys' }))
  const manager = await screen.findByRole('dialog', {
    name: /Multi-Key Management/,
  })
  expect(await within(manager).findByText('Routing allocation')).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({ channel_id: 2, action: 'get_key_status' }),
    expect.anything()
  )
  await user.keyboard('{Escape}')
  await waitFor(() => expect(manager).not.toBeInTheDocument())
  expect(editor).toBeVisible()
  await user.keyboard('{Escape}')
  await waitFor(() => expect(editor).not.toBeInTheDocument())
  expect(
    screen.getByRole('list', { name: 'Keys for model-alpha' })
  ).toBeVisible()
})

test('the supplier selector includes assignments beyond the first 100 vendors', async () => {
  const user = userEvent.setup()
  const allVendors = Array.from({ length: 101 }, (_, index) => ({
    id: 101 - index,
    name: `Supplier ${101 - index}`,
  }))
  const { get, client } = renderModelsPage({ vendors: allVendors })
  await screen.findByText('2 / 2 models')
  await waitFor(() => expect(client.isFetching()).toBe(0))
  await user.click(screen.getByRole('combobox', { name: 'Supplier' }))
  await user.click(await screen.findByRole('option', { name: 'Supplier 1' }))
  expect(screen.getByText('1 / 2 models')).toBeVisible()
  expect(screen.getByRole('heading', { name: 'model-alpha' })).toBeVisible()
  expect(
    screen.queryByRole('heading', { name: 'model-beta' })
  ).not.toBeInTheDocument()
  expect(get).toHaveBeenCalledWith(
    '/api/vendors/',
    expect.objectContaining({ params: { p: 2, page_size: 100 } })
  )
  expect(
    get.mock.calls.filter(([url]) => url === '/api/vendors/')
  ).toHaveLength(2)
})

test('a failed later supplier page offers Retry instead of a successful partial selector', async () => {
  const user = userEvent.setup()
  const allVendors = Array.from({ length: 101 }, (_, index) => ({
    id: 101 - index,
    name: `Supplier ${101 - index}`,
  }))
  const { allowVendorPages } = renderModelsPage({
    vendors: allVendors,
    failVendorPage: 2,
  })
  expect(await screen.findByText('Supplier page failed')).toBeVisible()
  expect(screen.getByRole('combobox', { name: 'Supplier' })).toBeDisabled()
  allowVendorPages()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  const supplier = screen.getByRole('combobox', { name: 'Supplier' })
  await waitFor(() => expect(supplier).toBeEnabled())
  await user.click(supplier)
  await user.click(await screen.findByRole('option', { name: 'Supplier 1' }))
  expect(screen.getByRole('heading', { name: 'model-alpha' })).toBeVisible()
})

test('expanded offscreen cards retain their order but pause reads until visible again', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  const observed = new Map<Element, IntersectionObserverCallback>()
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(private callback: IntersectionObserverCallback) {}
      observe(target: Element) {
        observed.set(target, this.callback)
      }
      disconnect() {}
    }
  )
  const user = userEvent.setup()
  const { get, client } = renderModelsPage()
  const alpha = await screen.findByRole('button', {
    name: 'Expand Keys for model-alpha',
  })
  const beta = screen.getByRole('button', {
    name: 'Expand Keys for model-beta',
  })
  const alphaCard = screen.getByRole('article', { name: 'model-alpha' })
  const betaCard = screen.getByRole('article', { name: 'model-beta' })
  act(() => {
    observed.get(alphaCard)?.(
      [intersectionEntry(alphaCard, true)],
      {} as IntersectionObserver
    )
    observed.get(betaCard)?.(
      [intersectionEntry(betaCard, true)],
      {} as IntersectionObserver
    )
  })
  await user.click(alpha)
  await user.click(beta)
  await screen.findByRole('list', { name: 'Keys for model-beta' })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  act(() => {
    observed.get(alphaCard)?.(
      [intersectionEntry(alphaCard, false)],
      {} as IntersectionObserver
    )
  })
  await act(async () => {
    await vi.advanceTimersByTimeAsync(180_000)
  })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  const alphaReads = get.mock.calls.filter(
    ([url, config]) =>
      url === '/api/channel/model_key_route/order' &&
      (config?.params as { model?: string } | undefined)?.model ===
        'model-alpha'
  )
  expect(alphaReads).toHaveLength(1)
  expect(
    get.mock.calls.filter(
      ([url, config]) =>
        url === '/api/channel/model_key_route/order' &&
        (config?.params as { model?: string } | undefined)?.model ===
          'model-beta'
    )
  ).toHaveLength(7)
  expect(alpha).toHaveAttribute('aria-expanded', 'true')
  expect(
    within(
      screen.getByRole('list', { name: 'Keys for model-alpha' })
    ).getByText('Primary')
  ).toBeVisible()
  act(() => {
    observed.get(alphaCard)?.(
      [intersectionEntry(alphaCard, true)],
      {} as IntersectionObserver
    )
  })
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000)
  })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(
    get.mock.calls.filter(
      ([url, config]) =>
        url === '/api/channel/model_key_route/order' &&
        (config?.params as { model?: string } | undefined)?.model ===
          'model-alpha'
    )
  ).toHaveLength(2)
})

test('offscreen priority cards pause distinct channel concurrency samples until visible', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  const observed = new Map<Element, IntersectionObserverCallback>()
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(private callback: IntersectionObserverCallback) {}
      observe(target: Element) {
        observed.set(target, this.callback)
      }
      disconnect() {}
    }
  )
  const models = ['visible-route', 'offscreen-route', 'other-route'].map(
    (model) => ({ ...catalog[0], model, override_scopes: ['default'] })
  )
  const priorityFixtures = [[10, 30], [20], [40]].map((channelIds, index) => ({
    ...priorityOrder,
    model: models[index].model,
    items: priorityOrder.items.filter((item) => channelIds.includes(item.id)),
  }))
  const user = userEvent.setup()
  const { get, post, client } = renderModelsPage({ models, priorityFixtures })
  await screen.findByRole('article', { name: models[0].model })
  const articles = models.map((item) =>
    screen.getByRole('article', { name: item.model })
  )
  act(() => {
    for (const article of articles) {
      observed.get(article)?.(
        [intersectionEntry(article, true)],
        {} as IntersectionObserver
      )
    }
  })
  for (const item of models) {
    await user.click(
      screen.getByRole('button', { name: `Expand Keys for ${item.model}` })
    )
  }
  await waitFor(() => expect(client.isFetching()).toBe(0))
  const concurrencyIds = () =>
    get.mock.calls
      .filter(([url]) => url === '/api/channel/concurrency')
      .map(([, config]) =>
        String((config?.params as { ids?: string } | undefined)?.ids)
      )
  await waitFor(() => expect(concurrencyIds()).toEqual(['10,30', '20', '40']))
  const firstCard = within(articles[0])
  const priorityRegion = firstCard.getByRole('region', {
    name: 'Model priority',
  })
  fireEvent.keyDown(
    within(priorityRegion).getByRole('button', { name: 'Reorder channel 30' }),
    { key: 'ArrowUp' }
  )
  const undo = await firstCard.findByRole('button', { name: 'Undo' })
  await waitFor(() => {
    expect(undo).toBeEnabled()
    expect(client.isFetching()).toBe(0)
  })
  act(() => {
    for (const article of [articles[0], articles[2]]) {
      observed.get(article)?.(
        [intersectionEntry(article, false)],
        {} as IntersectionObserver
      )
    }
  })
  const before = concurrencyIds()

  // Distinct query sets expose offscreen polling instead of deduplicating it away.
  await act(async () => {
    await vi.advanceTimersByTimeAsync(10_000)
  })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(concurrencyIds()).toEqual([...before, '20', '20'])
  expect(firstCard.getByRole('region', { name: 'Model priority' })).toBe(
    priorityRegion
  )
  expect(firstCard.getByRole('button', { name: 'Undo' })).toBe(undo)
  expect(undo).toBeEnabled()
  expect(
    firstCard.getByRole('button', { name: 'Reset this scope' })
  ).toBeEnabled()
  expect(within(priorityRegion).getByText('Channel 30')).toBeVisible()
  expect(within(priorityRegion).getByText('2/5')).toBeVisible()
  expect(
    firstCard.getByRole('button', { name: 'Collapse Keys for visible-route' })
  ).toHaveAttribute('aria-expanded', 'true')

  act(() => {
    const article = articles[0]
    observed.get(article)?.(
      [intersectionEntry(article, true)],
      {} as IntersectionObserver
    )
  })
  await waitFor(() =>
    expect(concurrencyIds()).toEqual([...before, '20', '20', '10,30'])
  )
  await waitFor(() => expect(client.isFetching()).toBe(0))
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5_000)
  })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(concurrencyIds().filter((ids) => ids === '10,30')).toHaveLength(
    before.filter((ids) => ids === '10,30').length + 2
  )
  expect(concurrencyIds().filter((ids) => ids === '20')).toHaveLength(
    before.filter((ids) => ids === '20').length + 3
  )
  expect(concurrencyIds().filter((ids) => ids === '40')).toHaveLength(
    before.filter((ids) => ids === '40').length
  )
  await user.click(undo)
  await waitFor(() =>
    expect(post).toHaveBeenLastCalledWith(
      '/api/channel/model_priority/reorder',
      {
        model: 'visible-route',
        group: 'default',
        revision: 'alpha-default-priority-v1-saved',
        restore: [{ id: 30, previous: 40, priority: null }],
      },
      expect.anything()
    )
  )
})

test('61 expanded cards stay below the three-minute API budget and can still save', async () => {
  notifyManager.setNotifyFunction((callback) => {
    act(callback)
  })
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(private callback: IntersectionObserverCallback) {}
      observe(target: Element) {
        this.callback(
          [intersectionEntry(target, true)],
          this as unknown as IntersectionObserver
        )
      }
      disconnect() {}
    }
  )
  const models = Array.from({ length: 61 }, (_, index) => ({
    ...catalog[0],
    model: `budget-model-${index + 1}`,
  }))
  const priorityFixtures = models.map((item, index) => ({
    ...priorityOrder,
    model: item.model,
    items: priorityOrder.items.filter(
      (priority) => priority.id === [10, 20, 30][index % 3]
    ),
  }))
  const { get, post, client } = renderModelsPage({ models, priorityFixtures })
  await screen.findByRole('button', {
    name: 'Expand Keys for budget-model-61',
  })
  act(() => {
    for (const trigger of screen.getAllByRole('button', {
      name: /^Expand Keys for budget-model-/,
    })) {
      fireEvent.click(trigger)
    }
  })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(61)
  expect(
    new Set(
      get.mock.calls
        .filter(([url]) => url === '/api/channel/concurrency')
        .map(
          ([, config]) => (config?.params as { ids?: string } | undefined)?.ids
        )
    )
  ).toEqual(new Set(['10', '20', '30']))
  // Flush each shared sampling tick together before resolving its network reads.
  for (let round = 0; round < 36; round += 1) {
    await act(async () => {
      vi.advanceTimersByTime(5_000)
    })
    await waitFor(() => expect(client.isFetching()).toBe(0))
  }
  expect(get.mock.calls.length).toBeLessThan(360)
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    ).length
  ).toBeGreaterThan(61)
  const first = screen.getByRole('list', { name: 'Keys for budget-model-1' })
  fireEvent.keyDown(
    within(first).getByRole('button', { name: 'Reorder Key Backup' }),
    { key: 'ArrowLeft' }
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/order',
      expect.objectContaining({
        model: 'budget-model-1',
        entry_ids: ['9007199254740995', '9007199254740993'],
      }),
      expect.anything()
    )
  )
  expect(
    await within(
      screen.getByRole('article', { name: 'budget-model-1' })
    ).findByText('Custom order')
  ).toBeVisible()
}, 60_000)

test('All Groups lists every model and keeps the empty configuration scope in both APIs', async () => {
  const user = userEvent.setup()
  const { get } = renderModelsPage({
    models: [
      ...catalog,
      {
        model: 'model-premium',
        channel_count: 1,
        groups: ['premium'],
        override_scopes: [],
        vendor_id: 0,
      },
      {
        model: 'model-retired',
        channel_count: 0,
        groups: [],
        override_scopes: ['archived'],
        vendor_id: 0,
      },
    ],
  })
  expect(
    await screen.findByRole('tab', { name: 'Model routing' })
  ).toHaveAttribute('aria-selected', 'true')
  expect(
    screen.queryByRole('tab', { name: 'Model priority' })
  ).not.toBeInTheDocument()
  const group = await screen.findByRole('combobox', { name: 'Group' })
  expect(screen.getByText('2 / 4 models')).toBeVisible()
  await user.click(group)
  expect(
    screen.getAllByRole('option').map((option) => option.textContent?.trim())
  ).toEqual(['All Groups', 'default', 'premium'])
  await user.click(screen.getByRole('option', { name: 'All Groups' }))

  expect(group).toHaveTextContent('All Groups')
  expect(screen.getByText('4 / 4 models')).toBeVisible()
  expect(screen.getByText('All Groups is a configuration scope')).toBeVisible()
  expect(screen.getByRole('heading', { name: 'model-premium' })).toBeVisible()
  expect(screen.getByRole('heading', { name: 'model-retired' })).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await screen.findByRole('button', { name: 'Reorder channel 30' })
  for (const url of [
    '/api/channel/model_key_route/order',
    '/api/channel/model_priority/order',
  ]) {
    const request = get.mock.calls.find(([path, config]) => {
      const params = config?.params as
        | { model: string; group: string }
        | undefined
      return (
        path === url && params?.model === 'model-alpha' && params.group === ''
      )
    })
    expect(request).toBeDefined()
    expect(request?.[1]?.params).toEqual({ model: 'model-alpha', group: '' })
    const uri = api.getUri({
      ...request?.[1],
      url,
    })
    expect(new URL(uri, 'https://gateway.test').search).toContain('group=')
  }
})

test('All Groups saves and resets strictly serial Key routing without dropping group', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage()
  await user.click(await screen.findByRole('combobox', { name: 'Group' }))
  await user.click(screen.getByRole('option', { name: 'All Groups' }))
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const handle = await screen.findByRole('button', {
    name: 'Reorder Key Backup',
  })
  fireEvent.keyDown(handle, { key: 'ArrowLeft' })
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/order',
      {
        model: 'model-alpha',
        group: '',
        revision: 'alpha-default-v1',
        entry_ids: ['9007199254740995', '9007199254740993'],
        priority_changes: [{ entry_id: '9007199254740995', priority: 10 }],
      },
      expect.anything()
    )
  )
  const card = within(screen.getByRole('article', { name: 'model-alpha' }))
  expect(await card.findByText('Custom order')).toBeVisible()
  expect(
    await card.findByRole('region', { name: 'Model priority' })
  ).toBeVisible()
  expect(card.getByText('Weighted peers')).toBeVisible()
  await waitFor(() =>
    expect(card.getByRole('button', { name: 'Reset' })).toBeEnabled()
  )
  await user.click(card.getByRole('button', { name: 'Reset' }))
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Reset',
    })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/reset',
      { model: 'model-alpha', group: '', revision: 'alpha-default-v2' },
      expect.anything()
    )
  )
  expect(
    await card.findByRole('region', { name: 'Model priority' })
  ).toBeVisible()
})

test.each(['default', ''])(
  'inherited routing in group="%s" shows weighted tiers, keyboard reorder and Undo',
  async (group) => {
    const user = userEvent.setup()
    const { post, releasePrioritySave } = renderModelsPage({
      models: [{ ...catalog[0], override_scopes: [] }],
      holdPrioritySave: true,
    })
    if (group === '') {
      await user.click(await screen.findByRole('combobox', { name: 'Group' }))
      await user.click(screen.getByRole('option', { name: 'All Groups' }))
    }
    const trigger = await screen.findByRole('button', {
      name: 'Expand Keys for model-alpha',
    })
    await user.click(trigger)
    const card = within(screen.getByRole('article', { name: 'model-alpha' }))
    const list = within(
      await card.findByRole('region', { name: 'Model priority' })
    )
    const handle = await list.findByRole('button', {
      name: 'Reorder channel 30',
    })
    expect(
      card.getByText(
        'Equal-priority channels are weighted peers, not a serial order'
      )
    ).toBeVisible()
    expect(list.getByText('Weighted peers')).toBeVisible()
    expect(await list.findByText('2/5')).toBeVisible()
    expect(list.getByText('4 / ∞')).toBeVisible()
    expect(list.getByText('Unavailable')).toBeVisible()
    expect(
      list.queryByRole('button', { name: 'Reorder channel 40' })
    ).not.toBeInTheDocument()
    expect(
      list.getByText('Channel 40').closest('[data-dispatchable]')
    ).toHaveAttribute('aria-disabled', 'true')
    expect(
      card.getByRole('list', { name: 'Keys for model-alpha' })
    ).toBeVisible()

    act(() => handle.focus())
    fireEvent.keyDown(handle, { key: 'ArrowUp' })
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/model_priority/reorder',
        {
          model: 'model-alpha',
          group,
          revision: 'alpha-default-priority-v1',
          id: 30,
          target_id: 20,
          position: 'before',
        },
        expect.anything()
      )
    )
    expect(handle).toBeDisabled()
    await act(async () => releasePrioritySave())
    await waitFor(() => {
      expect(handle).toBeEnabled()
      expect(handle).toHaveFocus()
    })
    expect(
      await within(trigger).findByText('Model priority override')
    ).toBeVisible()
    await user.click(await card.findByRole('button', { name: 'Undo' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/model_priority/reorder',
        {
          model: 'model-alpha',
          group,
          revision: 'alpha-default-priority-v1-saved',
          restore: [{ id: 30, previous: 40, priority: null }],
        },
        expect.anything()
      )
    )
    await waitFor(() =>
      expect(
        within(trigger).queryByText('Model priority override')
      ).not.toBeInTheDocument()
    )
    expect(
      post.mock.calls.some(
        ([url]) => url === '/api/channel/model_key_route/order'
      )
    ).toBe(false)
  }
)

test.each([
  { group: '', customKeys: false },
  { group: 'premium', customKeys: true },
])(
  'routing resets saved priority overrides for group="$group", customKeys=$customKeys',
  async ({ group, customKeys }) => {
    const user = userEvent.setup()
    const savedPriority: ModelChannelPriorityOrder = {
      ...priorityOrder,
      group,
      revision: 'saved-priority-v1',
      items: priorityOrder.items.map((item): ModelChannelPriorityItem =>
        item.id === 30
          ? {
              ...item,
              all_groups_priority: group === '' ? 20 : null,
              group_priority: group === '' ? null : 20,
              effective_priority: 20,
              source: group === '' ? 'all_groups' : 'group',
            }
          : item
      ),
    }
    const { post } = renderModelsPage({
      models: [{ ...catalog[0], override_scopes: [group] }],
      priorityOrder: savedPriority,
      order: {
        ...initialOrder,
        custom: customKeys,
        custom_scope: customKeys ? 'group' : '',
      },
    })
    await user.click(await screen.findByRole('combobox', { name: 'Group' }))
    await user.click(
      screen.getByRole('option', { name: group || 'All Groups' })
    )
    const trigger = screen.getByRole('button', {
      name: 'Expand Keys for model-alpha',
    })
    expect(within(trigger).getByText('Model priority override')).toBeVisible()
    await user.click(trigger)
    const card = within(screen.getByRole('article', { name: 'model-alpha' }))
    const reset = await card.findByRole('button', {
      name: 'Reset this scope',
    })
    expect(reset).toBeEnabled()
    await user.click(reset)
    expect(post).not.toHaveBeenCalled()
    const confirmation = within(await screen.findByRole('alertdialog'))
    expect(confirmation.getByText('Reset model priority?')).toBeVisible()
    await user.click(
      confirmation.getByRole('button', { name: 'Reset this scope' })
    )
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/model_priority/reset',
        { model: 'model-alpha', group, revision: 'saved-priority-v1' },
        expect.anything()
      )
    )
    await waitFor(() =>
      expect(
        within(trigger).queryByText('Model priority override')
      ).not.toBeInTheDocument()
    )
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(
      within(trigger).getByText(
        customKeys ? 'Custom order' : 'Channel priority'
      )
    ).toBeVisible()
    expect(
      post.mock.calls.some(
        ([url]) => url === '/api/channel/model_key_route/reset'
      )
    ).toBe(false)
  }
)

test('a priority conflict in routing reloads the exact All Groups scope and restores its tiers', async () => {
  const user = userEvent.setup()
  const { get } = renderModelsPage({ priorityConflict: true })
  await user.click(await screen.findByRole('combobox', { name: 'Group' }))
  await user.click(screen.getByRole('option', { name: 'All Groups' }))
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const handle = await screen.findByRole('button', {
    name: 'Reorder channel 30',
  })
  fireEvent.keyDown(handle, { key: 'ArrowUp' })
  expect(
    await screen.findByText('Model priorities changed. Refresh and try again.')
  ).toBeVisible()
  await waitFor(() =>
    expect(
      get.mock.calls.filter(([url, config]) => {
        const params = config?.params as
          | { model: string; group: string }
          | undefined
        return (
          url === '/api/channel/model_priority/order' &&
          params?.model === 'model-alpha' &&
          params.group === ''
        )
      }).length
    ).toBeGreaterThan(1)
  )
  expect(await screen.findByText('Weighted peers')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Undo' })).not.toBeInTheDocument()
  expect(screen.getByRole('combobox', { name: 'Group' })).toHaveTextContent(
    'All Groups'
  )
})

test('routing keeps former-group priority overrides resettable when no channels remain', async () => {
  const user = userEvent.setup()
  const { get, post } = renderModelsPage({
    models: [
      {
        model: 'model-retired',
        channel_count: 0,
        groups: [],
        override_scopes: ['archived', '', 'auto'],
        vendor_id: 0,
      },
    ],
  })
  const group = await screen.findByRole('combobox', { name: 'Group' })
  expect(group).toHaveTextContent('All Groups')
  expect(group).toBeEnabled()
  const trigger = screen.getByRole('button', {
    name: 'Expand Keys for model-retired',
  })
  expect(within(trigger).getByText('Model priority override')).toBeVisible()
  await user.click(trigger)
  await user.click(screen.getByRole('combobox', { name: 'Scope' }))
  expect(
    screen.getAllByRole('option').map((option) => option.textContent?.trim())
  ).toEqual(['All Groups', 'archived'])
  await user.click(screen.getByRole('option', { name: 'archived' }))
  expect(
    await screen.findByText('This saved scope has no current model channels')
  ).toBeVisible()
  expect(await screen.findByText('No channels found')).toBeVisible()
  expect(get).toHaveBeenCalledWith(
    '/api/channel/model_priority/order',
    expect.objectContaining({
      params: { model: 'model-retired', group: 'archived' },
    })
  )
  await user.click(screen.getByRole('button', { name: 'Reset this scope' }))
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Reset this scope',
    })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_priority/reset',
      {
        model: 'model-retired',
        group: 'archived',
        revision: 'alpha-default-priority-v1',
      },
      expect.anything()
    )
  )
})

test('read-only routing exposes saved priorities without enabling channel reorder or reset', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({
    canWrite: false,
    models: [{ ...catalog[0], override_scopes: ['default'] }],
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const handle = await screen.findByRole('button', {
    name: 'Reorder channel 30',
  })
  expect(handle).toBeDisabled()
  expect(
    screen.getByRole('button', { name: 'Reset this scope' })
  ).toBeDisabled()
  fireEvent.keyDown(handle, { key: 'ArrowUp' })
  expect(post).not.toHaveBeenCalled()
})

test.each([
  '/models/?section=priority',
  '/models/?section=priority&filter=retained',
  '/models/priority?filter=retained',
  '/models/metadata?section=priority&filter=retained',
])(
  'legacy priority URL %s redirects to routing with no priority tab',
  async (initialPath) => {
    const { router, get } = renderModelsPage({ initialPath })
    expect(
      await screen.findByRole('tab', { name: 'Model routing' })
    ).toHaveAttribute('aria-selected', 'true')
    await waitFor(() => {
      expect(router.state.location.pathname).toBe('/models/routing')
      expect(
        new URL(
          router.state.location.href,
          'https://gateway.test'
        ).searchParams.has('section')
      ).toBe(false)
      if (initialPath.includes('filter=')) {
        expect(router.state.location.search).toMatchObject({
          filter: 'retained',
        })
      }
    })
    expect(
      screen.queryByRole('tab', { name: 'Model priority' })
    ).not.toBeInTheDocument()
    expect(
      await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
    ).toHaveAttribute('aria-expanded', 'false')
    expect(
      get.mock.calls.some(
        ([url]) => url === '/api/channel/model_priority/order'
      )
    ).toBe(false)
  }
)

test('custom Key routing still exposes weighted channel tiers when no override exists yet', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({
    order: { ...initialOrder, custom: true, custom_scope: 'group' },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const region = await screen.findByRole('region', { name: 'Model priority' })
  const handle = await within(region).findByRole('button', {
    name: 'Reorder channel 30',
  })
  expect(within(region).getByText('Weighted peers')).toBeVisible()
  fireEvent.keyDown(handle, { key: 'ArrowUp' })
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_priority/reorder',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-priority-v1',
        id: 30,
        target_id: 20,
        position: 'before',
      },
      expect.anything()
    )
  )
  const header = screen.getByRole('button', {
    name: 'Collapse Keys for model-alpha',
  })
  expect(within(header).getByText('Custom order')).toBeVisible()
  expect(
    await within(header).findByText('Model priority override')
  ).toBeVisible()
  expect(
    post.mock.calls.some(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toBe(false)
})

test('saved channel tiers refresh inherited Keys and the revision used for the next Key edit', async () => {
  const user = userEvent.setup()
  const { get, post } = renderModelsPage({
    keyOrderAfterPriority: {
      ...initialOrder,
      revision: 'keys-after-priority',
      items: [secondKey, firstKey],
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const keys = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  expect(
    within(within(keys).getAllByRole('listitem')[0]).getByText('Primary')
  ).toBeVisible()
  fireEvent.keyDown(
    await screen.findByRole('button', { name: 'Reorder channel 30' }),
    { key: 'ArrowUp' }
  )
  await waitFor(() => {
    expect(
      get.mock.calls.filter(
        ([url, config]) =>
          url === '/api/channel/model_key_route/order' &&
          (config?.params as { model?: string })?.model === 'model-alpha'
      )
    ).toHaveLength(2)
    expect(
      within(within(keys).getAllByRole('listitem')[0]).getByText('Backup')
    ).toBeVisible()
  })
  fireEvent.keyDown(
    screen.getByRole('button', { name: 'Reorder Key Primary' }),
    {
      key: 'ArrowUp',
    }
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/order',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'keys-after-priority',
        entry_ids: ['9007199254740993', '9007199254740995'],
        priority_changes: [{ entry_id: '9007199254740993', priority: 10 }],
      },
      expect.anything()
    )
  )
})

test('a Key routing read failure leaves saved channel priority overrides visible and resettable', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({
    failRead: true,
    models: [{ ...catalog[0], override_scopes: ['default'] }],
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  expect(await screen.findByText('Route read failed')).toBeVisible()
  await user.click(
    await screen.findByRole('button', { name: 'Reset this scope' })
  )
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Reset this scope',
    })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_priority/reset',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-priority-v1',
      },
      expect.anything()
    )
  )
  expect(screen.getByText('Route read failed')).toBeVisible()
})

test('resetting a group override preserves the inherited All Groups weighted tier', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({
    models: [{ ...catalog[0], override_scopes: ['', 'premium'] }],
    priorityOrder: {
      ...priorityOrder,
      group: 'premium',
      revision: 'premium-with-inheritance',
      items: [
        {
          ...priorityOrder.items[0],
          all_groups_priority: 30,
          group_priority: 40,
          effective_priority: 40,
          source: 'group',
        },
        {
          ...priorityOrder.items[1],
          all_groups_priority: 30,
          source: 'all_groups',
        },
        priorityOrder.items[2],
      ],
    },
  })
  await user.click(await screen.findByRole('combobox', { name: 'Group' }))
  await user.click(screen.getByRole('option', { name: 'premium' }))
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const region = await screen.findByRole('region', { name: 'Model priority' })
  expect(await within(region).findByText('Model + group')).toBeVisible()
  expect(within(region).getByText('Model + all groups')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Reset this scope' }))
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Reset this scope',
    })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_priority/reset',
      {
        model: 'model-alpha',
        group: 'premium',
        revision: 'premium-with-inheritance',
      },
      expect.anything()
    )
  )
  await waitFor(() =>
    expect(within(region).getAllByText('Model + all groups')).toHaveLength(2)
  )
  expect(within(region).queryByText('Model + group')).not.toBeInTheDocument()
  expect(within(region).getByText('Weighted peers')).toBeVisible()
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Reset this scope' })
    ).toBeDisabled()
  )
  expect(
    within(
      screen.getByRole('button', { name: 'Collapse Keys for model-alpha' })
    ).getByText('Model priority override')
  ).toBeVisible()
})

test('joining a channel to a weighted tier in All Groups saves the same-priority move', async () => {
  const user = userEvent.setup()
  const joined: ModelChannelPriorityOrder = {
    ...priorityOrder,
    group: '',
    revision: 'all-joined',
    items: priorityOrder.items.map((item) =>
      item.id === 30
        ? {
            ...item,
            all_groups_priority: 30,
            effective_priority: 30,
            source: 'all_groups' as const,
          }
        : item
    ),
    changes: [{ id: 30, previous: null, priority: 30 }],
  }
  const { post } = renderModelsPage({ priorityMoves: [joined] })
  await user.click(await screen.findByRole('combobox', { name: 'Group' }))
  await user.click(screen.getByRole('option', { name: 'All Groups' }))
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const region = await screen.findByRole('region', { name: 'Model priority' })
  const handle = await within(region).findByRole('button', {
    name: 'Reorder channel 30',
  })
  class TestPointerEvent extends MouseEvent {
    pointerId: number
    constructor(type: string, init: PointerEventInit) {
      super(type, init)
      this.pointerId = init.pointerId ?? 1
    }
  }
  vi.stubGlobal('PointerEvent', TestPointerEvent)
  for (const name of [
    'setPointerCapture',
    'releasePointerCapture',
    'hasPointerCapture',
  ]) {
    Object.defineProperty(region, name, {
      configurable: true,
      value: () => false,
    })
  }
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
    function (this: HTMLElement) {
      const cards = [
        ...region.querySelectorAll('[data-sortable-id^="channel:"]'),
      ]
      const index = cards.indexOf(this)
      if (index !== -1) return new DOMRect(0, 100 + index * 120, 800, 100)
      return new DOMRect(0, 0, 1000, 800)
    }
  )
  fireEvent.pointerDown(handle, {
    pointerId: 1,
    button: 0,
    clientX: 20,
    clientY: 350,
  })
  fireEvent.pointerMove(region, { pointerId: 1, clientX: 20, clientY: 270 })
  fireEvent.pointerUp(region, { pointerId: 1, clientX: 20, clientY: 270 })
  await waitFor(() => {
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_priority/reorder',
      {
        model: 'model-alpha',
        group: '',
        revision: 'alpha-default-priority-v1',
        id: 30,
        target_id: 20,
        position: 'same',
      },
      expect.anything()
    )
    expect(
      within(region)
        .getByText('Channel 30')
        .closest('[data-sortable-id]')
        ?.querySelector('[data-column-id="priority"]')
    ).toHaveTextContent('30')
  })
  const channel = within(region)
    .getByText('Channel 30')
    .closest('[data-sortable-id]')
  expect(channel).toHaveTextContent('Model + all groups')
  expect(
    channel?.querySelector('[data-column-id="priority"]')
  ).toHaveTextContent('30')
  expect(within(region).getByText('Weighted peers')).toBeVisible()
})

test('a failed priority keyboard save rolls back order and focus without overlapping writes', async () => {
  const user = userEvent.setup()
  const { post, releasePrioritySave } = renderModelsPage({
    failPrioritySave: true,
    holdPrioritySave: true,
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const region = await screen.findByRole('region', { name: 'Model priority' })
  const handle = await within(region).findByRole('button', {
    name: 'Reorder channel 30',
  })
  act(() => handle.focus())
  await user.keyboard('{ArrowUp}')
  await waitFor(() => expect(handle).toBeDisabled())
  expect(
    [...region.querySelectorAll('[data-sortable-id]')].map((item) =>
      item.getAttribute('data-sortable-id')
    )
  ).toEqual(['channel:30', 'channel:10', 'channel:20'])
  fireEvent.keyDown(handle, { key: 'ArrowDown' })
  await waitFor(() =>
    expect(
      post.mock.calls.filter(
        ([url]) => url === '/api/channel/model_priority/reorder'
      )
    ).toHaveLength(1)
  )
  await act(async () => releasePrioritySave())
  expect(
    await screen.findByText('Model priorities could not be saved.')
  ).toBeVisible()
  await waitFor(() => {
    expect(
      [...region.querySelectorAll('[data-sortable-id]')].map((item) =>
        item.getAttribute('data-sortable-id')
      )
    ).toEqual(['channel:10', 'channel:20', 'channel:30'])
    expect(handle).toBeEnabled()
    expect(handle).toHaveFocus()
  })
  expect(screen.queryByRole('button', { name: 'Undo' })).not.toBeInTheDocument()
})

test('successive keyboard moves from a shared channel tier preserve focus and exact revisions', async () => {
  const user = userEvent.setup()
  const firstSaved: ModelChannelPriorityOrder = {
    ...priorityOrder,
    revision: 'keyboard-up',
    items: [
      {
        ...priorityOrder.items[1],
        group_priority: 40,
        effective_priority: 40,
        source: 'group',
      },
      priorityOrder.items[0],
      priorityOrder.items[2],
    ],
    changes: [{ id: 20, previous: null, priority: 40 }],
  }
  const secondSaved: ModelChannelPriorityOrder = {
    ...firstSaved,
    revision: 'keyboard-down',
    items: [
      priorityOrder.items[0],
      { ...firstSaved.items[0], group_priority: 20, effective_priority: 20 },
      priorityOrder.items[2],
    ],
    changes: [{ id: 20, previous: 40, priority: 20 }],
  }
  const { post, releasePrioritySave } = renderModelsPage({
    priorityMoves: [firstSaved, secondSaved],
    holdPrioritySave: true,
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const region = await screen.findByRole('region', { name: 'Model priority' })
  const handle = await within(region).findByRole('button', {
    name: 'Reorder channel 20',
  })
  act(() => handle.focus())
  await user.keyboard('{ArrowUp}')
  await waitFor(() => {
    expect(handle).toBeDisabled()
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_priority/reorder',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-priority-v1',
        id: 20,
        target_id: 10,
        position: 'before',
      },
      expect.anything()
    )
  })
  await act(async () => releasePrioritySave())
  await waitFor(() => {
    expect(handle).toBeEnabled()
    expect(handle).toHaveFocus()
  })
  expect(
    [...region.querySelectorAll('[data-sortable-id]')].map((item) =>
      item.getAttribute('data-sortable-id')
    )
  ).toEqual(['channel:20', 'channel:10', 'channel:30'])
  await user.keyboard('{ArrowDown}')
  await waitFor(() =>
    expect(post).toHaveBeenLastCalledWith(
      '/api/channel/model_priority/reorder',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'keyboard-up',
        id: 20,
        target_id: 10,
        position: 'after',
      },
      expect.anything()
    )
  )
  await waitFor(() => {
    expect(
      [...region.querySelectorAll('[data-sortable-id]')].map((item) =>
        item.getAttribute('data-sortable-id')
      )
    ).toEqual(['channel:10', 'channel:20', 'channel:30'])
    expect(handle).toBeEnabled()
    expect(handle).toHaveFocus()
  })
})

test.each(['read', 'reorder'] as const)(
  'switching routing groups cancels the old priority %s and ignores its late response',
  async (operation) => {
    const user = userEvent.setup()
    const fixture = renderModelsPage({
      holdPrioritySave: operation === 'reorder',
    })
    await user.click(
      await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
    )
    const region = await screen.findByRole('region', { name: 'Model priority' })
    const handle = await within(region).findByRole('button', {
      name: 'Reorder channel 30',
    })
    const readCount = fixture.get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_priority/order'
    ).length
    if (operation === 'read') {
      fixture.holdPriorityReads()
      await user.click(screen.getByRole('button', { name: 'Refresh' }))
    } else {
      fireEvent.keyDown(handle, { key: 'ArrowUp' })
    }
    let signal: AbortSignal | undefined
    await waitFor(() => {
      if (operation === 'read') {
        const requests = fixture.get.mock.calls.filter(
          ([url]) => url === '/api/channel/model_priority/order'
        )
        expect(requests.length).toBeGreaterThan(readCount)
        signal = requests.at(-1)?.[1]?.signal as AbortSignal | undefined
      } else {
        const request = fixture.post.mock.calls.find(
          ([url]) => url === '/api/channel/model_priority/reorder'
        )
        signal = request?.[2]?.signal as AbortSignal | undefined
      }
      expect(signal).toBeDefined()
      expect(signal?.aborted).toBe(false)
    })
    await user.click(screen.getByRole('combobox', { name: 'Group' }))
    await user.click(screen.getByRole('option', { name: 'premium' }))
    await waitFor(() => expect(signal?.aborted).toBe(true))
    await user.click(
      screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
    )
    const current = await screen.findByRole('region', {
      name: 'Model priority',
    })
    expect(
      await within(current).findByRole('button', { name: 'Reorder channel 30' })
    ).toBeEnabled()
    await act(async () => {
      fixture.releasePriorityRead()
      fixture.releasePrioritySave()
    })
    await waitFor(() => expect(fixture.client.isMutating()).toBe(0))
    expect(screen.getByRole('combobox', { name: 'Group' })).toHaveTextContent(
      'premium'
    )
    expect(within(current).getByText('Weighted peers')).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Undo' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Model priorities saved')).not.toBeInTheDocument()
  }
)

test('priority reset confirmation disables Undo without announcing Saving before confirmation', async () => {
  const user = userEvent.setup()
  const { post, releasePriorityReset } = renderModelsPage({
    holdPriorityReset: true,
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const handle = await screen.findByRole('button', {
    name: 'Reorder channel 30',
  })
  fireEvent.keyDown(handle, { key: 'ArrowUp' })
  const undo = await screen.findByRole('button', { name: 'Undo' })
  await user.click(screen.getByRole('button', { name: 'Reset this scope' }))
  expect(undo).toBeDisabled()
  expect(screen.queryByText('Saving...')).not.toBeInTheDocument()
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Reset this scope',
    })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_priority/reset',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-priority-v1-saved',
      },
      expect.anything()
    )
  )
  expect((await screen.findAllByText('Saving...'))[0]).toBeVisible()
  await act(async () => releasePriorityReset())
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
})

test('a transient routing catalog failure masks rows and retry preserves the selected scope and priority Undo', async () => {
  const user = userEvent.setup()
  const fixture = renderModelsPage()
  await user.click(await screen.findByRole('combobox', { name: 'Group' }))
  await user.click(screen.getByRole('option', { name: 'premium' }))
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  fireEvent.keyDown(
    await screen.findByRole('button', { name: 'Reorder channel 30' }),
    { key: 'ArrowUp' }
  )
  await screen.findByRole('button', { name: 'Undo' })
  await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
  fixture.failCatalog()
  await act(async () => {
    await fixture.client.invalidateQueries({
      queryKey: modelChannelPriorityQueryKeys.models({
        userId: 7,
        role: 90,
        canRead: true,
        canWrite: true,
      }),
    })
  })
  expect(await screen.findByText('Catalog refresh failed')).toBeVisible()
  expect(screen.queryByRole('article')).not.toBeInTheDocument()
  expect(
    screen.queryByRole('combobox', { name: 'Group' })
  ).not.toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'Undo' })).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  const undo = await screen.findByRole('button', { name: 'Undo' })
  expect(screen.getByRole('combobox', { name: 'Group' })).toHaveTextContent(
    'premium'
  )
  expect(
    screen.getByRole('button', { name: 'Collapse Keys for model-alpha' })
  ).toHaveAttribute('aria-expanded', 'true')
  expect(undo).toBeEnabled()
  await user.click(undo)
  await waitFor(() =>
    expect(fixture.post).toHaveBeenLastCalledWith(
      '/api/channel/model_priority/reorder',
      {
        model: 'model-alpha',
        group: 'premium',
        revision: 'alpha-default-priority-v1-saved',
        restore: [{ id: 30, previous: 40, priority: null }],
      },
      expect.anything()
    )
  )
})

test('routing identity changes, forbidden catalog reads and read revocation mask privileged content', async () => {
  const user = userEvent.setup()
  const fixture = renderModelsPage()
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await screen.findByRole('button', { name: 'Reorder channel 30' })
  fixture.holdCatalog()
  await act(async () =>
    useAuthStore.getState().auth.setUser({
      id: 8,
      username: 'other-admin',
      role: 90,
      permissions: {
        admin_permissions: { channel: { read: true, write: true } },
      },
    })
  )
  expect(screen.queryByRole('article')).not.toBeInTheDocument()
  await act(async () => fixture.releaseCatalog())
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await screen.findByRole('button', { name: 'Reorder channel 30' })
  fixture.failCatalog(403)
  await act(async () => {
    await fixture.client.invalidateQueries({
      queryKey: modelChannelPriorityQueryKeys.models({
        userId: 8,
        role: 90,
        canRead: true,
        canWrite: true,
      }),
    })
  })
  expect(await screen.findByRole('button', { name: 'Retry' })).toBeVisible()
  expect(
    screen.queryByRole('article', { hidden: true })
  ).not.toBeInTheDocument()
  await act(async () =>
    useAuthStore.getState().auth.setUser({
      id: 8,
      username: 'other-admin',
      role: 90,
      permissions: { admin_permissions: { channel: { read: false } } },
    })
  )
  await waitFor(() =>
    expect(
      screen.queryByRole('tab', { name: 'Model routing' })
    ).not.toBeInTheDocument()
  )
  expect(
    screen.queryByRole('button', { name: /Reorder channel/ })
  ).not.toBeInTheDocument()
})

test('a new session for the same routing administrator reloads priorities and discards the old Undo', async () => {
  const user = userEvent.setup()
  const { get, client } = renderModelsPage()
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  fireEvent.keyDown(
    await screen.findByRole('button', { name: 'Reorder channel 30' }),
    { key: 'ArrowUp' }
  )
  await screen.findByRole('button', { name: 'Undo' })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  const reads = get.mock.calls.filter(
    ([url]) => url === '/api/channel/model_priority/order'
  ).length
  await act(async () => {
    useAuthStore.setState((state) => ({
      auth: {
        ...state.auth,
        session: {
          sid: 'replacement-routing-session',
          current: true,
          login_method: 'password',
          ip: '',
          user_agent: '',
          created_at: 1,
          last_active_at: 1,
          expires_at: 2,
        },
      },
    }))
  })
  expect(screen.queryByRole('button', { name: 'Undo' })).not.toBeInTheDocument()
  expect(
    screen.queryByRole('region', { name: 'Model priority' })
  ).not.toBeInTheDocument()
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await screen.findByRole('button', { name: 'Reorder channel 30' })
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_priority/order'
    )
  ).toHaveLength(reads + 1)
  expect(screen.queryByRole('button', { name: 'Undo' })).not.toBeInTheDocument()
})

test('the channel priority guide retains the model-priority precedence explanation', () => {
  render(<ChannelPriorityGuide open viewMode='table' onOpenChange={() => {}} />)
  expect(
    screen.getByText(
      'Model priority overrides channel priority for models with a saved model order.'
    )
  ).toBeVisible()
})

test('channel-read denial falls back to metadata once', async () => {
  const { get, router } = renderModelsPage({ canRead: false })
  const metadata = await screen.findByRole('tab', { name: 'Models' })
  expect(metadata).toHaveAttribute('aria-selected', 'true')
  expect(
    screen.queryByRole('tab', { name: 'Model routing' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('tab', { name: 'Model priority' })
  ).not.toBeInTheDocument()
  await waitFor(() =>
    expect(router.state.location.pathname).toBe('/models/metadata')
  )
  expect(
    get.mock.calls.some(([url]) => url === '/api/channel/model_priority/models')
  ).toBe(false)
  expect(
    get.mock.calls.some(([url]) => url === '/api/channel/model_key_route/order')
  ).toBe(false)
})

test('empty catalogs show the shared model empty state', async () => {
  renderModelsPage({ models: [] })
  expect(await screen.findByText('No models available')).toBeVisible()
  expect(screen.queryByRole('searchbox')).not.toBeInTheDocument()
})

test('failed reads retry into the shared empty Key state', async () => {
  const user = userEvent.setup()
  const { allowReads } = renderModelsPage({
    order: { ...initialOrder, items: [] },
    failRead: true,
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  expect(await screen.findByText('Route read failed')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: /Reorder Key/ })
  ).not.toBeInTheDocument()
  allowReads()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('No Keys available')).toBeVisible()
})

test('visible collapsed model headers share one capacity batch without reading Key orders', async () => {
  const fixture = renderModelsPage()
  const alpha = await screen.findByRole('group', {
    name: 'Model concurrency for model-alpha',
  })
  const beta = screen.getByRole('group', {
    name: 'Model concurrency for model-beta',
  })
  expect(await within(alpha).findByText('3/3')).toBeVisible()
  expect(within(beta).getByText('3/3')).toBeVisible()
  await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
  expect(fixture.capacityRead).toHaveBeenCalledTimes(1)
  expect(fixture.capacityRead).toHaveBeenCalledWith(
    expect.objectContaining({
      method: 'POST',
      url: '/api/channel/model_key_route/concurrency',
      data: { group: 'default', models: ['model-alpha', 'model-beta'] },
      signal: expect.any(AbortSignal),
    })
  )
  expect(
    fixture.get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(0)
  expect(fixture.post).not.toHaveBeenCalled()
  expect(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  ).toHaveAttribute('aria-expanded', 'false')
})

test('shared Account outside load preserves U3 L3 R2 without inventing a full state or a summed limit', async () => {
  const user = userEvent.setup()
  const fixture = renderModelsPage({ models: [catalog[0]] })
  const summary = await screen.findByRole('group', {
    name: 'Model concurrency for model-alpha',
  })
  const reading = await within(summary).findByLabelText('Concurrency: 3/3')
  expect(reading).not.toHaveClass('text-destructive', 'text-warning')
  expect(summary.querySelector('[role="progressbar"], meter')).toBeNull()
  expect(within(summary).queryByText(/Full|Saturated/)).not.toBeInTheDocument()
  act(() =>
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' }).focus()
  )
  await user.tab()
  expect(reading).toHaveFocus()
  const tooltip = (
    await screen.findByText(
      'Shared serving-pool occupancy, including other models'
    )
  ).closest('[data-slot="tooltip-content"]')
  expect(tooltip).toBeVisible()
  expect(tooltip).toHaveTextContent('Remaining concurrency: 2')
  expect(tooltip).toHaveTextContent(
    'Shared serving-pool occupancy, including other models'
  )
  expect(tooltip).toHaveTextContent('channel:1:pool:0')
  expect(tooltip).toHaveTextContent('account:42')
  await user.keyboard('{Escape}')
  expect(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  ).toHaveAttribute('aria-expanded', 'false')
  expect(fixture.post).not.toHaveBeenCalled()
})

test.each([
  {
    name: 'known zero',
    overrides: {
      current: 0,
      configured_remaining: { kind: 'finite', value: 3 },
      effective_remaining: { kind: 'finite', value: 3 },
    },
    label: '0/3',
  },
  {
    name: 'unlimited',
    overrides: {
      current: 2,
      configured_limit: { kind: 'unlimited' },
      configured_remaining: { kind: 'unlimited' },
      effective_limit: { kind: 'unlimited' },
      effective_remaining: { kind: 'unlimited' },
    },
    label: '2/∞',
  },
  {
    name: 'limit lowered below held work',
    overrides: {
      current: 5,
      configured_limit: { kind: 'finite', value: 1 },
      configured_remaining: { kind: 'finite', value: 0 },
      effective_limit: { kind: 'finite', value: 1 },
      effective_remaining: { kind: 'finite', value: 0 },
    },
    label: '5/1',
  },
  {
    name: 'partial',
    overrides: {
      current: null,
      state: 'partial',
      error_class: 'incomplete',
      configured_remaining: { kind: 'unavailable' },
      effective_remaining: { kind: 'unavailable' },
    },
    label: 'Unavailable/3',
  },
  {
    name: 'unknown configuration',
    overrides: {
      current: null,
      state: 'unavailable',
      error_class: 'configuration_unavailable',
      configured_limit: { kind: 'unavailable' },
      configured_remaining: { kind: 'unavailable' },
      effective_limit: { kind: 'unavailable' },
      effective_remaining: { kind: 'unavailable' },
    },
    label: 'Unavailable/Unavailable',
  },
])(
  'model capacity keeps $name distinct from fabricated zero',
  async ({ overrides, label }) => {
    const data = modelConcurrencyBatch([
      modelConcurrencyFixture('model-alpha', 'default', overrides),
    ])
    // Literal server facts; these tests do not solve occupancy or flow locally.
    if (label === '0/3') {
      data.resources[0].current = 0
      data.resources[1].current = 0
    }
    if (label === '2/∞') {
      for (const resource of data.resources) {
        resource.configured_limit = { kind: 'unlimited' }
      }
    }
    if (label === '5/1') {
      data.resources[0].current = 5
      data.resources[1].current = 0
      data.resources[0].configured_limit = { kind: 'finite', value: 1 }
    }
    if (label.startsWith('Unavailable')) {
      data.resources[1] = {
        ...data.resources[1],
        current: null,
        state: 'unavailable',
        error_class: 'incomplete',
      }
      if (label === 'Unavailable/Unavailable') {
        data.resources[1].configured_limit = { kind: 'unavailable' }
      }
    }
    const fixture = renderModelsPage({
      models: [catalog[0]],
      capacityData: data,
    })
    const summary = await screen.findByRole('group', {
      name: 'Model concurrency for model-alpha',
    })
    expect(await within(summary).findByText(label)).toBeVisible()
    expect(fixture.post).not.toHaveBeenCalled()
  }
)

test('counting-only keeps configured U/L and shows effective infinity without turning an empty graph into unlimited', async () => {
  const user = userEvent.setup()
  const data = modelConcurrencyBatch([
    modelConcurrencyFixture('model-alpha', 'default', {
      effective_limit: { kind: 'unlimited' },
      effective_remaining: { kind: 'unlimited' },
    }),
  ])
  data.enforcement = 'off'
  const fixture = renderModelsPage({ models: [catalog[0]], capacityData: data })
  const summary = await screen.findByRole('group', {
    name: 'Model concurrency for model-alpha',
  })
  expect(await within(summary).findByText('3/3')).toBeVisible()
  expect(within(summary).getByText('Counting only')).toBeVisible()
  act(() =>
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' }).focus()
  )
  await user.tab()
  expect(within(summary).getByLabelText('Concurrency: 3/3')).toHaveFocus()
  expect(
    await screen.findByText('Effective concurrency limit: ∞')
  ).toBeVisible()
  await user.tab()
  const empty = modelConcurrencyBatch([
    modelConcurrencyFixture('model-alpha', 'default', {
      current: 0,
      configured_limit: { kind: 'finite', value: 0 },
      configured_remaining: { kind: 'finite', value: 0 },
      effective_limit: { kind: 'finite', value: 0 },
      effective_remaining: { kind: 'finite', value: 0 },
      resource_ids: [],
      membership_ids: [],
    }),
  ])
  empty.enforcement = 'off'
  empty.resources = []
  empty.memberships = []
  fixture.setCapacity(empty)
  await act(async () => {
    await fixture.client.invalidateQueries({
      queryKey: ['models', 'key-route'],
    })
  })
  expect(await within(summary).findByText('No serving pools')).toBeVisible()
  expect(within(summary).queryByText('0/∞')).not.toBeInTheDocument()
  expect(within(summary).queryByText('0/0')).not.toBeInTheDocument()
  expect(fixture.post).not.toHaveBeenCalled()
})

test('a pending capacity read and an explicit failed read never display zero and Retry restores the header', async () => {
  const user = userEvent.setup()
  const fixture = renderModelsPage({
    models: [catalog[0]],
    holdCapacity: true,
    failCapacity: true,
  })
  try {
    const summary = await screen.findByRole('group', {
      name: 'Model concurrency for model-alpha',
    })
    expect(within(summary).getByLabelText('Loading...')).toHaveAttribute(
      'aria-busy',
      'true'
    )
    expect(within(summary).queryByText('0/3')).not.toBeInTheDocument()
    await act(async () => fixture.releaseCapacity())
    expect(await screen.findByText('Capacity refresh failed')).toBeVisible()
    expect(within(summary).getByText('Unavailable')).toBeVisible()
    fixture.allowCapacity()
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await within(summary).findByText('3/3')).toBeVisible()
    expect(
      screen.queryByText('Capacity refresh failed')
    ).not.toBeInTheDocument()
    expect(fixture.post).not.toHaveBeenCalled()
  } finally {
    await act(async () => fixture.releaseCapacity())
  }
})

test('production capacity sampling sends one request and stops for a missing route', async () => {
  vi.stubEnv('DEV', false)
  try {
    for (const status of [404, 405, 501]) {
      // Each status gets its own production environment: the app retry
      // policy and its timeout backoff are live for the whole case.
      // The clock still advances with real time so Testing Library's waitFor
      // observes the rendered state; advanceTimersByTimeAsync can then
      // fast-forward the polling interval.
      vi.useFakeTimers({ shouldAdvanceTime: true })
      try {
        const reads: CapacityRead[] = []
        // Reconfigure the next capacity read before the page mounts its
        // header.
        renderCapacityRead.mockImplementation(
          async (config: CapacityRead['config']) => {
            const settled = await new Promise<number>((resolve) => {
              reads.push({
                config,
                respond: resolve,
              })
            })
            if (settled === 500) {
              throw Object.assign(new Error('Internal Server Error'), {
                response: { status: 500 },
              })
            }
            if (settled !== 200) {
              throw Object.assign(new Error('Capacity read failed'), {
                response: { status: settled },
              })
            }
            return {
              data: {
                success: true,
                data: modelConcurrencyBatch([
                  modelConcurrencyFixture(
                    (config.data as { models: string[] }).models[0],
                    (config.data as { group: string }).group
                  ),
                ]),
              },
            }
          }
        )
        renderModelsPage({
          models: [catalog[0]],
          appQueryClient: true,
        })
        const summary = await screen.findByRole('group', {
          name: 'Model concurrency for model-alpha',
        })
        await waitFor(() => expect(reads).toHaveLength(1))
        await act(async () => {
          reads[0].respond(status)
        })
        // The error is observed after the failed sample resolves, not while
        // it is still pending.
        await waitFor(() =>
          expect(within(summary).getByText('Unavailable')).toBeVisible()
        )
        await act(async () => {
          await vi.advanceTimersByTimeAsync(15_000)
        })
        // One probe, then silence: a missing route must not back off through
        // the application retry policy or keep a five-second timer alive,
        // and the header must not present the capability gap as a failed
        // sample.
        expect(reads).toHaveLength(1)
        expect(within(summary).queryByText('3/3')).not.toBeInTheDocument()
        expect(
          screen.queryByRole('button', { name: 'Retry' })
        ).not.toBeInTheDocument()
      } finally {
        cleanup()
        vi.useRealTimers()
      }
    }
  } finally {
    vi.unstubAllEnvs()
  }
}, 60_000)

test('a repeated capacity HTTP 500 stays on the editor as a retryable inline failure', async () => {
  const user = userEvent.setup()
  const onInternalServerError = vi.fn()
  const reads: CapacityRead[] = []
  renderCapacityRead.mockImplementation(
    async (config: CapacityRead['config']) => {
      const result = await new Promise<number>((resolve) => {
        reads.push({ config, respond: resolve })
      })
      if (result === 500) {
        throw Object.assign(new Error('Internal Server Error'), {
          response: { status: 500 },
        })
      }
      return {
        data: {
          success: true,
          data: modelConcurrencyBatch([
            modelConcurrencyFixture(
              (config.data as { models: string[] }).models[0],
              (config.data as { group: string }).group
            ),
          ]),
        },
      }
    }
  )
  const fixture = renderModelsPage({
    models: [catalog[0]],
    appQueryClient: true,
    onInternalServerError,
  })
  await waitFor(() => expect(reads).toHaveLength(1))
  await act(async () => reads[0].respond(500))
  expect(await screen.findByText('Internal Server Error')).toBeVisible()
  expect(screen.getByRole('article', { name: 'model-alpha' })).toBeVisible()
  expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible()
  expect(onInternalServerError).not.toHaveBeenCalled()
  expect(reads).toHaveLength(1)
  expect(fixture.capacityRead).toHaveBeenCalledTimes(1)

  await user.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() => expect(reads).toHaveLength(2))
  await act(async () => reads[1].respond(200))
  expect(await screen.findByText('3/3')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Retry' })
  ).not.toBeInTheDocument()
  expect(onInternalServerError).not.toHaveBeenCalled()
})

test.each([404, 405, 501])(
  'a retained capacity sample is dropped once the latest refresh reports HTTP %i as unserved',
  async (status) => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    const fixture = renderModelsPage({ models: [catalog[0]] })
    const summary = await screen.findByRole('group', {
      name: 'Model concurrency for model-alpha',
    })
    expect(await within(summary).findByText('3/3')).toBeVisible()
    await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
    fixture.capacityStatusSequence.splice(0, Infinity, status)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000)
    })
    // The retained sample was real when received, but the gateway has now
    // reported it does not serve this read at all. Nothing of the old reading,
    // its stale state, or a refresh-failure marker survives that change.
    expect(await within(summary).findByText('Unavailable')).toBeVisible()
    expect(within(summary).queryByText('3/3')).not.toBeInTheDocument()
    expect(
      within(summary).queryByText('Refresh failed')
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Retry' })
    ).not.toBeInTheDocument()
    expect(fixture.capacityRead).toHaveBeenCalledTimes(2)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(15_000)
    })
    expect(fixture.capacityRead).toHaveBeenCalledTimes(2)
  }
)

test('one five-second page timer refreshes collapsed headers and a failed refresh retains only an accessible stale sample', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  const fixture = renderModelsPage()
  const summary = await screen.findByRole('group', {
    name: 'Model concurrency for model-alpha',
  })
  expect(await within(summary).findByText('3/3')).toBeVisible()
  await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
  await act(async () => {
    await vi.advanceTimersByTimeAsync(4999)
  })
  expect(fixture.capacityRead).toHaveBeenCalledTimes(1)
  fixture.failCapacity()
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1)
  })
  expect(await within(summary).findByText('Refresh failed')).toBeVisible()
  expect(within(summary).getByLabelText('Concurrency: 3/3: Stale')).toHaveClass(
    'text-warning'
  )
  expect(within(summary).queryByText('Stale')).not.toBeInTheDocument()
  expect(fixture.capacityRead).toHaveBeenCalledTimes(2)
  expect(
    fixture.get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(0)
  fixture.allowCapacity()
  const recovered = modelConcurrencyBatch(
    catalog.map((item) =>
      modelConcurrencyFixture(item.model, 'default', { current: 1 })
    )
  )
  // One held owner consumes both the selected pool and Account: U1/P1/A1.
  recovered.resources[0].current = 1
  fixture.setCapacity(recovered)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000)
  })
  expect(await within(summary).findByText('1/3')).toBeVisible()
  expect(within(summary).queryByText('Refresh failed')).not.toBeInTheDocument()
  expect(fixture.post).not.toHaveBeenCalled()
})

test('switching group aborts capacity HTTP and masks both cached and late samples while preserving explicit All Groups', async () => {
  const user = userEvent.setup()
  const fixture = renderModelsPage({ models: [catalog[0]] })
  expect(await screen.findByText('3/3')).toBeVisible()
  fixture.holdCapacity()
  act(() => {
    void fixture.client.invalidateQueries({ queryKey: ['models', 'key-route'] })
  })
  let obsolete: AbortSignal | undefined
  await waitFor(() => {
    expect(fixture.capacityRead).toHaveBeenCalledTimes(2)
    obsolete = fixture.capacityRead.mock.calls[1][0].signal as AbortSignal
    expect(obsolete.aborted).toBe(false)
  })
  const premium = modelConcurrencyBatch([
    modelConcurrencyFixture('model-alpha', 'premium', { current: 1 }),
  ])
  premium.resources[0].current = 1
  fixture.setCapacity(premium)
  await user.click(screen.getByRole('combobox', { name: 'Group' }))
  await user.click(screen.getByRole('option', { name: 'premium' }))
  expect(screen.queryByText('3/3')).not.toBeInTheDocument()
  await waitFor(() => expect(obsolete?.aborted).toBe(true))
  await act(async () => fixture.releaseCapacity())
  expect(await screen.findByText('1/3')).toBeVisible()
  expect(screen.queryByText('3/3')).not.toBeInTheDocument()
  fixture.setCapacity(
    modelConcurrencyBatch([
      modelConcurrencyFixture('model-alpha', '', { current: 2 }),
    ])
  )
  await user.click(screen.getByRole('combobox', { name: 'Group' }))
  await user.click(screen.getByRole('option', { name: 'All Groups' }))
  expect(await screen.findByText('2/3')).toBeVisible()
  expect(fixture.capacityRead.mock.calls.at(-1)?.[0].data).toEqual({
    group: '',
    models: ['model-alpha'],
  })
  expect(fixture.post).not.toHaveBeenCalled()
})

test.each([
  'identity',
  'session',
  'read permission',
  'forbidden response',
] as const)(
  'capacity masks retained data and aborts an obsolete read on %s change',
  async (change) => {
    const fixture = renderModelsPage({ models: [catalog[0]] })
    expect(await screen.findByText('3/3')).toBeVisible()
    if (change === 'session') {
      const user = useAuthStore.getState().auth.user
      if (!user) {
        throw new Error('The capacity administrator was not initialized')
      }
      await act(async () =>
        useAuthStore.getState().auth.setBundle({
          access_token: 'fixture-a',
          token_type: 'Bearer',
          access_expires_at: 2,
          user,
          session: {
            sid: 'capacity-sid-a',
            current: true,
            login_method: 'password',
            ip: '',
            user_agent: '',
            created_at: 1,
            last_active_at: 1,
            expires_at: 2,
          },
        })
      )
      await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
    }
    const initialReadCount = fixture.capacityRead.mock.calls.length
    fixture.holdCapacity()
    act(() => {
      void fixture.client.invalidateQueries({
        queryKey: ['models', 'key-route'],
      })
    })
    await waitFor(() =>
      expect(fixture.capacityRead).toHaveBeenCalledTimes(initialReadCount + 1)
    )
    const signal = fixture.capacityRead.mock.calls.at(-1)?.[0]
      .signal as AbortSignal
    try {
      if (change === 'forbidden response') {
        fixture.capacityRead.mockRejectedValueOnce(
          Object.assign(new Error('Forbidden'), { response: { status: 403 } })
        )
        await act(async () => {
          await fixture.client.cancelQueries({
            queryKey: ['models', 'key-route'],
          })
          await fixture.client.invalidateQueries({
            queryKey: ['models', 'key-route'],
          })
        })
        // Query completion precedes its batched observer notification. Wait for
        // the actual denied render before asserting that retained data is masked.
        expect(await screen.findByText('Forbidden')).toBeVisible()
      } else {
        await act(async () => {
          if (change === 'session') {
            const user = useAuthStore.getState().auth.user
            if (!user) {
              throw new Error('The capacity administrator was not initialized')
            }
            useAuthStore.getState().auth.setBundle({
              access_token: 'fixture-b',
              token_type: 'Bearer',
              access_expires_at: 2,
              user,
              session: {
                sid: 'capacity-sid-b',
                current: true,
                login_method: 'password',
                ip: '',
                user_agent: '',
                created_at: 1,
                last_active_at: 1,
                expires_at: 2,
              },
            })
          } else {
            useAuthStore.getState().auth.setUser({
              id: change === 'identity' ? 8 : 7,
              username: 'capacity-admin',
              role: 10,
              permissions: {
                admin_permissions: {
                  channel: {
                    read: change !== 'read permission',
                    write: true,
                  },
                },
              },
            })
          }
        })
      }
      expect(screen.queryByText('3/3')).not.toBeInTheDocument()
      expect(signal.aborted).toBe(true)
      await act(async () => fixture.releaseCapacity())
      if (change === 'read permission' || change === 'forbidden response') {
        expect(screen.queryByText('3/3')).not.toBeInTheDocument()
      }
      expect(fixture.post).not.toHaveBeenCalled()
    } finally {
      await act(async () => fixture.releaseCapacity())
    }
  }
)

test('offscreen headers leave the page batch and collapse retains only header sampling', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  const observed = new Map<Element, IntersectionObserverCallback>()
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(private callback: IntersectionObserverCallback) {}
      observe(target: Element) {
        observed.set(target, this.callback)
      }
      disconnect() {}
    }
  )
  const user = userEvent.setup()
  const fixture = renderModelsPage()
  const articles = await screen.findAllByRole('article')
  expect(fixture.capacityRead).not.toHaveBeenCalled()
  act(() => {
    for (const article of articles) {
      observed.get(article)?.(
        [intersectionEntry(article, true)],
        {} as IntersectionObserver
      )
    }
  })
  await waitFor(() => expect(fixture.capacityRead).toHaveBeenCalledTimes(1))
  expect(fixture.capacityRead.mock.calls[0][0].data).toEqual({
    group: 'default',
    models: ['model-alpha', 'model-beta'],
  })
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await screen.findByRole('list', { name: 'Keys for model-alpha' })
  await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
  await user.click(
    screen.getByRole('button', { name: 'Collapse Keys for model-alpha' })
  )
  expect(
    within(
      screen.getByRole('group', { name: 'Model concurrency for model-alpha' })
    ).getByText('3/3')
  ).toBeVisible()
  fixture.holdCapacity()
  act(() => {
    void fixture.client.invalidateQueries({ queryKey: ['models', 'key-route'] })
  })
  await waitFor(() => expect(fixture.capacityRead).toHaveBeenCalledTimes(2))
  const obsolete = fixture.capacityRead.mock.calls[1][0].signal as AbortSignal
  act(() => {
    observed.get(articles[0])?.(
      [intersectionEntry(articles[0], false)],
      {} as IntersectionObserver
    )
  })
  await waitFor(() => expect(obsolete.aborted).toBe(true))
  await waitFor(() =>
    expect(fixture.capacityRead.mock.calls.at(-1)?.[0].data).toEqual({
      group: 'default',
      models: ['model-beta'],
    })
  )
  await act(async () => fixture.releaseCapacity())
  act(() => {
    observed.get(articles[1])?.(
      [intersectionEntry(articles[1], false)],
      {} as IntersectionObserver
    )
  })
  await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
  const before = fixture.capacityRead.mock.calls.length
  await act(async () => {
    await vi.advanceTimersByTimeAsync(15_000)
  })
  expect(fixture.capacityRead).toHaveBeenCalledTimes(before)
  expect(fixture.post).not.toHaveBeenCalled()
})

test.each([
  'missing item',
  'negative count',
  'unsafe count',
  'fractional limit',
  'wrong group',
  'unknown bound',
  'missing resource',
  'historical enforced fields',
  'unknown referenced resource',
  'known referenced resource has unknown limit',
  'residual exceeds limit',
  'unlimited residual under finite limit',
  'partial response claims exact effective remaining',
  'zero sample time',
  'zero sample time without readings',
  'null sample time',
  'finite zero resource limit',
  'positive pool overflow',
  'negative pool overflow',
  'duplicate item',
  'duplicate resource',
  'duplicate edge',
  'duplicate resource ref',
])(
  'malformed capacity %s rejects the batch instead of showing a successful zero',
  async (invalid) => {
    const data = modelConcurrencyBatch([modelConcurrencyFixture('model-alpha')])
    if (invalid === 'missing item') data.items = []
    if (invalid === 'negative count') {
      data.items[0] = modelConcurrencyFixture('model-alpha', 'default', {
        current: -1,
      })
    }
    if (invalid === 'unsafe count') {
      data.items[0] = modelConcurrencyFixture('model-alpha', 'default', {
        current: Number.MAX_SAFE_INTEGER + 1,
      })
    }
    if (invalid === 'fractional limit') {
      data.items[0] = modelConcurrencyFixture('model-alpha', 'default', {
        configured_limit: { kind: 'finite', value: 1.5 },
      })
    }
    if (invalid === 'wrong group') data.items[0].group = 'premium'
    if (invalid === 'unknown bound') {
      data.items[0] = modelConcurrencyFixture('model-alpha', 'default', {
        configured_limit: { kind: 'estimated', value: 0 },
      })
    }
    if (invalid === 'missing resource') data.resources = []
    if (invalid === 'historical enforced fields') {
      data.items[0] = modelConcurrencyFixture('model-alpha', 'default', {
        effective_limit: undefined,
        effective_remaining: undefined,
        enforced_limit: { kind: 'unlimited' },
        enforced_remaining: { kind: 'unlimited' },
      })
    }
    if (invalid === 'unknown referenced resource') {
      data.resources[1] = {
        ...data.resources[1],
        current: null,
        state: 'unavailable',
        error_class: 'incomplete',
      }
    }
    if (invalid === 'known referenced resource has unknown limit') {
      data.resources[1].configured_limit = { kind: 'unavailable' }
    }
    if (invalid === 'residual exceeds limit') {
      data.items[0].configured_remaining = { kind: 'finite', value: 4 }
      data.items[0].effective_remaining = { kind: 'finite', value: 4 }
    }
    if (invalid === 'unlimited residual under finite limit') {
      data.items[0].configured_remaining = { kind: 'unlimited' }
      data.items[0].effective_remaining = { kind: 'unlimited' }
    }
    if (invalid === 'partial response claims exact effective remaining') {
      data.items[0] = modelConcurrencyFixture('model-alpha', 'default', {
        current: null,
        state: 'partial',
        error_class: 'incomplete',
        configured_remaining: { kind: 'unavailable' },
        effective_remaining: { kind: 'finite', value: 2 },
      })
      data.resources[1] = {
        ...data.resources[1],
        current: null,
        state: 'unavailable',
        error_class: 'incomplete',
      }
    }
    if (invalid === 'zero sample time') data.sample_time = 0
    if (invalid === 'zero sample time without readings') {
      data.sample_time = 0
      data.items[0] = modelConcurrencyFixture('model-alpha', 'default', {
        current: null,
        state: 'unavailable',
        error_class: 'coordinator_unavailable',
        configured_remaining: { kind: 'unavailable' },
        effective_remaining: { kind: 'unavailable' },
      })
      data.resources = data.resources.map((resource) => ({
        ...resource,
        current: null,
        state: 'unavailable',
        error_class: 'coordinator_unavailable',
      }))
    }
    if (invalid === 'null sample time') data.sample_time = null
    if (invalid === 'finite zero resource limit') {
      data.resources[0].configured_limit = { kind: 'finite', value: 0 }
    }
    if (
      invalid === 'positive pool overflow' ||
      invalid === 'negative pool overflow'
    ) {
      const pool =
        invalid === 'positive pool overflow'
          ? '9223372036854775808'
          : '-9223372036854775809'
      const id = `channel:1:pool:${pool}`
      data.resources[0] = { ...data.resources[0], id, pool_id: pool }
      data.memberships[0].channel_pool_id = id
      data.items[0].resource_ids[0] = id
    }
    if (invalid === 'duplicate item') data.items.push({ ...data.items[0] })
    if (invalid === 'duplicate resource') {
      data.resources.push({ ...data.resources[0] })
    }
    if (invalid === 'duplicate edge') {
      data.memberships.push({ ...data.memberships[0] })
    }
    if (invalid === 'duplicate resource ref') {
      data.items[0].resource_ids.push(data.items[0].resource_ids[0])
    }
    renderModelsPage({ models: [catalog[0]], capacityData: data })
    expect(await screen.findByText('Invalid response')).toBeVisible()
    const summary = screen.getByRole('group', {
      name: 'Model concurrency for model-alpha',
    })
    expect(within(summary).getByText('Unavailable')).toBeVisible()
    expect(within(summary).queryByText('0/3')).not.toBeInTheDocument()
  }
)

test.each([
  ['en', '1,234/2,000'],
  ['zhCN', '1,234/2,000'],
  ['zhTW', '1,234/2,000'],
  ['fr', '1\u202f234/2\u202f000'],
  ['ru', '1\u00a0234/2\u00a0000'],
  ['ja', '1,234/2,000'],
  ['vi', '1.234/2.000'],
  ['invalid_locale', '1,234/2,000'],
])(
  'model concurrency responds to language %s through the shared number formatter',
  async (language, expected) => {
    const i18n = createInstance()
    await i18n.init({
      lng: 'en',
      fallbackLng: 'en',
      initAsync: false,
      interpolation: { escapeValue: false },
      resources: {
        en: enLocale,
        zhCN: zhLocale,
        zhTW: zhTwLocale,
        fr: frLocale,
        ru: ruLocale,
        ja: jaLocale,
        vi: viLocale,
      },
    })
    const data = modelConcurrencyBatch([
      modelConcurrencyFixture('model-alpha', 'default', {
        current: 1234,
        configured_limit: { kind: 'finite', value: 2000 },
        effective_limit: { kind: 'finite', value: 2000 },
      }),
    ])
    data.resources[0] = {
      ...data.resources[0],
      current: 1234,
      configured_limit: { kind: 'finite', value: 2000 },
    }
    data.resources[1] = {
      ...data.resources[1],
      current: 0,
      configured_limit: { kind: 'finite', value: 2000 },
    }
    const fixture = renderModelsPage({
      i18n,
      models: [catalog[0]],
      capacityData: data,
    })
    const value = await screen.findByText('1,234/2,000')
    await act(async () => {
      await i18n.changeLanguage(language)
    })
    expect(value.textContent).toBe(expected)
    expect(fixture.capacityRead).toHaveBeenCalledTimes(1)
    expect(fixture.post).not.toHaveBeenCalled()
  }
)

test('a hidden tab aborts and pauses the header batch, then becoming visible immediately refreshes once', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  const fixture = renderModelsPage({ models: [catalog[0]] })
  expect(await screen.findByText('3/3')).toBeVisible()
  fixture.holdCapacity()
  act(() => {
    void fixture.client.invalidateQueries({ queryKey: ['models', 'key-route'] })
  })
  await waitFor(() => expect(fixture.capacityRead).toHaveBeenCalledTimes(2))
  const signal = fixture.capacityRead.mock.calls[1][0].signal as AbortSignal
  act(() => focusManager.setFocused(false))
  await waitFor(() => expect(signal.aborted).toBe(true))
  await act(async () => {
    fixture.releaseCapacity()
    await vi.advanceTimersByTimeAsync(15_000)
  })
  expect(fixture.capacityRead).toHaveBeenCalledTimes(2)
  act(() => focusManager.setFocused(true))
  await waitFor(() => expect(fixture.capacityRead).toHaveBeenCalledTimes(3))
  expect(await screen.findByText('3/3')).toBeVisible()
  expect(fixture.post).not.toHaveBeenCalled()
})

test('a long pending refresh becomes accessible stale at ten seconds without a failed refresh label', async () => {
  const fixture = renderModelsPage({ models: [catalog[0]] })
  const value = await screen.findByLabelText('Concurrency: 3/3')
  await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
  vi.useFakeTimers({
    toFake: [
      'Date',
      'setTimeout',
      'clearTimeout',
      'setInterval',
      'clearInterval',
    ],
  })
  // Receive a fresh complete sample after installing the controllable clock,
  // so its age-boundary timeout belongs to that clock rather than real time.
  await act(async () => {
    await fixture.client.invalidateQueries({
      queryKey: ['models', 'key-route'],
    })
  })
  fixture.holdCapacity()
  act(() => {
    void fixture.client.invalidateQueries({ queryKey: ['models', 'key-route'] })
  })
  expect(fixture.capacityRead).toHaveBeenCalledTimes(3)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(10_001)
  })
  // No input/forced rerender: the page owns the actual freshness boundary.
  expect(value).toHaveAttribute('aria-label', 'Concurrency: 3/3: Stale')
  expect(value).toHaveClass('text-warning')
  expect(screen.queryByText('Refresh failed')).not.toBeInTheDocument()
  expect(screen.queryByText('Stale')).not.toBeInTheDocument()
  await act(async () => fixture.releaseCapacity())
})

test('a failed capacity generation aborts pending sibling batches before Retry and ignores their late responses', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  const observed = new Map<Element, IntersectionObserverCallback>()
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(private callback: IntersectionObserverCallback) {}
      observe(target: Element) {
        observed.set(target, this.callback)
      }
      disconnect() {}
    }
  )
  const models = Array.from({ length: 201 }, (_, index) => ({
    ...catalog[1],
    model: `capacity-generation-${String(index + 1).padStart(3, '0')}`,
  }))
  const requests: Array<{
    models: string[]
    signal: AbortSignal
    respond: (success: boolean) => void
  }> = []
  const user = userEvent.setup()
  const fixture = renderModelsPage({ models })
  fixture.capacityRead.mockImplementation(async (config) => {
    const request = config.data as { group: string; models: string[] }
    const current = requests.length < 2 ? 3 : 1
    const data = modelConcurrencyBatch(
      request.models.map((model) =>
        modelConcurrencyFixture(model, request.group, { current })
      )
    )
    if (current === 1) data.resources[0].current = 1
    // The obsolete HTTP boundary deliberately resolves after abort, so the real
    // reader must consume its signal before accepting any late payload.
    const success = await new Promise<boolean>((resolve) => {
      requests.push({
        models: request.models,
        signal: config.signal as AbortSignal,
        respond: resolve,
      })
    })
    if (!success) {
      return { data: { success: false, message: 'Capacity batch rejected' } }
    }
    return { data: { success: true, data } }
  })
  try {
    const articles = await screen.findAllByRole('article')
    act(() => {
      for (const article of articles) {
        observed.get(article)?.(
          [intersectionEntry(article, true)],
          {} as IntersectionObserver
        )
      }
    })
    await waitFor(() => expect(requests).toHaveLength(2))
    expect(requests.map((request) => request.models.length)).toEqual([200, 1])
    expect(requests[1].signal.aborted).toBe(false)
    await act(async () => requests[0].respond(false))
    expect(await screen.findByText('Capacity batch rejected')).toBeVisible()
    expect(requests[1].signal.aborted).toBe(true)
    const first = screen.getByRole('group', {
      name: `Model concurrency for ${models[0].model}`,
    })
    const last = screen.getByRole('group', {
      name: `Model concurrency for ${models[200].model}`,
    })
    expect(within(first).getByText('Unavailable')).toBeVisible()
    expect(within(last).getByText('Unavailable')).toBeVisible()

    await user.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(requests).toHaveLength(4))
    expect(requests[1].signal.aborted).toBe(true)
    expect(requests[2].signal.aborted).toBe(false)
    expect(requests[3].signal.aborted).toBe(false)
    await act(async () => {
      requests[2].respond(true)
      requests[3].respond(true)
    })
    expect(await within(first).findByText('1/3')).toBeVisible()
    expect(within(last).getByText('1/3')).toBeVisible()
    await act(async () => requests[1].respond(true))
    expect(within(first).getByText('1/3')).toBeVisible()
    expect(within(last).getByText('1/3')).toBeVisible()
    expect(within(last).queryByText('3/3')).not.toBeInTheDocument()
    expect(fixture.capacityRead).toHaveBeenCalledTimes(4)
    expect(
      fixture.get.mock.calls.filter(
        ([url]) => url === '/api/channel/model_key_route/order'
      )
    ).toHaveLength(0)
    expect(fixture.post).not.toHaveBeenCalled()
  } finally {
    await act(async () => {
      for (const request of requests) request.respond(true)
    })
  }
}, 60_000)

test('a new group waits for its own header observer before sampling a same-name model', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  const observed = new Map<Element, IntersectionObserverCallback>()
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(private callback: IntersectionObserverCallback) {}
      observe(target: Element) {
        observed.set(target, this.callback)
      }
      disconnect() {}
    }
  )
  const user = userEvent.setup()
  const fixture = renderModelsPage({ models: [catalog[0]] })
  try {
    const original = await screen.findByRole('article', { name: 'model-alpha' })
    act(() =>
      observed.get(original)?.(
        [intersectionEntry(original, true)],
        {} as IntersectionObserver
      )
    )
    expect(await screen.findByText('3/3')).toBeVisible()
    await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
    fixture.holdCapacity()
    act(() => {
      void fixture.client.invalidateQueries({
        queryKey: ['models', 'key-route', 'concurrency'],
      })
    })
    await waitFor(() => expect(fixture.capacityRead).toHaveBeenCalledTimes(2))
    const obsolete = fixture.capacityRead.mock.calls[1][0].signal as AbortSignal
    const premium = modelConcurrencyBatch([
      modelConcurrencyFixture('model-alpha', 'premium', { current: 1 }),
    ])
    premium.resources[0].current = 1
    fixture.setCapacity(premium)

    await user.click(screen.getByRole('combobox', { name: 'Group' }))
    await user.click(screen.getByRole('option', { name: 'premium' }))
    const replacement = screen.getByRole('article', { name: 'model-alpha' })
    expect(replacement).not.toBe(original)
    await waitFor(() => expect(obsolete.aborted).toBe(true))
    expect(fixture.capacityRead).toHaveBeenCalledTimes(2)
    expect(screen.queryByText('3/3')).not.toBeInTheDocument()
    act(() => {
      // A late callback from the departed card remains scoped to default.
      observed.get(original)?.(
        [intersectionEntry(original, true)],
        {} as IntersectionObserver
      )
      observed.get(replacement)?.(
        [intersectionEntry(replacement, false)],
        {} as IntersectionObserver
      )
    })
    await act(async () => fixture.releaseCapacity())
    await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
    expect(fixture.capacityRead).toHaveBeenCalledTimes(2)

    act(() =>
      observed.get(replacement)?.(
        [intersectionEntry(replacement, true)],
        {} as IntersectionObserver
      )
    )
    expect(await screen.findByText('1/3')).toBeVisible()
    expect(fixture.capacityRead).toHaveBeenCalledTimes(3)
    expect(fixture.capacityRead.mock.calls[2][0].data).toEqual({
      group: 'premium',
      models: ['model-alpha'],
    })
    await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
    act(() =>
      observed.get(original)?.(
        [intersectionEntry(original, false)],
        {} as IntersectionObserver
      )
    )
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000)
    })
    await waitFor(() => expect(fixture.capacityRead).toHaveBeenCalledTimes(4))
    expect(fixture.capacityRead.mock.calls[3][0].data).toEqual({
      group: 'premium',
      models: ['model-alpha'],
    })
    expect(screen.getByText('1/3')).toBeVisible()
    expect(
      fixture.get.mock.calls.filter(
        ([url]) => url === '/api/channel/model_key_route/order'
      )
    ).toHaveLength(0)
    expect(fixture.post).not.toHaveBeenCalled()
  } finally {
    await act(async () => fixture.releaseCapacity())
  }
})

test.each([
  { count: 200, firstDay: '', lastDay: '' },
  { count: 201, firstDay: '2024-01-01', lastDay: '2024-01-02' },
])(
  '$count visible model scopes use bounded scope batches and keep each sample timestamp',
  async (scenario) => {
    const { count } = scenario
    const user = userEvent.setup()
    const models = Array.from({ length: count }, (_, index) => ({
      ...catalog[1],
      model: `capacity-model-${String(index + 1).padStart(3, '0')}`,
    }))
    // Each batch keeps its own sample time. Pin the two samples to local
    // calendar days so the tooltip assertions hold in every time zone.
    const sampleDays = scenario.firstDay
      ? [new Date(2024, 0, 1, 12).getTime(), new Date(2024, 0, 2, 12).getTime()]
      : []
    let sampleIndex = 0
    const fixture = renderModelsPage({ models })
    fixture.capacityRead.mockImplementation(async (config) => {
      const request = config.data as { group: string; models: string[] }
      const data = modelConcurrencyBatch(
        request.models.map((model) =>
          modelConcurrencyFixture(model, request.group)
        )
      )
      const sampleTime = sampleDays[sampleIndex]
      sampleIndex++
      if (sampleTime !== undefined) data.sample_time = sampleTime
      return { data: { success: true, data } }
    })
    await screen.findByRole('group', {
      name: `Model concurrency for ${models.at(-1)?.model}`,
    })
    await waitFor(() => expect(fixture.client.isFetching()).toBe(0))
    expect(fixture.capacityRead).toHaveBeenCalledTimes(Math.ceil(count / 200))
    const requests = fixture.capacityRead.mock.calls.map(
      ([config]) => config.data as { models: string[]; group: string }
    )
    expect(requests[0].models).toEqual(
      models.slice(0, 200).map((item) => item.model)
    )
    expect(requests.flatMap((request) => request.models)).toEqual(
      models.map((item) => item.model)
    )
    expect(
      requests.every(
        (request) => request.group === 'default' && request.models.length <= 200
      )
    ).toBe(true)
    if (count === 201) {
      const first = screen.getByRole('group', {
        name: `Model concurrency for ${models[0].model}`,
      })
      const last = screen.getByRole('group', {
        name: `Model concurrency for ${models[200].model}`,
      })
      act(() =>
        screen
          .getByRole('button', {
            name: `Expand Keys for ${models[0].model}`,
          })
          .focus()
      )
      await user.tab()
      expect(within(first).getByLabelText('Concurrency: 3/3')).toHaveFocus()
      const firstTooltip = (
        await screen.findByText(
          'Shared serving-pool occupancy, including other models'
        )
      ).closest('[data-slot="tooltip-content"]')
      expect(firstTooltip).toBeVisible()
      expect(firstTooltip).toHaveTextContent(scenario.firstDay)
      act(() =>
        screen
          .getByRole('button', {
            name: `Expand Keys for ${models[200].model}`,
          })
          .focus()
      )
      await user.tab()
      expect(within(last).getByLabelText('Concurrency: 3/3')).toHaveFocus()
      await waitFor(() => {
        const lastTooltip = screen
          .getByText('Shared serving-pool occupancy, including other models')
          .closest('[data-slot="tooltip-content"]')
        expect(lastTooltip).toBeVisible()
        expect(lastTooltip).toHaveTextContent(scenario.lastDay)
      })
    }
    expect(
      fixture.get.mock.calls.filter(
        ([url]) => url === '/api/channel/model_key_route/order'
      )
    ).toHaveLength(0)
    expect(fixture.post).not.toHaveBeenCalled()
  },
  60_000
)

test('an exact pool identity larger than two to the power of 53 remains a string in the constraint view', async () => {
  const user = userEvent.setup()
  const data = modelConcurrencyBatch([modelConcurrencyFixture('model-alpha')])
  const id = 'channel:1:pool:9007199254740993'
  data.resources[0] = { ...data.resources[0], id, pool_id: '9007199254740993' }
  data.items[0].resource_ids[0] = id
  data.memberships[0].channel_pool_id = id
  renderModelsPage({ models: [catalog[0]], capacityData: data })
  const reading = await screen.findByLabelText('Concurrency: 3/3')
  act(() =>
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' }).focus()
  )
  await user.tab()
  expect(reading).toHaveFocus()
  const tooltip = (
    await screen.findByText(
      'Shared serving-pool occupancy, including other models'
    )
  ).closest('[data-slot="tooltip-content"]')
  expect(tooltip).toBeVisible()
  expect(tooltip).toHaveTextContent(id)
  expect(tooltip).not.toHaveTextContent('9007199254740992')
})

test('header polling updates occupancy without replacing a pending full route save or its original revision', async () => {
  const user = userEvent.setup()
  const fixture = renderModelsPage({ models: [catalog[0]], holdSave: true })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const keys = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  fireEvent.keyDown(
    within(keys).getByRole('button', { name: 'Reorder Key Backup' }),
    { key: 'ArrowLeft' }
  )
  await waitFor(() =>
    expect(fixture.post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/order',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1',
        entry_ids: ['9007199254740995', '9007199254740993'],
        priority_changes: [{ entry_id: '9007199254740995', priority: 10 }],
      },
      expect.anything()
    )
  )
  const refreshed = modelConcurrencyBatch([
    modelConcurrencyFixture('model-alpha', 'default', {
      current: 1,
      config_revision: 'capacity-remote-v2',
    }),
  ])
  refreshed.resources[0].current = 1
  fixture.setCapacity(refreshed)
  await act(async () => {
    await fixture.client.invalidateQueries({
      queryKey: ['models', 'key-route', 'concurrency'],
    })
  })
  expect(await screen.findByText('1/3')).toBeVisible()
  expect(
    within(within(keys).getAllByRole('listitem')[0]).getByText('Backup')
  ).toBeVisible()
  expect(
    within(keys).getByRole('button', { name: 'Reorder Key Backup' })
  ).toBeDisabled()
  expect(fixture.post).toHaveBeenCalledTimes(1)
  await act(async () => fixture.releaseSave())
  await waitFor(() =>
    expect(
      within(keys).getByRole('button', { name: 'Reorder Key Backup' })
    ).toBeEnabled()
  )
  expect(
    within(within(keys).getAllByRole('listitem')[0]).getByText('Backup')
  ).toBeVisible()
})

test('a failed capacity read shows the Failed to load model concurrency banner and Retry reloads the header', async () => {
  const user = userEvent.setup()
  const fixture = renderModelsPage({
    models: [catalog[0]],
    failCapacity: true,
  })
  const title = await screen.findByText('Failed to load model concurrency')
  const banner = title.closest('[data-slot="empty"]') as HTMLElement
  expect(title).toBeVisible()
  expect(banner).toBeVisible()
  expect(within(banner).getByText('Capacity refresh failed')).toBeVisible()
  const summary = screen.getByRole('group', {
    name: 'Model concurrency for model-alpha',
  })
  expect(within(summary).getByText('Unavailable')).toBeVisible()
  expect(within(summary).queryByText('3/3')).not.toBeInTheDocument()
  expect(fixture.capacityRead).toHaveBeenCalledTimes(1)
  fixture.allowCapacity()
  await user.click(within(banner).getByRole('button', { name: 'Retry' }))
  expect(await within(summary).findByText('3/3')).toBeVisible()
  await waitFor(() =>
    expect(
      screen.queryByText('Failed to load model concurrency')
    ).not.toBeInTheDocument()
  )
  expect(fixture.capacityRead).toHaveBeenCalledTimes(2)
  expect(fixture.post).not.toHaveBeenCalled()
})

test.each([
  {
    errorClass: 'graph_too_large',
    state: 'unavailable',
    label: 'Unavailable/Unavailable',
  },
  {
    errorClass: 'count_out_of_range',
    state: 'partial',
    label: 'Unavailable/3',
  },
  {
    errorClass: 'scope_unavailable',
    state: 'unavailable',
    label: 'Unavailable/Unavailable',
  },
  {
    errorClass: 'coordinator_missing',
    state: 'unavailable',
    label: 'Unavailable/Unavailable',
  },
  {
    errorClass: 'config_changed',
    state: 'unavailable',
    label: 'Unavailable/Unavailable',
  },
] as const)(
  'model concurrency treats $errorClass ($state) as an unavailable sample instead of a fabricated zero',
  async ({ errorClass, state, label }) => {
    const unknownBound = errorClass !== 'count_out_of_range'
    const data = modelConcurrencyBatch([
      modelConcurrencyFixture('model-alpha', 'default', {
        current: null,
        state,
        error_class: errorClass,
        configured_limit: unknownBound
          ? { kind: 'unavailable' }
          : { kind: 'finite', value: 3 },
        configured_remaining: { kind: 'unavailable' },
        effective_limit: unknownBound
          ? { kind: 'unavailable' }
          : { kind: 'finite', value: 3 },
        effective_remaining: { kind: 'unavailable' },
      }),
    ])
    data.resources = data.resources.map((resource) => ({
      ...resource,
      current: null,
      state,
      error_class: errorClass,
      configured_limit: unknownBound
        ? { kind: 'unavailable' }
        : { kind: 'finite', value: 3 },
    }))
    const fixture = renderModelsPage({
      models: [catalog[0]],
      capacityData: data,
    })
    const summary = await screen.findByRole('group', {
      name: 'Model concurrency for model-alpha',
    })
    expect(await within(summary).findByText(label)).toBeVisible()
    expect(within(summary).queryByText('0/3')).not.toBeInTheDocument()
    expect(
      within(summary).queryByText('Refresh failed')
    ).not.toBeInTheDocument()
    expect(
      screen.queryByText('Failed to load model concurrency')
    ).not.toBeInTheDocument()
    expect(fixture.post).not.toHaveBeenCalled()
  }
)

test('capacity tooltip shows the server sample time and membership arrows', async () => {
  const user = userEvent.setup()
  const data = modelConcurrencyBatch([modelConcurrencyFixture('model-alpha')])
  data.sample_time = new Date(2024, 0, 1, 12).getTime()
  data.memberships.push({
    id: 'pool-only-edge',
    channel_pool_id: 'channel:1:pool:0',
    account_resource_id: null,
  })
  data.items[0].membership_ids.push('pool-only-edge')
  renderModelsPage({ models: [catalog[0]], capacityData: data })
  const reading = await screen.findByLabelText('Concurrency: 3/3')
  act(() =>
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' }).focus()
  )
  await user.tab()
  expect(reading).toHaveFocus()
  const tooltip = (
    await screen.findByText(
      'Shared serving-pool occupancy, including other models'
    )
  ).closest('[data-slot="tooltip-content"]') as HTMLElement
  expect(tooltip).toBeVisible()
  expect(tooltip).toHaveTextContent('Last updated: 2024-01-01 12:00:00')
  // A membership without an Account renders the pool alone, one with an
  // Account renders the arrow. Both are server facts, not a local join.
  const membershipLines = Array.from(
    tooltip.querySelectorAll('p'),
    (node) => node.textContent?.trim() ?? ''
  ).filter((line) => line === 'channel:1:pool:0' || line.includes(' \u2192 '))
  expect(membershipLines).toEqual([
    'channel:1:pool:0 \u2192 account:42',
    'channel:1:pool:0',
  ])
})
