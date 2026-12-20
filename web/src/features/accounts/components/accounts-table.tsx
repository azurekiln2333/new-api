import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { getRouteApi, useRouterState } from '@tanstack/react-router'
import type { RowSelectionState } from '@tanstack/react-table'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  DataTableBulkActions,
  DataTablePage,
  DataTableRow,
  useDataTable,
} from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { useRowDetails } from '@/hooks/use-row-details'
import { useTableUrlState } from '@/hooks/use-table-url-state'
import { handleServerError } from '@/lib/handle-server-error'

import {
  clearAccountErrors,
  deleteAccounts,
  getAccount,
  getAccounts,
  refreshAccountUsage,
  testAccount,
  updateAccountCredentials,
} from '../api'
import { getCNBOrganizations } from '../cnb-api'
import type { CNBOrganization } from '../cnb-types'
import { getAllCpaCredentials, listCpaSources } from '../cpa-api'
import type { CpaCredential, CpaSource } from '../cpa-types'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import { useAccounts } from '../hooks/use-accounts'
import type { Account, AccountUsage, UnifiedAccountRow } from '../types'
import {
  KNOWN_PLATFORM_FILTERS,
  canonicalPlatform,
  formatPlatformLabel,
} from './account-platform'
import { AccountUsageCell } from './account-usage-cell'
import { useAccountsColumns } from './accounts-columns'
import { AccountsDetailsDialog } from './accounts-details-dialog'
import { AccountsExportDialog } from './accounts-export-dialog'
import { AccountsImportDialog } from './accounts-import-dialog'
import { AccountsMutateDrawer } from './accounts-mutate-drawer'
import { cpaErrorMessageKey } from './cpa-source-utils'
import { CpaSourcesDialog } from './cpa-sources-dialog'

const route = getRouteApi('/_authenticated/accounts/')
const emptyAccounts: Account[] = []
const emptyCpaSources: CpaSource[] = []
const emptyCpaCredentials: CpaCredential[] = []

function cpaRowType(credential: CpaCredential): string {
  const raw = (credential.account_type || '').toLowerCase()
  if (raw === 'api_key') return 'apikey'
  if (raw) return raw
  return credential.plan_type || ''
}

function cpaRowStatus(credential: CpaCredential): string {
  if (credential.disabled) return 'disabled'
  if (credential.unavailable) return 'error'
  if (credential.status === 'active') return 'active'
  return 'error'
}

export function AccountsTable() {
  const search = route.useSearch()
  const locationKey = useRouterState({
    select: (state) => state.location.state.__TSR_key,
  })
  const pageKey = JSON.stringify([locationKey, search])
  return <AccountsTableContent key={pageKey} />
}

function AccountsTableContent() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const scope = useAccountRequestScope()
  const isRoot = scope.queryKey[2] === 100
  const { authorize, verificationActive } = useAccounts()
  const [editor, setEditor] = useState<Account | 'create' | null>(null)
  const [detailsCnb, setDetailsCnb] = useState<Account | null>(null)
  const [importOpen, setImportOpen] = useState(false)
  const [cpaDialog, setCpaDialog] = useState<{
    open: boolean
    sourceId?: number
  }>({ open: false })
  const [deleteTargets, setDeleteTargets] = useState<Account[] | null>(null)
  const [exportTargets, setExportTargets] = useState<number[] | null>(null)
  const [credentialTargets, setCredentialTargets] = useState<number[] | null>(
    null
  )
  const [credentialJSON, setCredentialJSON] = useState('')
  const [clearFields, setClearFields] = useState('')
  const [credentialError, setCredentialError] = useState('')
  const [testResult, setTestResult] = useState<{
    account: Account
    snapshot: AccountUsage
  } | null>(null)
  const [runtimeStops, setRuntimeStops] = useState<
    Record<number, { revision: string; code: string }>
  >({})
  const lastAttempt = useRef(new Set<number>())
  const refreshRequest = useRef<ReturnType<typeof scope.begin> | null>(null)

  const state = useTableUrlState({
    search: route.useSearch(),
    navigate: route.useNavigate(),
    pagination: { defaultPageSize: 20 },
    globalFilter: { enabled: true, key: 'filter' },
    columnFilters: [
      { columnId: 'source', searchKey: 'source', type: 'array' },
      { columnId: 'platform', searchKey: 'platform', type: 'array' },
      { columnId: 'type', searchKey: 'type', type: 'array' },
      { columnId: 'status', searchKey: 'status', type: 'array' },
    ],
  })

  const filters = Object.fromEntries(
    state.columnFilters.map((filter) => [
      filter.id,
      (filter.value as string[])[0],
    ])
  )
  const sourceFilter = filters.source ?? ''
  const includeNative = !sourceFilter || sourceFilter === 'local'
  const includeCpa = !sourceFilter || sourceFilter !== 'local'
  const selectedCpaSourceId = sourceFilter.startsWith('cpa:')
    ? Number(sourceFilter.slice(4)) || undefined
    : undefined

  const pageIndex = state.pagination.pageIndex
  const pageSize = Math.min(state.pagination.pageSize, 100)
  const params = {
    p: pageIndex + 1,
    page_size: pageSize,
    keyword: state.globalFilter,
    platform: filters.platform,
    type: filters.type,
    status: filters.status,
  }
  const selectionScope = JSON.stringify({ ...params, sourceFilter })
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})

  const cpaSourcesQuery = useQuery({
    queryKey: [...scope.queryKey, 'cpa-sources'],
    queryFn: ({ signal }) => listCpaSources(signal),
    enabled: isRoot,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const cpaSources = cpaSourcesQuery.data ?? emptyCpaSources
  const enabledCpaSources = useMemo(
    () =>
      cpaSources.filter(
        (source) => source.enabled && source.base_url && source.key_configured
      ),
    [cpaSources]
  )
  const cpaSourcesRevisionKey = useMemo(
    () =>
      enabledCpaSources
        .map(
          (source) => `${source.id}:${source.revision}:${source.auth_failed_at}`
        )
        .join(','),
    [enabledCpaSources]
  )

  const nativeQuery = useQuery({
    queryKey: [...scope.nativeQueryKey, params],
    queryFn: ({ signal }) => getAccounts(params, signal),
    enabled: isRoot && includeNative,
  })

  const cnbQuery = useQuery({
    queryKey: [...scope.queryKey, 'cnb-organizations'],
    queryFn: ({ signal }) => getCNBOrganizations(signal),
    enabled: isRoot,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const cnbByAccountId = useMemo(() => {
    const map = new Map<number, CNBOrganization>()
    for (const organization of cnbQuery.data ?? []) {
      const ids = organization.account_ids?.length
        ? organization.account_ids
        : [organization.id]
      for (const id of ids) map.set(id, organization)
    }
    return map
  }, [cnbQuery.data])

  const cpaCredentialsQuery = useQuery({
    queryKey: [
      ...scope.queryKey,
      'cpa-credentials',
      selectedCpaSourceId ?? 'all',
      cpaSourcesRevisionKey,
    ],
    queryFn: ({ signal }) => getAllCpaCredentials(selectedCpaSourceId, signal),
    enabled: isRoot && includeCpa && enabledCpaSources.length > 0,
    retry: false,
    staleTime: 60 * 1000,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    meta: { errorToast: false },
  })

  // A change to one source must not unblock other sources.
  const runtimeStoppedSources = useMemo(() => {
    const current = new Map<number, string>()
    for (const source of enabledCpaSources) {
      const stop = runtimeStops[source.id]
      if (stop?.revision === source.revision) current.set(source.id, stop.code)
    }
    return current
  }, [enabledCpaSources, runtimeStops])

  const accounts = includeNative
    ? (nativeQuery.data?.items ?? emptyAccounts)
    : emptyAccounts
  const currentAccounts = useRef(accounts)
  currentAccounts.current = accounts
  const details = useRowDetails(accounts, selectionScope)

  const sourceRevisionMap = useMemo(
    () => new Map(cpaSources.map((source) => [source.id, source.revision])),
    [cpaSources]
  )
  const sourceNameMap = useMemo(
    () => new Map(cpaSources.map((source) => [source.id, source.name])),
    [cpaSources]
  )

  const stoppedSources = useMemo(() => {
    const stopped = new Set<number>()
    for (const source of cpaSources) {
      if (!source.enabled || source.auth_failed_at > 0) stopped.add(source.id)
    }
    for (const entry of cpaCredentialsQuery.data?.errors ?? []) {
      if (
        entry.code === 'CPA_AUTH_FAILED' ||
        entry.code === 'CPA_OUTCOME_UNKNOWN'
      ) {
        stopped.add(entry.source_id)
      }
    }
    for (const id of runtimeStoppedSources.keys()) stopped.add(id)
    return stopped
  }, [cpaCredentialsQuery.data?.errors, cpaSources, runtimeStoppedSources])

  const cpaErrorAlerts = useMemo(() => {
    const bySource = new Map<
      number,
      { sourceId: number; sourceName: string; code: string }
    >()
    for (const entry of cpaCredentialsQuery.data?.errors ?? []) {
      bySource.set(entry.source_id, {
        sourceId: entry.source_id,
        sourceName:
          entry.source_name || sourceNameMap.get(entry.source_id) || 'CPA',
        code: entry.code,
      })
    }
    for (const [sourceId, code] of runtimeStoppedSources) {
      if (!bySource.has(sourceId)) {
        bySource.set(sourceId, {
          sourceId,
          sourceName: sourceNameMap.get(sourceId) || 'CPA',
          code,
        })
      }
    }
    return [...bySource.values()]
  }, [cpaCredentialsQuery.data?.errors, runtimeStoppedSources, sourceNameMap])

  const rawCpaItems = includeCpa
    ? (cpaCredentialsQuery.data?.items ?? emptyCpaCredentials)
    : emptyCpaCredentials

  const filteredCpaRows = useMemo<UnifiedAccountRow[]>(() => {
    if (!includeCpa || rawCpaItems.length === 0) return []
    const keyword = (state.globalFilter ?? '').trim().toLowerCase()
    const platformFilter = filters.platform
      ? canonicalPlatform(filters.platform)
      : ''
    const typeFilter = filters.type?.toLowerCase() ?? ''
    const statusFilter = filters.status?.toLowerCase() ?? ''

    const matched: UnifiedAccountRow[] = []
    for (const credential of rawCpaItems) {
      const sourceId = credential.source_id ?? 0
      const sourceName =
        credential.source_name || sourceNameMap.get(sourceId) || 'CPA'
      const platform = canonicalPlatform(
        credential.provider || credential.type || ''
      )
      const type = cpaRowType(credential)
      const status = cpaRowStatus(credential)
      const displayName =
        credential.email?.trim() ||
        credential.account?.trim() ||
        credential.label?.trim() ||
        credential.name ||
        credential.auth_index

      if (platformFilter && platform !== platformFilter) continue
      if (typeFilter && type !== typeFilter) continue
      if (statusFilter && status !== statusFilter) continue
      if (keyword) {
        const haystack = [
          displayName,
          credential.name,
          credential.email,
          credential.account,
          credential.auth_index,
          credential.provider,
          credential.plan_type,
          sourceName,
        ]
          .filter(Boolean)
          .join(' ')
          .toLowerCase()
        if (!haystack.includes(keyword)) continue
      }

      matched.push({
        kind: 'cpa',
        rowId: `cpa:${sourceId}:${credential.auth_index}`,
        sourceKey: `cpa:${sourceId}`,
        sourceId,
        sourceName,
        sourceLabel: `CPA · ${sourceName}`,
        name: displayName,
        platform,
        type,
        status,
        credential,
      })
    }
    return matched
  }, [
    filters.platform,
    filters.status,
    filters.type,
    includeCpa,
    rawCpaItems,
    sourceNameMap,
    state.globalFilter,
  ])

  const nativeTotal = includeNative ? (nativeQuery.data?.total ?? 0) : 0
  const totalCount = nativeTotal + filteredCpaRows.length
  const unifiedRows = useMemo<UnifiedAccountRow[]>(() => {
    const nativeRows: UnifiedAccountRow[] = accounts.map((account) => ({
      kind: 'native',
      rowId: `native:${account.id}`,
      sourceKey: 'local',
      sourceLabel: t('Local'),
      name: account.name,
      platform: canonicalPlatform(account.platform),
      type: account.type,
      status: account.status,
      account,
      cnb:
        canonicalPlatform(account.platform) === 'cnb'
          ? cnbByAccountId.get(account.id)
          : undefined,
    }))
    // Native rows are already paged by the server. Translate this page's
    // window into the CPA list, which starts after the last native account.
    const start = pageIndex * pageSize - nativeTotal
    const end = start + pageSize
    if (end <= 0 || filteredCpaRows.length === 0) return nativeRows
    return [...nativeRows, ...filteredCpaRows.slice(Math.max(0, start), end)]
  }, [
    accounts,
    cnbByAccountId,
    filteredCpaRows,
    nativeTotal,
    pageIndex,
    pageSize,
    t,
  ])

  const sourceFilterOptions = useMemo(() => {
    const options: { value: string; label: string }[] = [
      { value: 'local', label: t('Local') },
    ]
    if (cpaSources.length > 1) {
      options.push({ value: 'cpa', label: t('All CPA') })
    }
    for (const source of cpaSources) {
      options.push({
        value: `cpa:${source.id}`,
        label: `CPA · ${source.name}`,
      })
    }
    return options
  }, [cpaSources, t])

  const platformFilterOptions = useMemo(() => {
    const seen = new Map<string, string>()
    for (const platform of KNOWN_PLATFORM_FILTERS) {
      seen.set(platform, formatPlatformLabel(platform))
    }
    for (const account of accounts) {
      const canonical = canonicalPlatform(account.platform)
      if (canonical && !seen.has(canonical)) {
        seen.set(canonical, formatPlatformLabel(account.platform))
      }
    }
    for (const item of rawCpaItems) {
      const canonical = canonicalPlatform(item.provider || item.type || '')
      if (canonical && !seen.has(canonical)) {
        seen.set(
          canonical,
          formatPlatformLabel(item.provider || item.type || '')
        )
      }
    }
    return [...seen.entries()].map(([value, label]) => ({ value, label }))
  }, [accounts, rawCpaItems])

  const refresh = useMutation({
    mutationFn: async (ids: number[]) => {
      const owner = scope.begin()
      refreshRequest.current?.abort()
      refreshRequest.current = owner
      try {
        for (
          let offset = 0;
          offset < ids.length && owner.isCurrent();
          offset += 4
        ) {
          const results = await Promise.allSettled(
            ids
              .slice(offset, offset + 4)
              .map((id) => refreshAccountUsage(id, owner.signal))
          )
          if (owner.isCurrent()) {
            const failure = results.find(
              (result) => result.status === 'rejected'
            )
            if (failure?.status === 'rejected') {
              handleServerError(failure.reason)
            }
          }
        }
        if (owner.isCurrent()) {
          await client.invalidateQueries({ queryKey: scope.queryKey })
        }
      } finally {
        owner.finish()
      }
    },
    meta: { errorToast: false },
  })
  const refreshUsage = refresh.mutate
  useEffect(() => {
    if (refresh.isPending) return
    const stale = accounts.filter((account) => {
      const supported =
        (account.platform === 'anthropic' &&
          ['oauth', 'setup-token'].includes(account.type)) ||
        (account.platform === 'openai' && account.type === 'oauth') ||
        ['cnb', 'codebuddy', 'workbuddy'].includes(account.platform)
      return (
        supported &&
        Date.now() / 1000 - account.usage_fetched_at > 300 &&
        !lastAttempt.current.has(account.id)
      )
    })
    if (!stale.length) return
    stale.forEach((account) => lastAttempt.current.add(account.id))
    refreshUsage(stale.map((account) => account.id))
  }, [accounts, refresh.isPending, refreshUsage])
  useEffect(() => () => refreshRequest.current?.abort(), [selectionScope])

  const deletion = useMutation({
    mutationFn: async (targets: Account[]) => {
      const owner = scope.begin()
      try {
        const ids = targets.map((account) => account.id)
        const proof = await authorize('delete', ids)
        if (!proof || !owner.isCurrent()) return
        await deleteAccounts(ids, proof, owner.signal)
        if (!owner.isCurrent()) return
        setDeleteTargets(null)
        table.resetRowSelection()
        await client.invalidateQueries({ queryKey: scope.queryKey })
      } catch (error) {
        if (owner.isCurrent()) handleServerError(error)
      } finally {
        owner.finish()
      }
    },
    retry: false,
    meta: { errorToast: false },
  })

  const clearError = useMutation({
    mutationFn: async (ids: number[]) => {
      const owner = scope.begin()
      try {
        await clearAccountErrors(ids, owner.signal)
        if (owner.isCurrent()) {
          await client.invalidateQueries({ queryKey: scope.queryKey })
        }
      } catch (error) {
        if (owner.isCurrent()) handleServerError(error)
      } finally {
        owner.finish()
      }
    },
    meta: { errorToast: false },
  })

  const testing = useMutation({
    mutationFn: async (account: Account) => {
      const owner = scope.begin()
      try {
        const snapshot = await testAccount(account.id, owner.signal)
        if (!owner.isCurrent() || !currentAccounts.current.includes(account)) {
          return
        }
        setTestResult({ account, snapshot })
        await client.invalidateQueries({ queryKey: scope.queryKey })
      } catch (error) {
        if (owner.isCurrent()) handleServerError(error)
      } finally {
        owner.finish()
      }
    },
    meta: { errorToast: false },
  })

  const credentialUpdate = useMutation({
    mutationFn: async () => {
      const raw = credentialJSON || '{}'
      try {
        const parsed: unknown = JSON.parse(raw)
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          throw new Error('invalid object')
        }
      } catch {
        setCredentialError(t('Credentials must be a JSON object'))
        return
      }
      const owner = scope.begin()
      try {
        const ids = credentialTargets ?? []
        const clear = clearFields
          .split(',')
          .map((key) => key.trim())
          .filter(Boolean)
        const result = await updateAccountCredentials(
          ids,
          raw,
          clear,
          owner.signal
        )
        if (!owner.isCurrent()) return
        void client.invalidateQueries({ queryKey: scope.queryKey })
        if (result.some((entry) => !entry.success)) {
          setCredentialError(t('Failed to update account credentials'))
          return
        }
        setCredentialTargets(null)
        setCredentialJSON('')
        setClearFields('')
        setCredentialError('')
      } catch (error) {
        if (owner.isCurrent()) handleServerError(error)
      } finally {
        owner.finish()
      }
    },
    retry: false,
    meta: { errorToast: false },
  })

  const handleCpaSourceStop = useCallback(
    (sourceId: number, code: string) => {
      const revision = sourceRevisionMap.get(sourceId)
      if (!revision) return
      setRuntimeStops((previous) => ({
        ...previous,
        [sourceId]: { revision, code },
      }))
    },
    [sourceRevisionMap]
  )

  const handleCpaSourceRecovered = useCallback((source: CpaSource) => {
    setRuntimeStops((previous) => {
      if (previous[source.id]?.revision !== source.revision) return previous
      const next = { ...previous }
      delete next[source.id]
      return next
    })
  }, [])

  const handleManageCpaSource = useCallback((sourceId: number) => {
    setCpaDialog({ open: true, sourceId })
  }, [])

  const columns = useAccountsColumns({
    sourceRevisionMap,
    stoppedSources,
    onEdit: setEditor,
    onDelete: (account) => setDeleteTargets([account]),
    onTest: (account) => testing.mutate(account),
    onManageCnb: (account) => setDetailsCnb(account),
    onManageCpaSource: handleManageCpaSource,
    onCpaSourceStop: handleCpaSourceStop,
  })

  // A partial total can redirect a valid mixed page while either query loads.
  const nativeReady =
    !includeNative || (nativeQuery.isSuccess && !nativeQuery.isFetching)
  const cpaReady =
    !includeCpa ||
    (cpaSourcesQuery.isSuccess &&
      !cpaSourcesQuery.isFetching &&
      (enabledCpaSources.length === 0 ||
        (cpaCredentialsQuery.isSuccess && !cpaCredentialsQuery.isFetching)))

  const { table } = useDataTable({
    data: unifiedRows,
    columns,
    ...state,
    pagination: { pageIndex, pageSize },
    ensurePageInRange:
      nativeReady && cpaReady ? state.ensurePageInRange : undefined,
    rowSelection,
    onRowSelectionChange: setRowSelection,
    manualPagination: true,
    manualFiltering: true,
    enableRowSelection: (row) => row.original.kind === 'native',
    getRowId: (row) => row.rowId,
    totalCount,
  })

  const selected = table
    .getFilteredSelectedRowModel()
    .rows.flatMap((row) =>
      row.original.kind === 'native' ? [row.original.account] : []
    )
  const selectedIDs = selected.map((account) => account.id)
  const visibleIDs = accounts.map((account) => account.id)

  const closeCredentials = () => {
    if (credentialUpdate.isPending) return
    setCredentialTargets(null)
    setCredentialJSON('')
    setClearFields('')
    setCredentialError('')
  }

  const handleRefreshAll = () => {
    if (visibleIDs.length > 0) {
      refresh.mutate(visibleIDs)
    } else if (enabledCpaSources.length > 0) {
      void cpaCredentialsQuery.refetch()
    }
  }

  const isLoading =
    (includeNative && nativeQuery.isLoading) ||
    (includeCpa &&
      accounts.length === 0 &&
      (cpaSourcesQuery.isLoading || cpaCredentialsQuery.isLoading))
  const isFetching =
    (includeNative && nativeQuery.isFetching) ||
    (includeCpa && cpaCredentialsQuery.isFetching)

  return (
    <>
      <SectionPageLayout fixedContent stackActionsOnMobile>
        <SectionPageLayout.Title>{t('Accounts')}</SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <div className='flex flex-wrap gap-2'>
            <Button
              size='sm'
              variant='outline'
              disabled={
                refresh.isPending ||
                (accounts.length === 0 && enabledCpaSources.length === 0)
              }
              onClick={handleRefreshAll}
            >
              {t('Refresh usage')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              onClick={() => setCpaDialog({ open: true })}
            >
              {cpaSources.length > 0
                ? t('CPA sources ({{count}})', { count: cpaSources.length })
                : t('CPA sources')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              onClick={() => setImportOpen(true)}
            >
              {t('Import accounts')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              disabled={accounts.length === 0}
              onClick={() =>
                setExportTargets(selectedIDs.length ? selectedIDs : visibleIDs)
              }
            >
              {t('Export accounts')}
            </Button>
            <Button size='sm' onClick={() => setEditor('create')}>
              {t('Create account')}
            </Button>
          </div>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          {includeNative && nativeQuery.isError ? (
            <ErrorState
              title={t('Failed to load accounts')}
              onRetry={() => {
                void nativeQuery.refetch()
              }}
            />
          ) : (
            <div className='flex h-full min-h-0 flex-col gap-3'>
              {cpaErrorAlerts.length > 0 && (
                <Alert variant='destructive'>
                  <AlertTitle>{t('CPA source connection issue')}</AlertTitle>
                  <AlertDescription className='flex flex-wrap items-center justify-between gap-2'>
                    <ul className='list-inside list-disc text-sm'>
                      {cpaErrorAlerts.map((entry) => (
                        <li key={entry.sourceId}>
                          {entry.sourceName}:{' '}
                          {t(cpaErrorMessageKey(entry.code))}
                        </li>
                      ))}
                    </ul>
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() =>
                        setCpaDialog({
                          open: true,
                          sourceId: cpaErrorAlerts[0]?.sourceId,
                        })
                      }
                    >
                      {t('Manage source')}
                    </Button>
                  </AlertDescription>
                </Alert>
              )}
              <div
                className='min-h-0 flex-1'
                onClick={details.onClick}
                onKeyDown={details.onKeyDown}
              >
                <DataTablePage
                  table={table}
                  columns={columns}
                  isLoading={isLoading}
                  isFetching={isFetching}
                  emptyTitle={t('No accounts found')}
                  emptyDescription={t(
                    'Create or import an account, or add a CPA source to view plan usage.'
                  )}
                  applyHeaderSize
                  showMobileBulkActions
                  mobileProps={{
                    enableRowSelection: true,
                    getRowProps: (row) =>
                      row.original.kind === 'native'
                        ? {
                            ...details.getRowProps(
                              row.original.account,
                              `${t('Details')} #${row.original.account.id}: ${row.original.account.name}`
                            ),
                            role: 'group',
                          }
                        : {
                            role: 'group',
                            'aria-label': row.original.name,
                          },
                  }}
                  toolbarProps={{
                    searchPlaceholder: t('Filter by name...'),
                    searchDebounceMs: 400,
                    filters: [
                      {
                        columnId: 'source',
                        title: t('Source'),
                        singleSelect: true,
                        options: sourceFilterOptions,
                      },
                      {
                        columnId: 'platform',
                        title: t('Platform'),
                        singleSelect: true,
                        options: platformFilterOptions,
                      },
                      {
                        columnId: 'type',
                        title: t('Type'),
                        singleSelect: true,
                        options: [
                          { value: 'oauth', label: 'OAuth' },
                          { value: 'setup-token', label: t('Setup token') },
                          { value: 'apikey', label: t('API Key') },
                          { value: 'upstream', label: t('Upstream') },
                        ],
                      },
                      {
                        columnId: 'status',
                        title: t('Status'),
                        singleSelect: true,
                        options: [
                          { value: 'active', label: t('Active') },
                          { value: 'disabled', label: t('Disabled') },
                          { value: 'error', label: t('Error') },
                        ],
                      },
                    ],
                  }}
                  renderRow={(row, helpers) => {
                    if (row.original.kind === 'cpa') {
                      return (
                        <DataTableRow
                          key={row.id}
                          row={row}
                          aria-label={row.original.name}
                          getColumnClassName={(id) =>
                            helpers.getCellClassName(id)
                          }
                          cellRenderColumns={table.options.columns}
                        />
                      )
                    }
                    return (
                      <DataTableRow
                        key={row.id}
                        row={row}
                        {...details.getRowProps(
                          row.original.account,
                          `${t('Details')} #${row.original.account.id}: ${row.original.account.name}`
                        )}
                        className='cursor-pointer focus-visible:ring-2 focus-visible:outline-none focus-visible:ring-inset'
                        getColumnClassName={(id) =>
                          helpers.getCellClassName(id)
                        }
                        cellRenderColumns={table.options.columns}
                      />
                    )
                  }}
                  bulkActions={
                    <DataTableBulkActions
                      table={table}
                      entityName={t('Accounts')}
                      placement='inline'
                    >
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={refresh.isPending}
                        onClick={() => refresh.mutate(selectedIDs)}
                      >
                        {t('Refresh usage')}
                      </Button>
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={clearError.isPending}
                        onClick={() => clearError.mutate(selectedIDs)}
                      >
                        {t('Clear errors')}
                      </Button>
                      <Button
                        size='sm'
                        variant='outline'
                        onClick={() => {
                          setCredentialError('')
                          setCredentialJSON('')
                          setClearFields('')
                          setCredentialTargets(selectedIDs)
                        }}
                      >
                        {t('Update credentials')}
                      </Button>
                      <Button
                        size='sm'
                        variant='destructive'
                        onClick={() => setDeleteTargets(selected)}
                      >
                        {t('Delete selected accounts')}
                      </Button>
                    </DataTableBulkActions>
                  }
                />
              </div>
            </div>
          )}
        </SectionPageLayout.Content>
      </SectionPageLayout>
      {cpaDialog.open && (
        <CpaSourcesDialog
          sources={cpaSources}
          initialSourceId={cpaDialog.sourceId}
          onSourceRecovered={handleCpaSourceRecovered}
          onClose={() => setCpaDialog({ open: false })}
        />
      )}
      {editor && (
        <AccountsMutateDrawer
          key={editor === 'create' ? 'create' : editor.id}
          account={editor === 'create' ? undefined : editor}
          onClose={() => setEditor(null)}
        />
      )}
      {importOpen && (
        <AccountsImportDialog onClose={() => setImportOpen(false)} />
      )}
      {details.detail && (
        <AccountsDetailsDialog
          account={details.detail}
          cnb={cnbByAccountId.get(details.detail.id)}
          onEditCnb={(organization) => {
            const owner = scope.begin()
            void getAccount(organization.id, owner.signal)
              .then((account) => {
                if (owner.isCurrent()) {
                  details.close()
                  setEditor(account)
                }
              })
              .catch((error: unknown) => {
                if (owner.isCurrent()) handleServerError(error)
              })
              .finally(() => owner.finish())
          }}
          onDeleteCnb={(organization) => {
            const owner = scope.begin()
            void getAccount(organization.id, owner.signal)
              .then((account) => {
                if (owner.isCurrent()) {
                  details.close()
                  setDeleteTargets([account])
                }
              })
              .catch((error: unknown) => {
                if (owner.isCurrent()) handleServerError(error)
              })
              .finally(() => owner.finish())
          }}
          onClose={details.close}
        />
      )}
      {detailsCnb && (
        <AccountsDetailsDialog
          account={detailsCnb}
          cnb={cnbByAccountId.get(detailsCnb.id)}
          onEditCnb={(organization) => {
            const owner = scope.begin()
            void getAccount(organization.id, owner.signal)
              .then((account) => {
                if (owner.isCurrent()) {
                  setDetailsCnb(null)
                  setEditor(account)
                }
              })
              .catch((error: unknown) => {
                if (owner.isCurrent()) handleServerError(error)
              })
              .finally(() => owner.finish())
          }}
          onDeleteCnb={(organization) => {
            const owner = scope.begin()
            void getAccount(organization.id, owner.signal)
              .then((account) => {
                if (owner.isCurrent()) {
                  setDetailsCnb(null)
                  setDeleteTargets([account])
                }
              })
              .catch((error: unknown) => {
                if (owner.isCurrent()) handleServerError(error)
              })
              .finally(() => owner.finish())
          }}
          onClose={() => setDetailsCnb(null)}
        />
      )}
      <ConfirmDialog
        open={deleteTargets !== null && !verificationActive}
        onOpenChange={(open) => {
          if (!open && !deletion.isPending) setDeleteTargets(null)
        }}
        destructive
        title={t('Delete {{count}} accounts?', {
          count: deleteTargets?.length ?? 0,
        })}
        desc={t('This action cannot be undone.')}
        isLoading={deletion.isPending}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (deleteTargets) deletion.mutate(deleteTargets)
        }}
      />
      <AccountsExportDialog
        open={exportTargets !== null}
        onOpenChange={(open) => {
          if (!open) setExportTargets(null)
        }}
        accountIds={exportTargets ?? []}
        onExported={() => setExportTargets(null)}
      />
      {credentialTargets && (
        <Dialog
          open
          title={t('Update credentials')}
          onOpenChange={(open) => {
            if (!open) closeCredentials()
          }}
          footer={
            <>
              <Button
                variant='outline'
                disabled={credentialUpdate.isPending}
                onClick={closeCredentials}
              >
                {t('Cancel')}
              </Button>
              <Button
                disabled={credentialUpdate.isPending}
                onClick={() => credentialUpdate.mutate()}
              >
                {t('Save changes')}
              </Button>
            </>
          }
        >
          <div className='space-y-3'>
            <Label htmlFor='account-credentials-json'>
              {t('Credentials JSON')}
            </Label>
            <Textarea
              id='account-credentials-json'
              autoComplete='off'
              spellCheck={false}
              disabled={credentialUpdate.isPending}
              value={credentialJSON}
              onChange={(event) => setCredentialJSON(event.target.value)}
            />
            <Label htmlFor='account-clear-fields'>
              {t('Clear credential fields')}
            </Label>
            <Input
              id='account-clear-fields'
              disabled={credentialUpdate.isPending}
              value={clearFields}
              onChange={(event) => setClearFields(event.target.value)}
            />
            <p className='text-muted-foreground text-sm'>
              {t(
                'Separate field names with commas. Blank credential values keep saved values.'
              )}
            </p>
            {credentialError && (
              <p role='alert' className='text-destructive'>
                {credentialError}
              </p>
            )}
          </div>
        </Dialog>
      )}
      {testResult && (
        <Dialog
          open
          title={t('Account test')}
          onOpenChange={(open) => {
            if (!open) setTestResult(null)
          }}
          footer={
            <Button variant='outline' onClick={() => setTestResult(null)}>
              {t('Close')}
            </Button>
          }
        >
          <p className='mb-3 text-sm'>
            {t('Test reads the provider quota endpoint.')}
          </p>
          <AccountUsageCell
            account={testResult.account}
            snapshot={testResult.snapshot}
          />
        </Dialog>
      )}
    </>
  )
}
