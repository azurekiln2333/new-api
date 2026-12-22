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
import { focusManager, type QueryClient } from '@tanstack/react-query'
import i18next from 'i18next'
import { toast } from 'sonner'

import { handleServerError } from '@/lib/handle-server-error'
import { getServerMessage } from '@/lib/server-error-message'

import {
  copyChannel,
  deleteChannel,
  testChannel,
  updateChannel,
  updateChannelStatus,
  updateChannelHidden,
  batchUpdateChannelStatus,
  batchDeleteChannels,
  batchSetChannelTag,
  enableTagChannels,
  disableTagChannels,
  deleteDisabledChannels,
  fixChannelAbilities,
  editTagChannels,
  testAllChannels,
  updateAllChannelsBalance,
  getChannelBalanceTask,
  type ChannelBalanceTask,
} from '../api'
import { CHANNEL_STATUS, ERROR_MESSAGES, SUCCESS_MESSAGES } from '../constants'
import type {
  ChannelTestDiagnostic,
  ChannelTestKeyFailureReason,
  ChannelTestResponse,
  ChannelTestUpstreamError,
  CopyChannelParams,
} from '../types'
import {
  invalidateChannelRoutingQueries,
  refreshChannelVisibilityQueries,
} from './channel-route-invalidation'
import { channelsQueryKeys } from './query-keys'

export { channelsQueryKeys }

/**
 * R64 bounds the redacted upstream error body to 4096 UTF-8 bytes. The server
 * enforces it; this mirror only keeps a malformed response from rendering an
 * unbounded preformatted block.
 */
const UPSTREAM_ERROR_BODY_LIMIT = 4096

/**
 * Reads the server-owned R64 `upstream_error` once. The server already redacted
 * it and bounded the body; only a malformed status is normalized.
 */
function getChannelTestUpstreamError(
  response?: Partial<ChannelTestResponse> | null
): ChannelTestUpstreamError | null {
  const upstreamError = response?.upstream_error
  if (!upstreamError) return null
  const status = upstreamError.status
  // `status` is the one required R64 field. Without a real HTTP status the
  // payload is malformed, so no fabricated or partial evidence reaches the UI.
  if (
    typeof status !== 'number' ||
    !Number.isInteger(status) ||
    status < 100 ||
    status > 599
  ) {
    return null
  }
  const text = (value: unknown) => (typeof value === 'string' ? value : '')
  const body = text(upstreamError.body)
  return {
    status,
    code: text(upstreamError.code),
    type: text(upstreamError.type),
    message: text(upstreamError.message),
    body:
      new TextEncoder().encode(body).length <= UPSTREAM_ERROR_BODY_LIMIT
        ? body
        : new TextDecoder().decode(
            new TextEncoder()
              .encode(body)
              .subarray(0, UPSTREAM_ERROR_BODY_LIMIT),
            // A slice can end inside a multi-byte rune. Dropping the split
            // rune keeps the excerpt at or below the bound, as the R64 server
            // bound does, instead of re-encoding a U+FFFD that grows it.
            { stream: true }
          ),
  }
}

/**
 * Reads the server-owned diagnostic fields once, so the dialog never renders an
 * unvalidated wire value. An absent or invalid status stays null instead of
 * inventing one, and only the sanitized body text crosses into the UI.
 */
function getChannelTestDiagnostic(
  response?: Partial<ChannelTestResponse> | null
): ChannelTestDiagnostic {
  const upstreamStatus = response?.upstream_status
  const rawBody =
    typeof response?.response_body === 'string' ? response.response_body : ''
  const encodedBody = new TextEncoder().encode(rawBody)
  const bodyLimit = 16 * 1024
  const truncated = encodedBody.length > bodyLimit
  const keyIndex = response?.key_index
  const keyName = response?.key_name
  const keyFailureReasons = Array.isArray(response?.key_failure_reasons)
    ? response.key_failure_reasons.filter(
        (reason): reason is ChannelTestKeyFailureReason =>
          !!reason &&
          typeof reason === 'object' &&
          typeof reason.code === 'string' &&
          Array.isArray(reason.keys) &&
          reason.keys.every(
            (key) => Number.isInteger(key) && key > 0
          )
      )
    : []
  return {
    upstreamStatus:
      typeof upstreamStatus === 'number' &&
      Number.isInteger(upstreamStatus) &&
      upstreamStatus >= 100 &&
      upstreamStatus <= 599
        ? upstreamStatus
        : null,
    responseBody: truncated
      ? new TextDecoder().decode(encodedBody.subarray(0, bodyLimit), {
          stream: true,
        })
      : rawBody,
    responseBodyTruncated:
      truncated || response?.response_body_truncated === true,
    upstreamError: getChannelTestUpstreamError(response),
    // A single-key channel reports -1: it has no key number to show, so the
    // dialog falls back to the channel itself.
    keyIndex:
      typeof keyIndex === 'number' && Number.isInteger(keyIndex) && keyIndex >= 0
        ? keyIndex
        : null,
    keyName:
      typeof keyName === 'string' && keyName.trim() ? keyName.trim() : null,
    keyFailureReasons,
  }
}

function getChannelTestResponseTime(
  response: ChannelTestResponse
): number | undefined {
  const responseTime = response.data?.response_time
  if (typeof responseTime === 'number' && Number.isFinite(responseTime)) {
    return responseTime
  }

  if (
    typeof response.time === 'number' &&
    Number.isFinite(response.time) &&
    response.time > 0
  ) {
    return Math.round(response.time * 1000)
  }

  return undefined
}

function formatChannelTestDuration(responseTime?: number): string | undefined {
  if (responseTime === undefined) return undefined

  if (responseTime >= 1000) {
    return `${(responseTime / 1000).toFixed(2)} s`
  }

  return `${Math.max(1, Math.round(responseTime))} ms`
}

function getChannelTestLabel(options?: {
  channelName?: string
  testModel?: string
}): string {
  const channelName = options?.channelName?.trim()
  const testModel = options?.testModel?.trim()

  if (channelName && testModel) {
    return i18next.t('Channel {{name}} model {{model}}', {
      name: channelName,
      model: testModel,
    })
  }

  if (channelName) {
    return i18next.t('Channel {{name}}', { name: channelName })
  }

  if (testModel) {
    return i18next.t('Model {{model}}', { model: testModel })
  }

  return i18next.t('Channel')
}

// ============================================================================
// Single Channel Actions
// ============================================================================

/**
 * Enable a channel
 */
export async function handleEnableChannel(
  id: number,
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  try {
    const response = await updateChannelStatus(id, CHANNEL_STATUS.ENABLED)
    if (response.success) {
      toast.success(i18next.t(SUCCESS_MESSAGES.ENABLED))
      invalidateChannelRoutingQueries(queryClient)
      onSuccess?.()
    } else {
      handleServerError(response, i18next.t(ERROR_MESSAGES.UPDATE_FAILED))
    }
  } catch (error) {
    handleServerError(error, i18next.t(ERROR_MESSAGES.UPDATE_FAILED))
  }
}

/**
 * Disable a channel
 */
export async function handleDisableChannel(
  id: number,
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  try {
    const response = await updateChannelStatus(
      id,
      CHANNEL_STATUS.MANUAL_DISABLED
    )
    if (response.success) {
      toast.success(i18next.t(SUCCESS_MESSAGES.DISABLED))
      invalidateChannelRoutingQueries(queryClient)
      onSuccess?.()
    } else {
      handleServerError(response, i18next.t(ERROR_MESSAGES.UPDATE_FAILED))
    }
  } catch (error) {
    handleServerError(error, i18next.t(ERROR_MESSAGES.UPDATE_FAILED))
  }
}

/**
 * Toggle channel status (enable/disable)
 */
export async function handleToggleChannelStatus(
  id: number,
  currentStatus: number,
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  if (currentStatus === CHANNEL_STATUS.ENABLED) {
    await handleDisableChannel(id, queryClient, onSuccess)
  } else {
    await handleEnableChannel(id, queryClient, onSuccess)
  }
}

export async function handleToggleChannelHidden(
  id: number,
  hidden: boolean,
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  try {
    const response = await updateChannelHidden(id, !hidden)
    if (response.success) {
      await refreshChannelVisibilityQueries(queryClient)
      toast.success(i18next.t(!hidden ? 'Channel hidden' : 'Channel unhidden'))
      onSuccess?.()
    } else {
      handleServerError(response, i18next.t(ERROR_MESSAGES.UPDATE_FAILED))
    }
  } catch (error) {
    handleServerError(error, i18next.t(ERROR_MESSAGES.UPDATE_FAILED))
  }
}

/**
 * Delete a channel
 */
export async function handleDeleteChannel(
  id: number,
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  try {
    const response = await deleteChannel(id)
    if (response.success) {
      toast.success(i18next.t(SUCCESS_MESSAGES.DELETED))
      invalidateChannelRoutingQueries(queryClient)
      onSuccess?.()
    } else {
      handleServerError(response, i18next.t(ERROR_MESSAGES.DELETE_FAILED))
    }
  } catch (error) {
    handleServerError(error, i18next.t(ERROR_MESSAGES.DELETE_FAILED))
  }
}

/**
 * Update a specific channel field (e.g., priority, weight)
 */
export async function handleUpdateChannelField(
  id: number,
  fieldName: string,
  value: number,
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  try {
    const response = await updateChannel(id, { [fieldName]: value })
    if (response.success) {
      // Show success toast with field name
      const fieldLabel =
        fieldName.charAt(0).toUpperCase() + fieldName.slice(1).toLowerCase()
      toast.success(
        i18next.t('{{field}} updated to {{value}}', {
          field: fieldLabel,
          value,
        })
      )
      invalidateChannelRoutingQueries(queryClient)
      onSuccess?.()
    } else {
      handleServerError(response, i18next.t(ERROR_MESSAGES.UPDATE_FAILED))
    }
  } catch (error) {
    handleServerError(error, i18next.t(ERROR_MESSAGES.UPDATE_FAILED))
  }
}

/**
 * Update a specific field for all channels with a tag
 */
export async function handleUpdateTagField(
  tag: string,
  fieldName: 'priority' | 'weight',
  value: number,
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  try {
    const params = { tag, [fieldName]: value }
    const response = await editTagChannels(params)
    if (response.success) {
      // Show success toast with field name
      const fieldLabel =
        fieldName.charAt(0).toUpperCase() + fieldName.slice(1).toLowerCase()
      toast.success(
        i18next.t('{{field}} updated to {{value}} for tag: {{tag}}', {
          field: fieldLabel,
          value,
          tag,
        })
      )
      queryClient?.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
      onSuccess?.()
    } else {
      handleServerError(response, i18next.t(ERROR_MESSAGES.UPDATE_FAILED))
    }
  } catch (error) {
    handleServerError(error, i18next.t(ERROR_MESSAGES.UPDATE_FAILED))
  }
}

/**
 * Test channel connectivity
 */
export async function handleTestChannel(
  id: number,
  options?: {
    channelName?: string
    testModel?: string
    endpointType?: string
    stream?: boolean
    keyIndex?: number
    keyEntryId?: string
    expectedRev?: number
    modelScope?: 'all'
    silent?: boolean
    signal?: AbortSignal
  },
  onTestComplete?: (
    success: boolean,
    responseTime?: number,
    error?: string,
    errorCode?: string,
    diagnostic?: ChannelTestDiagnostic
  ) => void
): Promise<void> {
  if (options?.signal?.aborted) return
  const hasKeyIndex =
    typeof options?.keyIndex === 'number' && options.keyIndex >= 0
  const payload =
    options &&
    (options.testModel ||
      options.endpointType ||
      options.stream ||
      hasKeyIndex ||
      options.keyEntryId)
      ? {
          ...(options.testModel ? { model: options.testModel } : {}),
          ...(options.endpointType
            ? { endpoint_type: options.endpointType }
            : {}),
          ...(options.stream ? { stream: true } : {}),
          ...(hasKeyIndex ? { key_index: options.keyIndex } : {}),
          ...(options.modelScope ? { model_scope: options.modelScope } : {}),
          ...(options.keyEntryId
            ? {
                key_entry_id: options.keyEntryId,
                expected_rev: options.expectedRev,
              }
            : {}),
        }
      : undefined

  try {
    const response = await testChannel(id, payload, options?.signal)
    if (options?.signal?.aborted) return
    const responseTime = getChannelTestResponseTime(response)
    const duration = formatChannelTestDuration(responseTime)
    const target = getChannelTestLabel(options)
    if (response.success) {
      if (!options?.silent) {
        toast.success(
          i18next.t('{{target}} test succeeded', { target }),
          duration
            ? {
                description: i18next.t('Response time: {{duration}}', {
                  duration,
                }),
              }
            : undefined
        )
      }
      onTestComplete?.(
        true,
        responseTime,
        undefined,
        undefined,
        getChannelTestDiagnostic(response)
      )
    } else {
      const errorMsg =
        getServerMessage(response) || i18next.t(ERROR_MESSAGES.TEST_FAILED)
      if (!options?.silent) {
        handleServerError(response, undefined, {
          title: i18next.t('{{target}} test failed', { target }),
          description: response.error_code
            ? `${errorMsg} (${response.error_code})`
            : errorMsg,
        })
      }
      onTestComplete?.(
        false,
        responseTime,
        errorMsg,
        response.error_code,
        getChannelTestDiagnostic(response)
      )
    }
  } catch (_error: unknown) {
    // A result for an abandoned identity never reaches the dialog.
    if (options?.signal?.aborted) return
    const err = _error as { response?: { data?: unknown } }
    const errorMsg =
      getServerMessage(err?.response?.data) ||
      i18next.t(ERROR_MESSAGES.TEST_FAILED)
    const target = getChannelTestLabel(options)
    if (!options?.silent) {
      handleServerError(_error, undefined, {
        title: i18next.t('{{target}} test failed', { target }),
        description: errorMsg,
      })
    }
    const diagnostic = getChannelTestDiagnostic(
      err?.response?.data as Partial<ChannelTestResponse> | undefined
    )
    onTestComplete?.(false, undefined, errorMsg, undefined, diagnostic)
  }
}

/**
 * Copy a channel
 */
export async function handleCopyChannel(
  id: number,
  params: CopyChannelParams,
  queryClient?: QueryClient,
  onSuccess?: (newId: number) => void
): Promise<void> {
  try {
    const response = await copyChannel(id, params)
    if (response.success) {
      toast.success(i18next.t(SUCCESS_MESSAGES.COPIED))
      queryClient?.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
      onSuccess?.(response.data?.id ?? 0)
    } else {
      handleServerError(response, i18next.t('Failed to copy channel'))
    }
  } catch (error) {
    handleServerError(error, i18next.t('Failed to copy channel'))
  }
}

// ============================================================================
// Batch Actions
// ============================================================================

/**
 * Batch delete channels
 */
export async function handleBatchDelete(
  ids: number[],
  queryClient?: QueryClient,
  onSuccess?: (deletedCount: number) => void
): Promise<void> {
  if (ids.length === 0) {
    toast.error(i18next.t('No channels selected'))
    return
  }

  try {
    const response = await batchDeleteChannels({ ids })
    if (response.success) {
      toast.success(
        i18next.t('{{count}} channel(s) deleted', {
          count: response.data || ids.length,
        })
      )
      queryClient?.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
      onSuccess?.(response.data || ids.length)
    } else {
      handleServerError(response, i18next.t(ERROR_MESSAGES.DELETE_FAILED))
    }
  } catch (error) {
    handleServerError(error, i18next.t(ERROR_MESSAGES.DELETE_FAILED))
  }
}

/**
 * Batch enable channels
 */
export async function handleBatchEnable(
  ids: number[],
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  if (ids.length === 0) {
    toast.error(i18next.t('No channels selected'))
    return
  }

  try {
    const response = await batchUpdateChannelStatus(ids, CHANNEL_STATUS.ENABLED)
    const successCount = response.success ? response.data || 0 : 0
    const failCount = ids.length - successCount

    if (successCount > 0) {
      toast.success(
        i18next.t('{{count}} channel(s) enabled', { count: successCount })
      )
      queryClient?.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
      onSuccess?.()
    }

    if (!response.success) {
      handleServerError(response, i18next.t('Failed to enable channels'))
    } else if (failCount > 0) {
      toast.error(
        i18next.t('{{count}} channel(s) failed to enable', { count: failCount })
      )
    }
  } catch (error) {
    handleServerError(error, i18next.t('Failed to enable channels'))
  }
}

/**
 * Batch disable channels
 */
export async function handleBatchDisable(
  ids: number[],
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  if (ids.length === 0) {
    toast.error(i18next.t('No channels selected'))
    return
  }

  try {
    const response = await batchUpdateChannelStatus(
      ids,
      CHANNEL_STATUS.MANUAL_DISABLED
    )
    const successCount = response.success ? response.data || 0 : 0
    const failCount = ids.length - successCount

    if (successCount > 0) {
      toast.success(
        i18next.t('{{count}} channel(s) disabled', { count: successCount })
      )
      queryClient?.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
      onSuccess?.()
    }

    if (!response.success) {
      handleServerError(response, i18next.t('Failed to disable channels'))
    } else if (failCount > 0) {
      toast.error(
        i18next.t('{{count}} channel(s) failed to disable', {
          count: failCount,
        })
      )
    }
  } catch (error) {
    handleServerError(error, i18next.t('Failed to disable channels'))
  }
}

/**
 * Batch set tag
 */
export async function handleBatchSetTag(
  ids: number[],
  tag: string | null,
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  if (ids.length === 0) {
    toast.error(i18next.t('No channels selected'))
    return
  }

  try {
    const response = await batchSetChannelTag({ ids, tag })
    if (response.success) {
      toast.success(i18next.t(SUCCESS_MESSAGES.TAG_SET))
      queryClient?.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
      onSuccess?.()
    } else {
      handleServerError(response, i18next.t('Failed to set tag'))
    }
  } catch (error) {
    handleServerError(error, i18next.t('Failed to set tag'))
  }
}

// ============================================================================
// Tag-Based Actions
// ============================================================================

/**
 * Enable all channels with a tag
 */
export async function handleEnableTagChannels(
  tag: string,
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  try {
    const response = await enableTagChannels(tag)
    if (response.success) {
      toast.success(
        i18next.t('Enabled all channels with tag: {{tag}}', { tag })
      )
      queryClient?.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
      onSuccess?.()
    } else {
      handleServerError(response, i18next.t('Failed to enable tag channels'))
    }
  } catch (error) {
    handleServerError(error, i18next.t('Failed to enable tag channels'))
  }
}

/**
 * Disable all channels with a tag
 */
export async function handleDisableTagChannels(
  tag: string,
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  try {
    const response = await disableTagChannels(tag)
    if (response.success) {
      toast.success(
        i18next.t('Disabled all channels with tag: {{tag}}', { tag })
      )
      queryClient?.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
      onSuccess?.()
    } else {
      handleServerError(response, i18next.t('Failed to disable tag channels'))
    }
  } catch (error) {
    handleServerError(error, i18next.t('Failed to disable tag channels'))
  }
}

// ============================================================================
// System Actions
// ============================================================================

/**
 * Delete all disabled channels
 */
export async function handleDeleteAllDisabled(
  queryClient?: QueryClient,
  onSuccess?: (deletedCount: number) => void
): Promise<void> {
  try {
    const response = await deleteDisabledChannels()
    if (response.success) {
      toast.success(
        i18next.t('{{count}} disabled channel(s) deleted', {
          count: response.data || 0,
        })
      )
      queryClient?.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
      onSuccess?.(response.data || 0)
    } else {
      handleServerError(
        response,
        i18next.t('Failed to delete disabled channels')
      )
    }
  } catch (error) {
    handleServerError(error, i18next.t('Failed to delete disabled channels'))
  }
}

/**
 * Repair channel consistency
 */
export async function handleFixAbilities(
  queryClient?: QueryClient,
  onSuccess?: (result: { success: number; fails: number }) => void
): Promise<void> {
  try {
    const response = await fixChannelAbilities()
    if (response.success && response.data) {
      toast.success(
        i18next.t(
          'Channel consistency repaired: {{success}} succeeded, {{fails}} failed',
          {
            success: response.data.success,
            fails: response.data.fails,
          }
        )
      )
      queryClient?.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
      onSuccess?.(response.data)
    } else {
      handleServerError(
        response,
        i18next.t('Failed to repair channel consistency')
      )
    }
  } catch (error) {
    handleServerError(error, i18next.t('Failed to repair channel consistency'))
  }
}

/**
 * Test all enabled channels
 */
export async function handleTestAllChannels(
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  try {
    const response = await testAllChannels()
    if (response.success) {
      toast.success(
        i18next.t(
          'Testing all enabled channels started. Please refresh to see results.'
        )
      )
      queryClient?.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
      onSuccess?.()
    } else {
      handleServerError(
        response,
        i18next.t('Failed to start testing all channels')
      )
    }
  } catch (error) {
    handleServerError(error, i18next.t('Failed to test all channels'))
  }
}

/** How often the progress of a balance update is checked. */
const BALANCE_UPDATE_POLL_MS = 15_000

/** Balance updates this page follows, so a second click adds no follower. */
const followedBalanceUpdates = new Set<string>()

/**
 * Follows an update of all balances until it ends. The list reloads whenever
 * more channels have been queried and once more at the end, which is then
 * reported. A failed progress check stops following after one last reload.
 */
async function followBalanceUpdate(
  taskId: string,
  queryClient?: QueryClient
): Promise<void> {
  const reloadList = () =>
    queryClient?.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
  let reloadedAt = 0
  for (;;) {
    await new Promise((resolve) => setTimeout(resolve, BALANCE_UPDATE_POLL_MS))
    if (!focusManager.isFocused()) continue
    let task: ChannelBalanceTask | null | undefined
    try {
      const response = await getChannelBalanceTask(taskId)
      task = response.success ? response.data : null
    } catch {
      task = null
    }
    if (!task) {
      void reloadList()
      return
    }
    const processed = task.state?.processed ?? 0
    const ended = task.status === 'succeeded' || task.status === 'failed'
    if (ended || processed > reloadedAt) {
      reloadedAt = processed
      void reloadList()
    }
    if (task.status === 'succeeded') {
      toast.success(i18next.t('All balances updated'))
      return
    }
    if (task.status === 'failed') {
      toast.error(i18next.t('Balance update failed'), {
        description: task.error || undefined,
      })
      return
    }
  }
}

/**
 * Update balance for all enabled channels. The server runs the update in the
 * background; the list follows its progress until it ends. A run already in
 * progress is reported and followed the same way.
 */
export async function handleUpdateAllBalances(
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  try {
    const response = await updateAllChannelsBalance()
    if (!response.success) {
      handleServerError(response, i18next.t('Failed to update all balances'))
      return
    }
    if (response.data?.started === false) {
      toast.info(
        getServerMessage(response) ||
          i18next.t('A balance update is already running')
      )
    } else {
      toast.success(
        i18next.t(
          'Balances are updating in the background. The list will refresh on its own.'
        )
      )
      onSuccess?.()
    }
    const taskId = response.data?.task_id
    if (taskId && !followedBalanceUpdates.has(taskId)) {
      followedBalanceUpdates.add(taskId)
      void followBalanceUpdate(taskId, queryClient).finally(() =>
        followedBalanceUpdates.delete(taskId)
      )
    }
  } catch (error) {
    handleServerError(error, i18next.t('Failed to update all balances'))
  }
}
