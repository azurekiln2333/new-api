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

export type ChannelFingerprintWhitelistPair = {
  channel_id: number
  model_name: string
}

export type ChannelFingerprintSettings = {
  enabled: boolean
  interval_hours: number
  concurrency: number
  whitelist: ChannelFingerprintWhitelistPair[]
}

type Response<T> = { success: boolean; message?: string; data: T }

export async function getChannelFingerprintSettings(signal?: AbortSignal) {
  const response = await api.get<Response<ChannelFingerprintSettings>>(
    '/api/option/channel_fingerprints',
    { signal }
  )
  return requireServerSuccess(response.data).data
}

export async function saveChannelFingerprintSettings(
  settings: ChannelFingerprintSettings
) {
  const response = await api.put<Response<ChannelFingerprintSettings>>(
    '/api/option/channel_fingerprints',
    settings
  )
  return requireServerSuccess(response.data).data
}
