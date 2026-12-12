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
*/
import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useDebounce } from '@/hooks/use-debounce'
import { handleServerError } from '@/lib/handle-server-error'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  getPlaygroundChannelOptions,
  getSelectedPlaygroundChannel,
  getUserGroups,
  getUserModels,
} from '../api'
import {
  canSelectPlaygroundChannel,
  getGroupFallback,
  getModelFallback,
  getOptionLoadErrorMessage,
  shouldClearModelForGroup,
} from '../lib'
import type { GroupOption, ModelOption, PlaygroundConfig } from '../types'

const EMPTY_MODELS: ModelOption[] = []
const EMPTY_GROUPS: GroupOption[] = []
const EMPTY_CHANNELS: { label: string; value: number }[] = []
const CHANNEL_PAGE_SIZE = 30

export type PlaygroundChannelOptionsState = {
  channels: { label: string; value: number }[]
  isPending: boolean
  error?: string
  onRetry: () => void
  hasNextPage: boolean
  isFetchingNextPage: boolean
  onLoadMore: () => void
  search: string
  onSearch: (value: string) => void
  onOpen: () => void
  onClose: () => void
  selectedChannelLabel?: string
  selectedChannelPending: boolean
  selectedChannelError?: string
  onRetrySelectedChannel: () => void
}

type UsePlaygroundOptionsParams = {
  currentGroup: string
  currentModel: string
  currentChannel?: number
  setGroups: (groups: GroupOption[]) => void
  setModels: (models: ModelOption[]) => void
  updateConfig: <K extends keyof PlaygroundConfig>(
    key: K,
    value: PlaygroundConfig[K]
  ) => void
}

export function usePlaygroundOptions({
  currentGroup,
  currentModel,
  currentChannel,
  setGroups,
  setModels,
  updateConfig,
}: UsePlaygroundOptionsParams) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const user = useAuthStore((state) => state.auth.user)
  const canSelectChannel = canSelectPlaygroundChannel(user)
  const selectionIdentity = `${user?.id}:${user?.role}:${canSelectChannel}`
  const [previousSelectionIdentity, setPreviousSelectionIdentity] =
    useState(selectionIdentity)
  const [channelsOpen, setChannelsOpen] = useState(false)
  const [channelSearch, setChannelSearch] = useState('')
  if (previousSelectionIdentity !== selectionIdentity) {
    setPreviousSelectionIdentity(selectionIdentity)
    setChannelsOpen(false)
    setChannelSearch('')
  }
  const debouncedChannelSearch = useDebounce(channelSearch.trim(), 300)
  const searchPending = channelSearch.trim() !== debouncedChannelSearch

  const channelsQuery = useInfiniteQuery({
    queryKey: [
      'playground-channel-options',
      user?.id,
      user?.role,
      canSelectChannel,
      currentGroup,
      debouncedChannelSearch,
    ],
    initialPageParam: undefined as number | undefined,
    queryFn: ({ signal, pageParam }) =>
      getPlaygroundChannelOptions(
        currentGroup,
        {
          page_size: CHANNEL_PAGE_SIZE,
          ...(pageParam === undefined ? {} : { cursor: pageParam }),
          ...(debouncedChannelSearch
            ? { keyword: debouncedChannelSearch }
            : {}),
        },
        signal
      ),
    getNextPageParam: (page) =>
      page.has_more && page.next_cursor !== null ? page.next_cursor : undefined,
    enabled:
      canSelectChannel && currentGroup !== '' && channelsOpen && !searchPending,
    staleTime: 30_000,
    meta: { errorToast: false },
  })

  const selectedChannelQuery = useQuery({
    queryKey: [
      'playground-channel-selected',
      user?.id,
      user?.role,
      canSelectChannel,
      currentGroup,
      currentChannel,
    ],
    queryFn: ({ signal }) =>
      getSelectedPlaygroundChannel(
        currentGroup,
        currentChannel as number,
        signal
      ),
    enabled:
      canSelectChannel && currentGroup !== '' && currentChannel !== undefined,
    staleTime: 30_000,
    retry: false,
    meta: { errorToast: false },
  })

  const channelOptionsData = useMemo(() => {
    if (!canSelectChannel || searchPending) return EMPTY_CHANNELS
    const byId = new Map<number, { label: string; value: number }>()
    for (const page of channelsQuery.data?.pages ?? []) {
      for (const channel of page.items) {
        byId.set(channel.id, { label: channel.name, value: channel.id })
      }
    }
    return [...byId.values()]
  }, [canSelectChannel, channelsQuery.data, searchPending])

  const channels = canSelectChannel ? channelOptionsData : EMPTY_CHANNELS
  const hasPin = currentChannel !== undefined
  const selectedChannelPending = Boolean(
    hasPin &&
    canSelectChannel &&
    (selectedChannelQuery.isPending || selectedChannelQuery.isFetching)
  )
  const selectedChannel =
    hasPin &&
    canSelectChannel &&
    !selectedChannelPending &&
    !selectedChannelQuery.isError &&
    selectedChannelQuery.isSuccess &&
    selectedChannelQuery.data?.id === currentChannel
      ? selectedChannelQuery.data
      : undefined
  const selectedChannelUnavailable = Boolean(
    hasPin &&
    (!canSelectChannel ||
      (!selectedChannelPending &&
        (selectedChannelQuery.isError ||
          (selectedChannelQuery.isSuccess && !selectedChannel))))
  )
  const selectedChannelError = selectedChannelQuery.isError
    ? getServerErrorMessage(
        selectedChannelQuery.error,
        t('Failed to load playground channels')
      )
    : undefined

  const onChannelsOpen = useCallback(() => {
    setChannelsOpen(true)
  }, [])
  const onChannelsClose = useCallback(() => {
    setChannelsOpen(false)
    void queryClient.cancelQueries({
      queryKey: [
        'playground-channel-options',
        user?.id,
        user?.role,
        canSelectChannel,
        currentGroup,
        debouncedChannelSearch,
      ],
      exact: true,
    })
  }, [
    canSelectChannel,
    currentGroup,
    debouncedChannelSearch,
    queryClient,
    user?.id,
    user?.role,
  ])
  const handleChannelSearch = useCallback(
    (value: string) => {
      setChannelSearch(value)
      void queryClient.cancelQueries({
        queryKey: [
          'playground-channel-options',
          user?.id,
          user?.role,
          canSelectChannel,
          currentGroup,
          debouncedChannelSearch,
        ],
        exact: true,
      })
    },
    [
      canSelectChannel,
      currentGroup,
      debouncedChannelSearch,
      queryClient,
      user?.id,
      user?.role,
    ]
  )

  const channelOptions: PlaygroundChannelOptionsState | undefined =
    canSelectChannel
      ? {
          channels,
          isPending:
            currentGroup === '' ||
            searchPending ||
            (channelsOpen && channelsQuery.isPending),
          error:
            !searchPending && channelsQuery.isError
              ? getServerErrorMessage(
                  channelsQuery.error,
                  t('Failed to load playground channels')
                )
              : undefined,
          onRetry: () => {
            if (channelsOpen && currentGroup !== '' && !searchPending) {
              void channelsQuery.refetch()
            }
          },
          hasNextPage: !searchPending && Boolean(channelsQuery.hasNextPage),
          isFetchingNextPage: channelsQuery.isFetchingNextPage,
          onLoadMore: () => {
            if (
              channelsOpen &&
              currentGroup !== '' &&
              !searchPending &&
              channelsQuery.hasNextPage &&
              !channelsQuery.isFetching
            ) {
              void channelsQuery.fetchNextPage()
            }
          },
          search: channelSearch,
          onSearch: handleChannelSearch,
          onOpen: onChannelsOpen,
          onClose: onChannelsClose,
          selectedChannelLabel:
            selectedChannel?.name ??
            (hasPin ? `${t('Channel')} #${currentChannel}` : undefined),
          selectedChannelPending,
          selectedChannelError:
            hasPin && canSelectChannel ? selectedChannelError : undefined,
          onRetrySelectedChannel: () => {
            if (hasPin && currentGroup !== '') {
              void selectedChannelQuery.refetch()
            }
          },
        }
      : undefined

  const {
    data: modelsData,
    error: modelsError,
    isError: isModelsError,
    isLoading: isLoadingUserModels,
  } = useQuery({
    queryKey: [
      'playground-models',
      user?.id,
      user?.role,
      canSelectChannel,
      currentGroup,
    ],
    queryFn: async ({ signal }) =>
      requireServerSuccess(await getUserModels(currentGroup, signal)),
    enabled: !!user && currentGroup !== '',
  })

  const {
    data: groupsData,
    error: groupsError,
    isError: isGroupsError,
  } = useQuery({
    queryKey: ['playground-groups', user?.id, user?.role, canSelectChannel],
    queryFn: async ({ signal }) =>
      requireServerSuccess(await getUserGroups(signal)),
    enabled: !!user,
  })
  const groups =
    user && !isGroupsError ? (groupsData ?? EMPTY_GROUPS) : EMPTY_GROUPS

  const availableModels = useMemo(() => {
    if (!user) return EMPTY_MODELS
    if (currentChannel === undefined) {
      return isModelsError ? EMPTY_MODELS : (modelsData ?? EMPTY_MODELS)
    }
    if (
      selectedChannelPending ||
      selectedChannelUnavailable ||
      !selectedChannel
    ) {
      return EMPTY_MODELS
    }
    return selectedChannel.models.map((model) => ({
      label: model,
      value: model,
    }))
  }, [
    currentChannel,
    isModelsError,
    modelsData,
    selectedChannel,
    selectedChannelPending,
    selectedChannelUnavailable,
    user,
  ])

  const isLoadingModels =
    currentChannel === undefined ? isLoadingUserModels : selectedChannelPending

  useEffect(() => {
    if (!isModelsError) return

    handleServerError(
      modelsError,
      getOptionLoadErrorMessage(
        modelsError,
        t('Failed to load playground models')
      )
    )
  }, [isModelsError, modelsError, t])

  useEffect(() => {
    if (!isGroupsError) return

    handleServerError(
      groupsError,
      getOptionLoadErrorMessage(
        groupsError,
        t('Failed to load playground groups')
      )
    )
  }, [isGroupsError, groupsError, t])

  useEffect(() => {
    setModels(availableModels)
    if (currentChannel === undefined && (!modelsData || isModelsError)) return
    if (
      currentChannel !== undefined &&
      (selectedChannelPending || !selectedChannel || selectedChannelUnavailable)
    ) {
      return
    }
    const fallback = getModelFallback(availableModels, currentModel)

    if (fallback) {
      updateConfig('model', fallback)
      return
    }

    if (shouldClearModelForGroup(availableModels, currentModel)) {
      updateConfig('model', '')
    }
  }, [
    availableModels,
    currentChannel,
    currentModel,
    isModelsError,
    modelsData,
    selectedChannel,
    selectedChannelPending,
    selectedChannelUnavailable,
    setModels,
    updateConfig,
  ])

  useEffect(() => {
    setGroups(groups)
    if (!groupsData || isGroupsError) return

    const fallback = getGroupFallback(groups, currentGroup)

    if (fallback) {
      updateConfig('group', fallback)
    }
  }, [groups, groupsData, isGroupsError, currentGroup, setGroups, updateConfig])

  const canSend = Boolean(
    !isLoadingModels &&
    !selectedChannelPending &&
    !selectedChannelUnavailable &&
    availableModels.some((model) => model.value === currentModel)
  )

  return {
    models: availableModels,
    groups,
    isLoadingModels,
    channels: canSelectChannel ? channels : undefined,
    channelOptions,
    channelUnavailable: selectedChannelUnavailable,
    canSend,
  }
}
