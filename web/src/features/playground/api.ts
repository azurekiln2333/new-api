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
import { api } from '@/lib/api'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

import { API_ENDPOINTS } from './constants'
import type {
  ChatCompletionRequest,
  ChatCompletionResponse,
  ModelOption,
  GroupOption,
} from './types'

export type PlaygroundChannelOption = {
  id: number
  name: string
  models: string[]
}

export type PlaygroundChannelCandidate = {
  id: number
  name: string
}

export type PlaygroundChannelOptionsPage = {
  items: PlaygroundChannelCandidate[]
  next_cursor: number | null
  has_more: boolean
}

function isPositiveInteger(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value > 0
}

function decodePlaygroundChannelOptions(
  value: unknown,
  pageSize: number,
  cursor?: number
): PlaygroundChannelOptionsPage {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    throw createServerError({ message: 'Failed to load playground channels' })
  }
  const data = value as Record<string, unknown>
  if (
    !Array.isArray(data.items) ||
    data.items.length > pageSize ||
    typeof data.has_more !== 'boolean'
  ) {
    throw createServerError({ message: 'Failed to load playground channels' })
  }
  let previousId = cursor
  const items = data.items.map((item) => {
    if (!item || typeof item !== 'object' || Array.isArray(item)) {
      throw createServerError({ message: 'Failed to load playground channels' })
    }
    const candidate = item as Record<string, unknown>
    if (
      !isPositiveInteger(candidate.id) ||
      typeof candidate.name !== 'string' ||
      (previousId !== undefined && candidate.id >= previousId)
    ) {
      throw createServerError({ message: 'Failed to load playground channels' })
    }
    previousId = candidate.id
    return { id: candidate.id, name: candidate.name }
  })
  const nextCursor = data.next_cursor
  const lastItem = items.at(-1)
  if (
    (nextCursor !== null && !isPositiveInteger(nextCursor)) ||
    data.has_more !== (nextCursor !== null) ||
    (cursor !== undefined && nextCursor !== null && nextCursor >= cursor) ||
    (lastItem !== undefined && nextCursor !== null && nextCursor > lastItem.id)
  ) {
    throw createServerError({ message: 'Failed to load playground channels' })
  }
  return {
    items,
    next_cursor: nextCursor as number | null,
    has_more: data.has_more,
  }
}

function decodeSelectedPlaygroundChannel(
  value: unknown
): PlaygroundChannelOption | null {
  if (value === null) return null
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    throw createServerError({ message: 'Failed to load playground channels' })
  }
  const channel = value as Record<string, unknown>
  if (
    !isPositiveInteger(channel.id) ||
    typeof channel.name !== 'string' ||
    !Array.isArray(channel.models) ||
    !channel.models.every((model) => typeof model === 'string')
  ) {
    throw createServerError({ message: 'Failed to load playground channels' })
  }
  return {
    id: channel.id,
    name: channel.name,
    models: channel.models,
  }
}

export async function getPlaygroundChannelOptions(
  group: string,
  params: { page_size?: number; cursor?: number; keyword?: string } = {},
  signal?: AbortSignal
): Promise<PlaygroundChannelOptionsPage> {
  if (
    (params.page_size !== undefined &&
      (!Number.isSafeInteger(params.page_size) ||
        params.page_size < 1 ||
        params.page_size > 100)) ||
    (params.cursor !== undefined && !isPositiveInteger(params.cursor))
  ) {
    throw createServerError({ message: 'Failed to load playground channels' })
  }
  const { data } = await api.get<{ success?: boolean; data?: unknown }>(
    '/pg/channels/options',
    { params: { group, ...params }, signal }
  )
  requireServerSuccess(data)
  if (data?.success !== true) {
    throw createServerError({ message: 'Failed to load playground channels' })
  }
  return decodePlaygroundChannelOptions(
    data.data,
    params.page_size ?? 30,
    params.cursor
  )
}

export async function getSelectedPlaygroundChannel(
  group: string,
  channelId: number,
  signal?: AbortSignal
): Promise<PlaygroundChannelOption | null> {
  if (!isPositiveInteger(channelId)) {
    throw createServerError({ message: 'Failed to load playground channels' })
  }
  const { data } = await api.get<{ success?: boolean; data?: unknown }>(
    '/pg/channels/selected',
    { params: { group, channel_id: channelId }, signal }
  )
  requireServerSuccess(data)
  if (data?.success !== true) {
    throw createServerError({ message: 'Failed to load playground channels' })
  }
  const selected = decodeSelectedPlaygroundChannel(data.data)
  if (selected !== null && selected.id !== channelId) {
    throw createServerError({ message: 'Failed to load playground channels' })
  }
  return selected
}

export async function getPlaygroundChannels(
  group: string,
  signal?: AbortSignal
): Promise<PlaygroundChannelOption[]> {
  const { data } = await api.get<{
    success?: boolean
    data?: PlaygroundChannelOption[]
  }>('/pg/channels', { params: { group }, signal })
  requireServerSuccess(data)
  if (data?.success !== true || !Array.isArray(data.data)) {
    throw createServerError({
      message_key: 'Failed to load playground channels',
    })
  }
  return data.data
}

/**
 * Send chat completion request (non-streaming)
 */
export async function sendChatCompletion(
  payload: ChatCompletionRequest,
  signal?: AbortSignal
): Promise<ChatCompletionResponse> {
  const res = await api.post(API_ENDPOINTS.CHAT_COMPLETIONS, payload, {
    signal,
    skipErrorHandler: true,
  } as Record<string, unknown>)
  return res.data
}

/**
 * Get user available models
 */
export async function getUserModels(
  group: string,
  signal?: AbortSignal
): Promise<ModelOption[]> {
  const res = await api.get(API_ENDPOINTS.USER_MODELS, {
    params: { group },
    signal,
  })
  const { data } = res
  requireServerSuccess(data)

  if (!data.success || !Array.isArray(data.data)) {
    return []
  }

  return data.data.map((model: string) => ({
    label: model,
    value: model,
  }))
}

/**
 * Get user groups
 */
export async function getUserGroups(
  signal?: AbortSignal
): Promise<GroupOption[]> {
  const res = await api.get(API_ENDPOINTS.USER_GROUPS, { signal })
  const { data } = res
  requireServerSuccess(data)

  if (!data.success || !data.data) {
    return []
  }

  const groupData = data.data as Record<
    string,
    { desc: string; ratio: number | string }
  >

  // label is for button display (name only); desc is for dropdown content
  return Object.entries(groupData).map(([group, info]) => ({
    label: group,
    value: group,
    ratio: info.ratio,
    desc: info.desc,
  }))
}
