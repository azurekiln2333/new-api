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
import { requireServerSuccess } from '@/lib/server-error-message'

import type {
  ModelKeyRouteApplyGlobal,
  ModelKeyRouteGlobalPreview,
  ModelKeyRouteOrder,
  ModelKeyRouteReset,
  ModelKeyRouteSave,
  ModelKeyRouteSettings,
  ModelKeyRouteSettingsBatch,
} from './types'

type ModelKeyRouteResponse<T = ModelKeyRouteOrder> = {
  success: boolean
  message?: string
  data: T
}

export async function getModelKeyRouteOrder(
  model: string,
  group: string,
  signal?: AbortSignal
): Promise<ModelKeyRouteOrder> {
  const response = await api.get<ModelKeyRouteResponse>(
    '/api/channel/model_key_route/order',
    { params: { model, group }, signal, disableDuplicate: true }
  )
  return requireServerSuccess(response.data).data
}

export async function getModelKeyRouteGlobalPreview(
  model: string,
  group: string,
  signal?: AbortSignal
): Promise<ModelKeyRouteGlobalPreview> {
  const response = await api.get<
    ModelKeyRouteResponse<ModelKeyRouteGlobalPreview>
  >('/api/channel/model_key_route/order', {
    params: { model, group, global_preview: 'true' },
    signal,
    disableDuplicate: true,
  })
  return requireServerSuccess(response.data).data
}

export async function applyModelKeyRouteGlobal(
  request: ModelKeyRouteApplyGlobal,
  signal?: AbortSignal
): Promise<ModelKeyRouteOrder> {
  const response = await api.post<ModelKeyRouteResponse>(
    '/api/channel/model_key_route/apply_global',
    request,
    { signal }
  )
  return requireServerSuccess(response.data).data
}

export async function saveModelKeyRouteOrder(
  request: ModelKeyRouteSave,
  signal?: AbortSignal
): Promise<ModelKeyRouteOrder> {
  const response = await api.post<ModelKeyRouteResponse>(
    '/api/channel/model_key_route/order',
    request,
    { signal }
  )
  return requireServerSuccess(response.data).data
}

export async function saveModelKeyRouteSettings(
  request: ModelKeyRouteSettings,
  signal?: AbortSignal
): Promise<ModelKeyRouteOrder> {
  const response = await api.post<ModelKeyRouteResponse>(
    '/api/channel/model_key_route/settings',
    request,
    { signal }
  )
  return requireServerSuccess(response.data).data
}

export async function saveModelKeyRouteSettingsBatch(
  request: ModelKeyRouteSettingsBatch,
  signal?: AbortSignal
): Promise<ModelKeyRouteOrder> {
  const response = await api.post<ModelKeyRouteResponse>(
    '/api/channel/model_key_route/settings/batch',
    request,
    { signal }
  )
  return requireServerSuccess(response.data).data
}

export async function resetModelKeyRouteOrder(
  request: ModelKeyRouteReset,
  signal?: AbortSignal
): Promise<ModelKeyRouteOrder> {
  const response = await api.post<ModelKeyRouteResponse>(
    '/api/channel/model_key_route/reset',
    request,
    { signal }
  )
  return requireServerSuccess(response.data).data
}
