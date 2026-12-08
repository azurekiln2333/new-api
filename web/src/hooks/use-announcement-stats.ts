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
  useMutation,
  useMutationState,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { useCallback } from 'react'
import { useTranslation } from 'react-i18next'

import {
  getAnnouncementStats,
  isAnnouncementId,
  markAnnouncementRead,
  setAnnouncementLike,
  type AnnouncementStatsMap,
} from '@/lib/announcement-stats'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

type AnnouncementWrite = {
  id: number
  viewerKey: string
  liked?: boolean
}

/** One cache and shared write state for every announcement surface. */
export function useAnnouncementStats(enabled: boolean) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  const signedIn = isAnnouncementId(userId)
  const viewerKey = signedIn ? JSON.stringify([userId, sessionId]) : null
  const queryKey = ['announcements', 'stats', userId, sessionId] as const
  const writeKey = ['announcements', 'write', userId, sessionId] as const
  const pendingIds = useMutationState({
    filters: { mutationKey: writeKey, status: 'pending' },
    select: (mutation) =>
      (mutation.state.variables as AnnouncementWrite | undefined)?.id,
  })
  const query = useQuery({
    queryKey,
    queryFn: ({ signal }) => getAnnouncementStats(signal),
    enabled: enabled && signedIn && pendingIds.length === 0,
    staleTime: 30_000,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const isCurrent = useCallback((expectedViewer: string) => {
    const auth = useAuthStore.getState().auth
    const currentUserId = auth.user?.id
    return (
      isAnnouncementId(currentUserId) &&
      JSON.stringify([currentUserId, auth.session?.sid]) === expectedViewer
    )
  }, [])

  const like = useMutation({
    mutationKey: writeKey,
    mutationFn: (operation: AnnouncementWrite) => {
      if (!isCurrent(operation.viewerKey)) {
        throw new Error('Announcement viewer changed')
      }
      return setAnnouncementLike(operation.id, operation.liked === true)
    },
    onMutate: async (operation) => {
      await client.cancelQueries({ queryKey, exact: true })
      const snapshot = client.getQueryData<AnnouncementStatsMap>(queryKey)
      const previous = snapshot?.[operation.id]
      if (!isCurrent(operation.viewerKey) || !previous) return undefined
      client.setQueryData<AnnouncementStatsMap>(queryKey, (current) => {
        if (!current) return current
        return {
          ...current,
          [operation.id]: {
            ...previous,
            likes: Math.max(0, previous.likes + (operation.liked ? 1 : -1)),
            liked_by_me: operation.liked === true,
          },
        }
      })
      return previous
    },
    onSuccess: (result, operation) => {
      if (!isCurrent(operation.viewerKey)) return
      client.setQueryData<AnnouncementStatsMap>(queryKey, (current) => {
        if (!current?.[operation.id]) return current
        return {
          ...current,
          [operation.id]: {
            ...current[operation.id],
            likes: result.likes,
            liked_by_me: result.liked_by_me,
          },
        }
      })
    },
    onError: (error, operation, previous) => {
      if (!isCurrent(operation.viewerKey)) return
      if (previous) {
        client.setQueryData<AnnouncementStatsMap>(queryKey, (current) => {
          if (!current?.[operation.id]) return current
          return {
            ...current,
            [operation.id]: {
              ...current[operation.id],
              likes: previous.likes,
              liked_by_me: previous.liked_by_me,
            },
          }
        })
      }
      handleServerError(error, t('Failed to update announcement like'))
    },
    retry: false,
    meta: { errorToast: false },
  })
  const read = useMutation({
    mutationKey: writeKey,
    mutationFn: (operation: AnnouncementWrite) => {
      if (!isCurrent(operation.viewerKey)) {
        throw new Error('Announcement viewer changed')
      }
      return markAnnouncementRead(operation.id)
    },
    onSuccess: async (result, operation) => {
      if (!isCurrent(operation.viewerKey)) return
      await client.cancelQueries({ queryKey, exact: true })
      if (!isCurrent(operation.viewerKey)) return
      if (client.getQueryState(queryKey)?.status !== 'success') {
        // A read cannot turn a failed or missing batch snapshot into partial data.
        void client.invalidateQueries({ queryKey, exact: true })
        return
      }
      client.setQueryData<AnnouncementStatsMap>(queryKey, (current) => {
        if (!current?.[operation.id]) return current
        return {
          ...current,
          [operation.id]: { ...current[operation.id], reads: result.reads },
        }
      })
    },
    retry: false,
    meta: { errorToast: false },
  })
  const { mutate: recordRead } = read
  const markRead = useCallback(
    (id: number) => {
      if (isAnnouncementId(id) && viewerKey && isCurrent(viewerKey)) {
        recordRead({ id, viewerKey })
      }
    },
    [isCurrent, viewerKey, recordRead]
  )

  return {
    stats: signedIn && query.isSuccess ? query.data : undefined,
    viewerKey,
    pendingIds,
    markRead,
    toggleLike: (id: number) => {
      if (!enabled || !viewerKey || !isCurrent(viewerKey) || !query.isSuccess) {
        return
      }
      const current = client.getQueryData<AnnouncementStatsMap>(queryKey)?.[id]
      const pending = client.getMutationCache().findAll({
        mutationKey: writeKey,
        status: 'pending',
      })
      if (
        !isAnnouncementId(id) ||
        !current ||
        pending.some(
          (mutation) =>
            (mutation.state.variables as AnnouncementWrite | undefined)?.id ===
            id
        )
      ) {
        return
      }
      like.mutate({ id, viewerKey, liked: !current.liked_by_me })
    },
  }
}
