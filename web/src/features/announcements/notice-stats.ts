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

export interface NoticeStats {
  notice_hash: string
  reads: number
  likes: number
  read_by_me: boolean
  liked_by_me: boolean
}

interface NoticeStatsResponse {
  success: boolean
  data: NoticeStats
}

export function isNoticeHash(value: unknown): value is string {
  return typeof value === 'string' && /^[a-f0-9]{64}$/.test(value)
}

export async function hashNotice(notice: string): Promise<string> {
  const content = notice.trim()
  if (!globalThis.crypto?.subtle) {
    // Match the existing password-encryption HTTP-intranet fallback without
    // adding a dependency or loading forge on the usual HTTPS path.
    const forge = await import('node-forge')
    const digest = forge.md.sha256.create()
    digest.update(content, 'utf8')
    return digest.digest().toHex()
  }
  const bytes = new TextEncoder().encode(content)
  const digest = await globalThis.crypto.subtle.digest('SHA-256', bytes)
  return Array.from(new Uint8Array(digest), (byte) =>
    byte.toString(16).padStart(2, '0')
  ).join('')
}

function validateNoticeStats(
  data: NoticeStats,
  expectedHash: string
): NoticeStats {
  if (
    !data ||
    !isNoticeHash(data.notice_hash) ||
    data.notice_hash !== expectedHash ||
    !Number.isSafeInteger(data.reads) ||
    data.reads < 0 ||
    !Number.isSafeInteger(data.likes) ||
    data.likes < 0 ||
    typeof data.read_by_me !== 'boolean' ||
    typeof data.liked_by_me !== 'boolean'
  ) {
    throw createServerError({ message_key: 'Notice activity is unavailable' })
  }
  return data
}

export async function getNoticeStats(
  noticeHash: string,
  signal: AbortSignal
): Promise<NoticeStats> {
  const response = await api.get<NoticeStatsResponse>('/api/notice/stats', {
    signal,
  })
  return validateNoticeStats(
    requireServerSuccess(response.data).data,
    noticeHash
  )
}

export async function markNoticeRead(
  noticeHash: string,
  signal: AbortSignal
): Promise<NoticeStats> {
  const response = await api.post<NoticeStatsResponse>(
    '/api/notice/read',
    { notice_hash: noticeHash },
    { signal, skipAuthRefresh: true }
  )
  return validateNoticeStats(
    requireServerSuccess(response.data).data,
    noticeHash
  )
}

export async function setNoticeLike(
  noticeHash: string,
  liked: boolean,
  signal: AbortSignal
): Promise<NoticeStats> {
  const url = '/api/notice/like'
  const response = liked
    ? await api.post<NoticeStatsResponse>(
        url,
        { notice_hash: noticeHash },
        { signal, skipAuthRefresh: true }
      )
    : await api.delete<NoticeStatsResponse>(url, {
        data: { notice_hash: noticeHash },
        signal,
        skipAuthRefresh: true,
      })
  return validateNoticeStats(
    requireServerSuccess(response.data).data,
    noticeHash
  )
}
