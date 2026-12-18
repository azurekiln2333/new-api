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
  CancelledError,
  useMutation,
  useMutationState,
  useQuery,
  useQueryClient,
  type UseMutationOptions,
} from '@tanstack/react-query'
import { useCallback, useEffect, useMemo, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { getFreshAuthHeaders } from '@/lib/auth-session'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import {
  getNoticeStats,
  isNoticeHash,
  markNoticeRead,
  setNoticeLike,
  type NoticeStats,
} from './notice-stats'

type NoticeWrite = {
  kind: 'read' | 'like'
  noticeHash: string
  viewerKey: string
  liked?: boolean
}

function currentNoticeViewer(): string | null {
  const auth = useAuthStore.getState().auth
  const userId = auth.user?.id
  if (
    !Number.isSafeInteger(userId) ||
    (userId ?? 0) <= 0 ||
    !auth.accessToken ||
    !auth.session?.sid
  ) {
    return null
  }
  return JSON.stringify([userId, auth.session.sid])
}

/** Viewer-specific state stays in memory, never in the local unread store. */
export function useNoticeStats(
  noticeHash: string,
  active: boolean,
  refreshRevision?: () => Promise<boolean>
) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  const hasAccessToken = useAuthStore((state) => !!state.auth.accessToken)
  const viewerKey =
    Number.isSafeInteger(userId) &&
    (userId ?? 0) > 0 &&
    sessionId &&
    hasAccessToken
      ? JSON.stringify([userId, sessionId])
      : null
  const queryKey = useMemo(
    () => ['notice', 'stats', noticeHash, viewerKey] as const,
    [noticeHash, viewerKey]
  )
  const mutationKey = useMemo(
    () => ['notice', 'write', noticeHash, viewerKey] as const,
    [noticeHash, viewerKey]
  )
  const writes = useMutationState({
    filters: { mutationKey, exact: true },
    select: (write) => ({
      status: write.state.status,
      kind: (write.state.variables as NoticeWrite | undefined)?.kind,
    }),
  })
  const readPending = writes.some(
    (write) => write.status === 'pending' && write.kind === 'read'
  )
  const likePending = writes.some(
    (write) => write.status === 'pending' && write.kind === 'like'
  )
  const pending = readPending || likePending
  const query = useQuery({
    queryKey,
    queryFn: async ({ signal }) => {
      if (currentNoticeViewer() !== viewerKey) {
        throw new CancelledError({ silent: true })
      }
      const result = await getNoticeStats(noticeHash, signal)
      if (currentNoticeViewer() !== viewerKey) {
        throw new CancelledError({ silent: true })
      }
      return result
    },
    enabled: active && isNoticeHash(noticeHash) && !pending,
    staleTime: 30_000,
    refetchOnWindowFocus: false,
    retry: false,
    meta: { errorToast: false },
  })
  const mutationOptions: UseMutationOptions<
    NoticeStats,
    Error,
    NoticeWrite,
    NoticeStats | undefined
  > = {
    mutationKey,
    mutationFn: async (operation: NoticeWrite) => {
      if (currentNoticeViewer() !== operation.viewerKey) {
        throw new CancelledError({ silent: true })
      }
      // Axios attaches credentials asynchronously. Abort if the account or
      // session changes before dispatch; never replay this write after a 401.
      const controller = new AbortController()
      const unsubscribe = useAuthStore.subscribe(() => {
        if (currentNoticeViewer() !== operation.viewerKey) controller.abort()
      })
      try {
        await getFreshAuthHeaders(controller.signal)
        if (currentNoticeViewer() !== operation.viewerKey) controller.abort()
        controller.signal.throwIfAborted()
        return operation.kind === 'read'
          ? await markNoticeRead(operation.noticeHash, controller.signal)
          : await setNoticeLike(
              operation.noticeHash,
              operation.liked === true,
              controller.signal
            )
      } finally {
        unsubscribe()
      }
    },
    onMutate: async (operation) => {
      const key = ['notice', 'stats', operation.noticeHash, operation.viewerKey]
      await client.cancelQueries({ queryKey: key, exact: true })
      const previous = client.getQueryData<NoticeStats>(key)
      if (
        operation.kind !== 'like' ||
        !previous ||
        currentNoticeViewer() !== operation.viewerKey
      ) {
        return undefined
      }
      client.setQueryData<NoticeStats>(key, {
        ...previous,
        likes: Math.max(0, previous.likes + (operation.liked ? 1 : -1)),
        liked_by_me: operation.liked === true,
      })
      return previous
    },
    onSuccess: (result, operation) => {
      const key = ['notice', 'stats', operation.noticeHash, operation.viewerKey]
      if (currentNoticeViewer() !== operation.viewerKey) {
        client.removeQueries({ queryKey: key, exact: true })
        return
      }
      client.setQueryData<NoticeStats>(key, (current) => {
        if (!current) return current
        // Reads and likes are independent, including when another mounted
        // surface has already changed the other field.
        return operation.kind === 'read'
          ? { ...current, reads: result.reads, read_by_me: result.read_by_me }
          : { ...current, likes: result.likes, liked_by_me: result.liked_by_me }
      })
    },
    onError: (error, operation, previous) => {
      const key = ['notice', 'stats', operation.noticeHash, operation.viewerKey]
      if (previous && operation.kind === 'like') {
        client.setQueryData<NoticeStats>(key, (current) => {
          if (!current) return current
          return {
            ...current,
            likes: previous.likes,
            liked_by_me: previous.liked_by_me,
          }
        })
      }
      if (currentNoticeViewer() !== operation.viewerKey) return
      const fallback =
        operation.kind === 'read'
          ? t('Failed to mark notice as read')
          : t('Failed to update notice like')
      handleServerError(error, fallback)
    },
    retry: false,
    meta: { errorToast: false },
  }
  const { mutate: mutateRead } = useMutation(mutationOptions)
  const { mutate: mutateLike } = useMutation(mutationOptions)
  const submit = useCallback(
    (kind: NoticeWrite['kind'], retryRead = false) => {
      if (!active || !viewerKey || !isNoticeHash(noticeHash)) return
      if (
        currentNoticeViewer() !== viewerKey ||
        client.getQueryState(queryKey)?.status !== 'success'
      ) {
        return
      }
      const current = client.getQueryData<NoticeStats>(queryKey)
      if (!current || current.notice_hash !== noticeHash) return
      const operations = client.getMutationCache().findAll({
        mutationKey,
        exact: true,
      })
      if (
        operations.some(
          (write) =>
            write.state.status === 'pending' &&
            (write.state.variables as NoticeWrite | undefined)?.kind === kind
        )
      ) {
        return
      }
      if (kind === 'read') {
        if (current.read_by_me) return
        // Scroll/resize/StrictMode cannot loop a failed read request. The user
        // can retry explicitly; the server enforces one read per revision.
        if (
          !retryRead &&
          operations.some(
            (write) =>
              (write.state.variables as NoticeWrite | undefined)?.kind ===
              'read'
          )
        ) {
          return
        }
      }
      const mutate = kind === 'read' ? mutateRead : mutateLike
      mutate({
        kind,
        noticeHash,
        viewerKey,
        liked: kind === 'like' ? !current.liked_by_me : undefined,
      })
    },
    [
      active,
      viewerKey,
      noticeHash,
      client,
      queryKey,
      mutationKey,
      mutateRead,
      mutateLike,
    ]
  )
  const markRead = useCallback(() => submit('read'), [submit])
  const currentRevision = useRef(false)
  useEffect(() => {
    currentRevision.current = active
    return () => {
      currentRevision.current = false
    }
  }, [active, noticeHash, viewerKey])
  const refresh = useMutation({
    mutationFn: async () => {
      if (!currentRevision.current || currentNoticeViewer() !== viewerKey) {
        return
      }
      // The cached body and current stats can belong to different revisions.
      // Refresh the body first; a changed body remounts the host panel with its
      // new hash instead of retrying statistics against the obsolete hash.
      const unchanged = refreshRevision ? await refreshRevision() : true
      if (
        !unchanged ||
        !currentRevision.current ||
        currentNoticeViewer() !== viewerKey
      ) {
        return
      }
      await query.refetch({ throwOnError: true })
    },
    onError: (error) => {
      if (!currentRevision.current || currentNoticeViewer() !== viewerKey) {
        return
      }
      handleServerError(error, t('Notice activity is unavailable'))
    },
    retry: false,
    meta: { errorToast: false },
  })
  const stats = active && query.isSuccess ? query.data : undefined

  return {
    stats,
    viewerKey,
    pending: pending || refresh.isPending,
    readPending,
    likePending,
    readFailed:
      !stats?.read_by_me &&
      writes.some((write) => write.status === 'error' && write.kind === 'read'),
    loading: active && isNoticeHash(noticeHash) && query.isPending,
    failed: query.isError,
    retrying: refresh.isPending,
    retry: () => {
      if (!refresh.isPending) refresh.mutate()
    },
    markRead,
    retryRead: () => submit('read', true),
    toggleLike: () => submit('like'),
  }
}
