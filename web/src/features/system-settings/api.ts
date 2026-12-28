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

import type {
  ConfirmPaymentComplianceResponse,
  FetchUpstreamRatiosRequest,
  LogCleanupTask,
  LogStorageSummaryData,
  SystemOptionsResponse,
  SystemTaskListResponse,
  SystemTaskFilters,
  SystemTaskResponse,
  UpdateOptionRequest,
  UpdateOptionResponse,
  UpdatePasskeyDomainsRequest,
  UpdatePasskeyDomainsResponse,
  UpstreamChannelsResponse,
  UpstreamRatiosResponse,
  UsageStatisticsVerificationTask,
  WorkerConnectionTestResponse,
} from './types'

export async function getLogStorageSummary(signal?: AbortSignal) {
  const res = await api.get<{
    success: boolean
    data: LogStorageSummaryData
  }>('/api/option/log_storage', { signal })
  return res.data
}

export async function getSystemOptions() {
  const res = await api.get<SystemOptionsResponse>('/api/option/')
  return res.data
}

export async function updateSystemOption(request: UpdateOptionRequest) {
  const res = await api.put<UpdateOptionResponse>('/api/option/', request)
  return res.data
}

export async function updateSystemOptionsBatch(options: UpdateOptionRequest[]) {
  const res = await api.put<UpdateOptionResponse>('/api/option/batch', {
    options,
  })
  return res.data
}

export async function updatePasskeyDomains(
  request: UpdatePasskeyDomainsRequest
) {
  const res = await api.put<UpdatePasskeyDomainsResponse>(
    '/api/option/passkey/domains',
    request,
    {
      validateStatus: (status) =>
        (status >= 200 && status < 300) || status === 409,
    }
  )
  return res.data
}

export async function confirmPaymentCompliance() {
  const res = await api.post<ConfirmPaymentComplianceResponse>(
    '/api/option/payment_compliance',
    { confirmed: true }
  )
  return res.data
}

export async function testWorkerConnection() {
  const res = await api.post<WorkerConnectionTestResponse>(
    '/api/option/worker/test'
  )
  return res.data
}

export async function startLogCleanupTask(
  targetTimestamp: number,
  signal?: AbortSignal
) {
  const res = await api.post<SystemTaskResponse<LogCleanupTask>>(
    '/api/system-task/log-cleanup',
    null,
    {
      params: { target_timestamp: targetTimestamp },
      signal,
    }
  )
  return res.data
}

export async function getCurrentLogCleanupTask(signal?: AbortSignal) {
  const res = await api.get<SystemTaskResponse<LogCleanupTask | null>>(
    '/api/system-task/current',
    {
      params: { type: 'log_cleanup' },
      signal,
    }
  )
  return res.data
}

export async function getSystemTask<TTask = LogCleanupTask>(
  taskId: string,
  signal?: AbortSignal
) {
  const res = await api.get<SystemTaskResponse<TTask>>(
    `/api/system-task/${taskId}`,
    { signal }
  )
  return res.data
}

export async function startUsageStatisticsVerification(
  targetTimestamp?: number,
  signal?: AbortSignal
) {
  const res = await api.post<
    SystemTaskResponse<UsageStatisticsVerificationTask>
  >('/api/system/tasks/usage-statistics-verify', null, {
    params:
      targetTimestamp === undefined
        ? undefined
        : { target_timestamp: targetTimestamp },
    signal,
  })
  return res.data
}

export async function getCurrentUsageStatisticsVerification(
  signal?: AbortSignal
) {
  const res = await api.get<
    SystemTaskResponse<UsageStatisticsVerificationTask | null>
  >('/api/system-task/current', {
    params: { type: 'usage_statistics_verify' },
    signal,
  })
  return res.data
}

export async function listSystemTasks(
  limit = 20,
  filters: SystemTaskFilters = {}
) {
  const res = await api.get<SystemTaskListResponse>('/api/system-task/list', {
    params: { limit, ...filters },
  })
  return res.data
}

export async function resetModelRatios() {
  const res = await api.post<UpdateOptionResponse>(
    '/api/option/rest_model_ratio'
  )
  return res.data
}

export async function getUpstreamChannels(signal?: AbortSignal) {
  const res = await api.get<UpstreamChannelsResponse>(
    '/api/ratio_sync/channels',
    { signal }
  )
  return res.data
}

export async function fetchUpstreamRatios(request: FetchUpstreamRatiosRequest) {
  const res = await api.post<UpstreamRatiosResponse>(
    '/api/ratio_sync/fetch',
    request
  )
  return res.data
}
