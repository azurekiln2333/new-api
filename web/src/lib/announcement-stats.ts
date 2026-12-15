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

export interface AnnouncementStats {
  reads: number
  likes: number
  liked_by_me: boolean
}

export type AnnouncementStatsMap = Record<string, AnnouncementStats>

interface AnnouncementResponse<T> {
  success: boolean
  data: T
}

/** Legacy entries without a numeric published ID have no interaction identity. */
export function isAnnouncementId(id: unknown): id is number {
  return typeof id === 'number' && Number.isSafeInteger(id) && id > 0
}

export async function getAnnouncementStats(
  signal: AbortSignal
): Promise<AnnouncementStatsMap> {
  const response = await api.get<AnnouncementResponse<AnnouncementStatsMap>>(
    '/api/announcements/stats',
    { signal }
  )
  const data = requireServerSuccess(response.data).data
  if (!data || typeof data !== 'object' || Array.isArray(data)) {
    throw new Error('Invalid announcement statistics response')
  }
  return data
}

export async function markAnnouncementRead(
  id: number
): Promise<AnnouncementStats> {
  const response = await api.post<AnnouncementResponse<AnnouncementStats>>(
    `/api/announcements/${id}/read`
  )
  return requireServerSuccess(response.data).data
}

export async function setAnnouncementLike(
  id: number,
  liked: boolean
): Promise<AnnouncementStats> {
  const url = `/api/announcements/${id}/like`
  const response = liked
    ? await api.post<AnnouncementResponse<AnnouncementStats>>(url)
    : await api.delete<AnnouncementResponse<AnnouncementStats>>(url)
  return requireServerSuccess(response.data).data
}
