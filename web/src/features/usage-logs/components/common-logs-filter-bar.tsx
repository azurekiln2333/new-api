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
  useQueryClient,
  useIsFetching,
  useQuery,
  useInfiniteQuery,
} from '@tanstack/react-query'
import { useNavigate, getRouteApi } from '@tanstack/react-router'
import type { Table } from '@tanstack/react-table'
import { Eye, EyeOff } from 'lucide-react'
import { useState, useCallback, useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Combobox,
  ComboboxContent,
  ComboboxEmpty,
  ComboboxInput,
  ComboboxItem,
  ComboboxList,
  useComboboxAnchor,
} from '@/components/ui/combobox'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { getChannelOptions } from '@/features/channels/api'
import { getGroups } from '@/features/users/api'
import { useMediaQuery } from '@/hooks'
import { useDebounce } from '@/hooks/use-debounce'
import { hasPermission } from '@/lib/admin-permissions'
import { getUserGroups } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { LOG_TYPE_ALL_VALUE, LOG_TYPE_FILTERS } from '../constants'
import { buildSearchParams } from '../lib/filter'
import { getDefaultTimeRange } from '../lib/utils'
import {
  LOG_AUDIT_FILTER_VALUES,
  type CommonLogFilters,
  type LogAuditFilter,
} from '../types'
import { CommonLogsStats } from './common-logs-stats'
import { CompactDateTimeRangePicker } from './compact-date-time-range-picker'
import { ExportLogsDialog } from './dialogs/export-logs-dialog'
import {
  LogsFilterField,
  LogsFilterInput,
  LogsFilterToolbar,
} from './logs-filter-toolbar'
import { LogsMatchModeToggle } from './logs-match-mode-toggle'
import { useLogsViewScope, useUsageLogsContext } from './usage-logs-provider'

const route = getRouteApi('/_authenticated/usage-logs/$section')

type LogTypeValue = (typeof LOG_TYPE_FILTERS)[number]['value']

const AUDIT_FILTER_LABELS: Record<LogAuditFilter, string> = {
  word_blocked: 'Prohibited words blocked',
  word_observed: 'Prohibited words suspected',
  review_rejected: 'AI review: violation',
  review_allowed: 'AI review: allowed',
  review_failed: 'AI review failed',
}

const logTypeValueSet = new Set<string>(
  LOG_TYPE_FILTERS.map((type) => type.value)
)

type CommonLogDraft = {
  sourceKey: string
  filters: CommonLogFilters
  logType: LogTypeValue
}

function isLogTypeValue(value: string): value is LogTypeValue {
  return logTypeValueSet.has(value)
}

function getLogTypeValue(value: unknown): LogTypeValue {
  return Array.isArray(value) &&
    value.length === 1 &&
    typeof value[0] === 'string' &&
    isLogTypeValue(value[0])
    ? value[0]
    : LOG_TYPE_ALL_VALUE
}

function buildSearchSourceKey(values: {
  startTime?: unknown
  endTime?: unknown
  channel?: unknown
  model?: unknown
  token?: unknown
  group?: unknown
  username?: unknown
  requestId?: unknown
  upstreamRequestId?: unknown
  match?: unknown
  type?: unknown
  auditFilter?: unknown
}) {
  return [
    values.startTime,
    values.endTime,
    values.channel,
    values.model,
    values.token,
    values.group,
    values.username,
    values.requestId,
    values.upstreamRequestId,
    values.match,
    Array.isArray(values.type) ? values.type.join(',') : values.type,
    values.auditFilter,
  ]
    .map((value) => String(value ?? ''))
    .join('\u001f')
}

function ChannelNameFilter({
  value,
  onChange,
}: {
  value: string
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const anchor = useComboboxAnchor()
  const user = useAuthStore((state) => state.auth.user)
  const { sensitiveVisible } = useUsageLogsContext()
  const [open, setOpen] = useState(false)
  const [keyword, setKeyword] = useState('')
  const debouncedKeyword = useDebounce(keyword, 300)
  const searchPending = keyword !== debouncedKeyword
  const canReadChannels =
    !!user && user.role >= ROLE.ADMIN && hasPermission(user, 'channel', 'read')
  const channelsQuery = useInfiniteQuery({
    queryKey: [
      'usage-log-channel-options',
      user?.id,
      user?.role,
      canReadChannels,
      debouncedKeyword,
    ],
    initialPageParam: 1,
    enabled: canReadChannels && open && !searchPending,
    queryFn: async ({ signal, pageParam }) =>
      requireServerSuccess(
        await getChannelOptions(
          {
            p: pageParam,
            page_size: 30,
            include_models: false,
            ...(debouncedKeyword.trim()
              ? { keyword: debouncedKeyword.trim() }
              : {}),
          },
          signal
        )
      ),
    getNextPageParam: (page) =>
      page.data?.has_more ? page.data.page + 1 : undefined,
    staleTime: 60_000,
    meta: { errorToast: false },
  })
  // Hydration resolves only the selected label. It must not add an unrelated
  // selected channel to the server's keyword-matched options.
  const selectedChannelQuery = useQuery({
    queryKey: [
      'usage-log-channel-label',
      user?.id,
      user?.role,
      canReadChannels,
      value,
    ],
    enabled: canReadChannels && !!value,
    queryFn: async ({ signal }) =>
      requireServerSuccess(
        await getChannelOptions(
          {
            p: 1,
            page_size: 1,
            keyword: value,
            ids: value,
            include_models: false,
          },
          signal
        )
      ),
    staleTime: 60_000,
    meta: { errorToast: false },
  })
  const options = useMemo(() => {
    const byId = new Map<string, { value: string; label: string }>()
    if (!canReadChannels) return []
    for (const page of channelsQuery.data?.pages ?? []) {
      for (const channel of page.data?.items ?? []) {
        byId.set(String(channel.id), {
          value: String(channel.id),
          label: `${sensitiveVisible ? channel.name : '••••'} (#${channel.id})`,
        })
      }
    }
    return [...byId.values()]
  }, [canReadChannels, channelsQuery.data, sensitiveVisible])
  const selected = value ? { value, label: `#${value}` } : null
  const selectedChannel =
    canReadChannels &&
    selectedChannelQuery.isSuccess &&
    !selectedChannelQuery.isFetching
      ? selectedChannelQuery.data?.data?.items.find(
          (item) => String(item.id) === value
        )
      : undefined
  if (selected && selectedChannel) {
    selected.label = `${sensitiveVisible ? selectedChannel.name : '••••'} (#${value})`
  }

  return (
    <Combobox
      items={searchPending ? [] : options}
      value={selected}
      inputValue={open ? keyword : (selected?.label ?? '')}
      open={open}
      filter={null}
      isItemEqualToValue={(item, selectedValue) =>
        item.value === selectedValue.value
      }
      onOpenChange={(nextOpen) => {
        setOpen(nextOpen)
        if (!nextOpen) setKeyword('')
      }}
      onInputValueChange={(nextKeyword, details) => {
        if (details.reason === 'input-change') setKeyword(nextKeyword)
      }}
      onValueChange={(option) => {
        if (!canReadChannels) return
        onChange(option?.value ?? '')
        setKeyword('')
      }}
    >
      <div
        ref={anchor}
        className={
          sensitiveVisible ? 'min-w-0' : 'min-w-0 [-webkit-text-security:disc]'
        }
      >
        <ComboboxInput
          aria-label={t('Search channels')}
          triggerAriaLabel={t('Search channels')}
          placeholder={t('Search channels')}
          title={sensitiveVisible ? selected?.label : undefined}
          showClear
          className='h-8 w-full text-sm'
        />
      </div>
      <ComboboxContent anchor={anchor}>
        {channelsQuery.isError ? (
          <ErrorState
            className='min-h-0 p-3'
            onRetry={() => void channelsQuery.refetch()}
          />
        ) : (
          <>
            <ComboboxEmpty>
              {t(
                searchPending || channelsQuery.isFetching
                  ? 'Loading'
                  : 'No matching channels'
              )}
            </ComboboxEmpty>
            <ComboboxList>
              {(option: { value: string; label: string }) => (
                <ComboboxItem key={option.value} value={option}>
                  <span className='min-w-0 break-words'>{option.label}</span>
                </ComboboxItem>
              )}
            </ComboboxList>
          </>
        )}
        {channelsQuery.hasNextPage && !channelsQuery.isError && (
          <Button
            type='button'
            variant='ghost'
            className='w-full'
            disabled={searchPending || channelsQuery.isFetching}
            onClick={() => void channelsQuery.fetchNextPage()}
          >
            {t('Load more')}
          </Button>
        )}
      </ComboboxContent>
    </Combobox>
  )
}

interface CommonLogsFilterBarProps<TData> {
  table: Table<TData>
  refreshActions?: ReactNode
}

export function CommonLogsFilterBar<TData>(
  props: CommonLogsFilterBarProps<TData>
) {
  const { t } = useTranslation()
  const isMobile = useMediaQuery('(max-width: 640px)')
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const searchParams = route.useSearch()
  const { isAdminView: isAdmin, userScope } = useLogsViewScope()
  const user = useAuthStore((state) => state.auth.user)
  const canSearchChannels = isAdmin && hasPermission(user, 'channel', 'read')
  const { sensitiveVisible, setSensitiveVisible } = useUsageLogsContext()
  const fetchingLogs = useIsFetching({ queryKey: ['logs'] })
  const { data: adminGroups } = useQuery({
    queryKey: ['groups'],
    queryFn: async () => requireServerSuccess(await getGroups()),
    enabled: isAdmin,
  })
  const { data: userGroups } = useQuery({
    queryKey: ['user-groups'],
    queryFn: async () => requireServerSuccess(await getUserGroups()),
    enabled: !isAdmin,
  })
  const groupOptions = useMemo(() => {
    const groups = isAdmin
      ? (adminGroups?.data ?? [])
      : Object.keys(userGroups?.data ?? {})
    return groups
      .filter((group) => group !== 'auto')
      .map((group) => ({ label: group, value: group }))
  }, [isAdmin, adminGroups, userGroups])

  const searchState = useMemo<CommonLogDraft>(() => {
    const { start, end } = getDefaultTimeRange()
    const sourceValues = {
      startTime: searchParams.startTime,
      endTime: searchParams.endTime,
      channel: searchParams.channel,
      model: searchParams.model,
      token: searchParams.token,
      group: searchParams.group,
      username: searchParams.username,
      requestId: searchParams.requestId,
      upstreamRequestId: searchParams.upstreamRequestId,
      match: searchParams.match,
      type: searchParams.type,
      // The audit outcome filter is an administrator view; common viewers
      // never carry or send it.
      auditFilter: isAdmin ? searchParams.auditFilter : undefined,
    }
    const filters: CommonLogFilters = {
      startTime: searchParams.startTime
        ? new Date(searchParams.startTime)
        : start,
      endTime: searchParams.endTime ? new Date(searchParams.endTime) : end,
      channel: searchParams.channel || undefined,
      model: searchParams.model || undefined,
      token: searchParams.token || undefined,
      group: searchParams.group || undefined,
      username: searchParams.username || undefined,
      requestId: searchParams.requestId || undefined,
      upstreamRequestId: searchParams.upstreamRequestId || undefined,
      match: searchParams.match === 'exact' ? 'exact' : 'fuzzy',
      auditFilter: isAdmin ? searchParams.auditFilter : undefined,
    }
    return {
      sourceKey: buildSearchSourceKey(sourceValues),
      filters,
      logType: getLogTypeValue(searchParams.type),
    }
  }, [
    searchParams.startTime,
    searchParams.endTime,
    searchParams.channel,
    searchParams.model,
    searchParams.token,
    searchParams.group,
    searchParams.username,
    searchParams.requestId,
    searchParams.upstreamRequestId,
    searchParams.match,
    searchParams.type,
    searchParams.auditFilter,
    isAdmin,
  ])
  const [draft, setDraft] = useState<CommonLogDraft>(() => searchState)
  const activeDraft =
    draft.sourceKey === searchState.sourceKey ? draft : searchState
  const filters = activeDraft.filters
  const logType = activeDraft.logType

  const handleChange = useCallback(
    (field: keyof CommonLogFilters, value: Date | string | undefined) => {
      setDraft((current) => {
        const base =
          current.sourceKey === searchState.sourceKey ? current : searchState
        return {
          sourceKey: searchState.sourceKey,
          filters: { ...base.filters, [field]: value },
          logType: base.logType,
        }
      })
    },
    [searchState]
  )

  const handleApply = useCallback(
    (nextFilters: CommonLogFilters = filters) => {
      const filterParams = buildSearchParams(nextFilters, 'common')
      navigate({
        to: '/usage-logs/$section',
        params: { section: 'common' },
        search: {
          ...filterParams,
          auditFilter: isAdmin ? nextFilters.auditFilter : undefined,
          user_scope: isAdmin ? userScope : undefined,
          type: [logType],
          // A changed predicate starts from the first page; the URL and
          // query cache hold only the new filter set.
          page: 1,
        },
      })
      queryClient.invalidateQueries({ queryKey: ['logs'] })
      queryClient.invalidateQueries({ queryKey: ['usage-logs-stats'] })
    },
    [filters, logType, navigate, queryClient, isAdmin, userScope]
  )

  const handleReset = useCallback(() => {
    const { start, end } = getDefaultTimeRange()
    const resetFilters: CommonLogFilters = { startTime: start, endTime: end }
    const resetSearch = {
      type: [LOG_TYPE_ALL_VALUE],
      startTime: start.getTime(),
      endTime: end.getTime(),
    }
    setDraft({
      sourceKey: buildSearchSourceKey(resetSearch),
      filters: { ...resetFilters, auditFilter: undefined },
      logType: LOG_TYPE_ALL_VALUE,
    })

    navigate({
      to: '/usage-logs/$section',
      params: { section: 'common' },
      search: {
        page: 1,
        user_scope: isAdmin ? userScope : undefined,
        auditFilter: undefined,
        ...resetSearch,
      },
      replace: true,
    })
    queryClient.invalidateQueries({ queryKey: ['logs'] })
    queryClient.invalidateQueries({ queryKey: ['usage-logs-stats'] })
  }, [navigate, queryClient, isAdmin, userScope])

  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent) => {
      if (e.key === 'Enter') handleApply()
    },
    [handleApply]
  )

  const hasExpandedFilters =
    !!filters.token ||
    !!filters.username ||
    !!filters.channel ||
    !!filters.requestId ||
    !!filters.upstreamRequestId

  const hasTypeFilter = logType !== LOG_TYPE_ALL_VALUE
  const hasExactMatch = filters.match === 'exact'
  const hasAdditionalFilters =
    !!filters.model ||
    !!filters.group ||
    hasTypeFilter ||
    hasExactMatch ||
    !!filters.auditFilter ||
    hasExpandedFilters

  const expandedFilterCount = [
    filters.token,
    isAdmin ? filters.username : undefined,
    isAdmin ? filters.channel : undefined,
    filters.requestId,
    filters.upstreamRequestId,
  ].filter(Boolean).length
  const sensitiveInputClass = sensitiveVisible
    ? undefined
    : '[-webkit-text-security:disc]'
  const logTypeItems = useMemo(
    () =>
      LOG_TYPE_FILTERS.map((type) => ({
        value: type.value,
        label: t(type.label),
        deprecated: type.deprecated,
      })),
    [t]
  )
  const selectedLogType = logTypeItems.find((type) => type.value === logType)
  const deprecatedTypeDescription = t(
    'Only used to find historical logs. New records are available in Audit Logs.'
  )

  // CommonLogsStats itself labels unfiltered totals while an audit filter is
  // active, so the same bar stays in place.
  const statsBar = <CommonLogsStats />
  const sensitiveToggle = (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            variant='ghost'
            size='icon'
            onClick={() => setSensitiveVisible(!sensitiveVisible)}
            aria-label={sensitiveVisible ? t('Hide') : t('Show')}
            className='text-muted-foreground hover:text-foreground size-7 max-sm:size-11'
          />
        }
      >
        {sensitiveVisible ? <Eye /> : <EyeOff />}
      </TooltipTrigger>
      <TooltipContent>
        {sensitiveVisible ? t('Hide') : t('Show')}
      </TooltipContent>
    </Tooltip>
  )

  const dateRangeFilter = (
    <LogsFilterField wide>
      <CompactDateTimeRangePicker
        start={filters.startTime}
        end={filters.endTime}
        onChange={({ start, end }) => {
          handleChange('startTime', start)
          handleChange('endTime', end)
          if (isMobile) {
            handleApply({ ...filters, startTime: start, endTime: end })
          }
        }}
      />
    </LogsFilterField>
  )
  const modelFilter = (
    <LogsFilterField>
      <LogsFilterInput
        placeholder={t('Model Name')}
        value={filters.model || ''}
        onChange={(e) => handleChange('model', e.target.value)}
        onKeyDown={handleKeyDown}
      />
    </LogsFilterField>
  )
  const groupFilter = (
    <LogsFilterField className={sensitiveInputClass}>
      <Combobox
        options={groupOptions}
        allowCustomValue
        aria-label={t('Group')}
        emptyText={t('No group found.')}
        placeholder={t('Group')}
        className='h-8 min-w-0 text-sm leading-5'
        popupClassName={sensitiveInputClass}
        value={filters.group || ''}
        onValueChange={(value) => handleChange('group', value ?? '')}
        onKeyDown={(event: React.KeyboardEvent<HTMLInputElement>) => {
          // Confirm the active suggestion before Enter can submit filters.
          if (
            event.currentTarget.getAttribute('aria-expanded') === 'true' &&
            event.currentTarget.hasAttribute('aria-activedescendant')
          ) {
            return
          }
          handleKeyDown(event)
        }}
      />
    </LogsFilterField>
  )
  const typeFilter = (
    <LogsFilterField>
      <Select
        items={logTypeItems}
        value={logType}
        onValueChange={(value) => {
          const nextLogType =
            value !== null && isLogTypeValue(value) ? value : LOG_TYPE_ALL_VALUE
          setDraft((current) => {
            const base =
              current.sourceKey === searchState.sourceKey
                ? current
                : searchState
            return {
              sourceKey: searchState.sourceKey,
              filters: base.filters,
              logType: nextLogType,
            }
          })
        }}
      >
        <SelectTrigger
          aria-label={t('Type')}
          aria-description={
            selectedLogType?.deprecated ? deprecatedTypeDescription : undefined
          }
        >
          <SelectValue className='min-w-0'>
            <span className='truncate'>
              {selectedLogType?.label ?? t('All Types')}
            </span>
            {selectedLogType?.deprecated && (
              <Badge
                variant='secondary'
                className='h-4 px-1.5 text-[10px] font-normal'
                title={deprecatedTypeDescription}
              >
                {t('Deprecated')}
              </Badge>
            )}
          </SelectValue>
        </SelectTrigger>
        <SelectContent
          alignItemWithTrigger={false}
          className='max-w-[calc(100vw-2rem)] min-w-52'
        >
          <SelectGroup>
            {LOG_TYPE_FILTERS.map((type) => (
              <SelectItem
                key={type.value}
                value={type.value}
                className='[&_[data-slot=select-item-text]]:items-center'
                aria-description={
                  type.deprecated ? deprecatedTypeDescription : undefined
                }
              >
                {t(type.label)}
                {type.deprecated && (
                  <Badge
                    variant='secondary'
                    className='h-4 px-1.5 text-[10px] font-normal'
                    title={deprecatedTypeDescription}
                  >
                    {t('Deprecated')}
                  </Badge>
                )}
              </SelectItem>
            ))}
          </SelectGroup>
        </SelectContent>
      </Select>
    </LogsFilterField>
  )
  const advancedFilters = (
    <>
      <LogsFilterField>
        <LogsFilterInput
          placeholder={t('Token Name')}
          className={sensitiveInputClass}
          value={filters.token || ''}
          onChange={(e) => handleChange('token', e.target.value)}
          onKeyDown={handleKeyDown}
        />
      </LogsFilterField>
      {isAdmin && (
        <LogsFilterField>
          <LogsFilterInput
            placeholder={t('Username')}
            className={sensitiveInputClass}
            value={filters.username || ''}
            onChange={(e) => handleChange('username', e.target.value)}
            onKeyDown={handleKeyDown}
          />
        </LogsFilterField>
      )}
      {isAdmin && (
        <LogsFilterField>
          {canSearchChannels ? (
            <ChannelNameFilter
              key={`${user?.id}:${user?.role}:${canSearchChannels}`}
              value={filters.channel || ''}
              onChange={(value) => handleChange('channel', value)}
            />
          ) : (
            <LogsFilterInput
              placeholder={t('Channel ID')}
              value={filters.channel || ''}
              onChange={(e) => handleChange('channel', e.target.value)}
              onKeyDown={handleKeyDown}
            />
          )}
        </LogsFilterField>
      )}
      <LogsFilterField>
        <LogsFilterInput
          placeholder={t('Request ID')}
          value={filters.requestId || ''}
          onChange={(e) => handleChange('requestId', e.target.value)}
          onKeyDown={handleKeyDown}
        />
      </LogsFilterField>
      <LogsFilterField>
        <LogsFilterInput
          placeholder={t('Upstream Request ID')}
          value={filters.upstreamRequestId || ''}
          onChange={(e) => handleChange('upstreamRequestId', e.target.value)}
          onKeyDown={handleKeyDown}
        />
      </LogsFilterField>
    </>
  )

  // Security audit outcome filter: administrators only. A common viewer's
  // options come from the server role projection and never show this control.
  const auditOutcomeFilter = isAdmin ? (
    <LogsFilterField>
      <Select
        value={filters.auditFilter ?? ''}
        onValueChange={(value) =>
          handleChange(
            'auditFilter',
            value === '' ? undefined : (value as LogAuditFilter)
          )
        }
      >
        <SelectTrigger
          aria-label={t('Security audit outcome')}
          className='h-8 w-[190px]'
        >
          <SelectValue placeholder={t('Security audit outcome')}>
            <span className='truncate'>
              {filters.auditFilter
                ? t(AUDIT_FILTER_LABELS[filters.auditFilter])
                : t('Security audit outcome')}
            </span>
          </SelectValue>
        </SelectTrigger>
        <SelectContent>
          <SelectGroup>
            <SelectItem value=''>{t('All audit outcomes')}</SelectItem>
            {LOG_AUDIT_FILTER_VALUES.map((value) => (
              <SelectItem key={value} value={value}>
                {t(AUDIT_FILTER_LABELS[value])}
              </SelectItem>
            ))}
          </SelectGroup>
        </SelectContent>
      </Select>
    </LogsFilterField>
  ) : null

  const matchModeFilter = (
    <LogsFilterField>
      <LogsMatchModeToggle
        value={hasExactMatch ? 'exact' : 'fuzzy'}
        onChange={(mode) => handleChange('match', mode)}
        className='h-8'
      />
    </LogsFilterField>
  )

  return (
    <LogsFilterToolbar
      table={props.table}
      compactMobile
      stats={statsBar}
      actionStart={
        <>
          {props.refreshActions}
          {sensitiveToggle}
        </>
      }
      actionEnd={<ExportLogsDialog />}
      primaryFilters={
        <>
          {dateRangeFilter}
          {modelFilter}
          {groupFilter}
          {typeFilter}
          {auditOutcomeFilter}
          {matchModeFilter}
        </>
      }
      advancedFilters={advancedFilters}
      mobilePinnedFilters={dateRangeFilter}
      mobileFilters={
        <>
          {modelFilter}
          {groupFilter}
          {typeFilter}
          {auditOutcomeFilter}
          {matchModeFilter}
          {advancedFilters}
        </>
      }
      mobileFilterCount={
        [
          filters.model,
          filters.group,
          hasTypeFilter,
          filters.auditFilter,
        ].filter(Boolean).length + expandedFilterCount
      }
      hasAdvancedActiveFilters={hasExpandedFilters}
      advancedFilterCount={expandedFilterCount}
      hasActiveFilters={hasAdditionalFilters}
      onSearch={() => handleApply()}
      searchLoading={fetchingLogs > 0}
      onReset={handleReset}
    />
  )
}
