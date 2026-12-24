import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { getRouteApi, useRouterState } from '@tanstack/react-router'
import type { RowSelectionState } from '@tanstack/react-table'
import {
  Download,
  Eye,
  EyeOff,
  KeyRound,
  Layers,
  ListChecks,
  MoreHorizontal,
  Pin,
  PinOff,
  Plus,
  RefreshCw,
  Server,
  Tags,
  Trash2,
  Upload,
} from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  DataTableBulkActions,
  DataTableFacetedFilter,
  DataTablePage,
  DataTableRow,
  DataTableToolbar,
  useDataTable,
  useDataTableViewMode,
} from '@/components/data-table'
import { DataTableViewModeToggle } from '@/components/data-table/toolbar/view-mode-toggle'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { FilterCard } from '@/components/stat-badge'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { useMediaQuery } from '@/hooks'
import { useRowDetails } from '@/hooks/use-row-details'
import { useTableUrlState } from '@/hooks/use-table-url-state'
import { handleServerError } from '@/lib/handle-server-error'
import { getLobeIcon } from '@/lib/lobe-icon'
import { cn } from '@/lib/utils'

import {
  batchRefreshAccountUsage,
  batchUpdateAccounts,
  clearAccountErrors,
  deleteAccounts,
  getAccount,
  getAccountCredentials,
  getAccountGroups,
  patchAccountMetadata,
  setAccountEnabled,
  testAccount,
  updateAccountCredentials,
} from '../api'
import { getCNBOrganizations } from '../cnb-api'
import type { CNBOrganization } from '../cnb-types'
import { listCpaSources, setCpaCredentialsDisabled } from '../cpa-api'
import type {
  CpaCredential,
  CpaSource,
  CpaUsageItem,
  CpaUsageSnapshot,
} from '../cpa-types'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import { useAccounts } from '../hooks/use-accounts'
import { identityKey, metadataIdentity } from '../lib/account-metadata'
import { isNativeRateLimited } from '../lib/account-status'
import {
  cpaRefreshFailure,
  type CpaRefreshFailure,
} from '../lib/cpa-usage-errors'
import type { SiteAccountPlatform } from '../lib/site-account'
import {
  CHECKIN_IMPORT_EVENT,
  SITE_ACCOUNT_CREATE_EVENT,
  type SiteAccountCreateDetail,
} from '../lib/site-account-events'
import type {
  Account,
  AccountCredentialIdentity,
  AccountCredentialListResponse,
  AccountMetadataPatch,
  AccountStatCounts,
  AccountUsage,
  AccountUsageBatchItem,
  UnifiedAccountRow,
} from '../types'
import {
  canonicalPlatform,
  formatPlatformLabel,
  KNOWN_PLATFORM_FILTERS,
  platformIconKey,
} from './account-platform'
import { AccountUsageCell } from './account-usage-cell'
import {
  AccountsBatchEditDialog,
  type BatchEditField,
  type BatchEditSubmission,
  type BatchEditTarget,
} from './accounts-batch-edit-dialog'
import { AccountsCard } from './accounts-card'
import { useAccountsColumns } from './accounts-columns'
import { AccountsDetailsDialog } from './accounts-details-dialog'
import { AccountsExportDialog } from './accounts-export-dialog'
import { AccountsImportDialog } from './accounts-import-dialog'
import { AccountsMetadataDialog } from './accounts-metadata-dialog'
import { AccountsMutateDrawer } from './accounts-mutate-drawer'
import { AccountsStatChips, type AccountStatKey } from './accounts-stat-chips'
import { cpaErrorMessageKey } from './cpa-source-utils'
import { CpaSourcesDialog } from './cpa-sources-dialog'

const route = getRouteApi('/_authenticated/accounts/')
const emptyCpaSources: CpaSource[] = []
const ACCOUNTS_VIEW_MODE_STORAGE_KEY = 'accounts:view-mode'
const REFRESH_BATCH_SIZE = 100
const EMPTY_STAT_COUNTS: AccountStatCounts = {
  all: 0,
  normal: 0,
  abnormal: 0,
  disabled: 0,
  hidden: 0,
}
// Filter-only columns stay hidden; they only bind toolbar faceted filters.
const hiddenFilterColumns: Record<string, boolean> = {
  group_name: false,
  platform: false,
  type: false,
  pinned: false,
  visibility: false,
  sort: false,
}

function normalizeCpaUsageSnapshot(
  snapshot: CpaUsageSnapshot | AccountUsage | null | undefined
): CpaUsageSnapshot | null {
  if (!snapshot) return null
  if ('usage' in snapshot) return snapshot
  return { usage: snapshot, fetched_at: snapshot.fetched_at }
}

/** Builds a refresh item id shared by per-row and bulk refresh tracking. */
function refreshItemKey(item: number | CpaUsageItem): string {
  return typeof item === 'number'
    ? `local:${item}`
    : `cpa:${item.source_id}:${item.auth_index}`
}

/** The refresh item key of a normalized row. */
function refreshItemKeyForRow(row: UnifiedAccountRow): string {
  return row.kind === 'native'
    ? refreshItemKey(row.account.id)
    : refreshItemKey({
        source_id: row.sourceId,
        auth_index: row.credential.auth_index,
      })
}

/** Resolves the credential row key for one CPA refresh result. */
function refreshEntryKey(
  chunk: (number | CpaUsageItem)[],
  entry: AccountUsageBatchItem,
  sources: CpaSource[]
): string | null {
  if (entry.kind !== 'cpa' || !entry.auth_index) return null
  let sourceId = entry.source_id
  if (!sourceId) {
    const requested = chunk.find(
      (item): item is CpaUsageItem =>
        typeof item !== 'number' && item.auth_index === entry.auth_index
    )
    sourceId = requested?.source_id
  }
  if (!sourceId && sources.length === 1) sourceId = sources[0]?.id
  return sourceId ? `cpa:${sourceId}:${entry.auth_index}` : null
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
  const [siteCreate, setSiteCreate] = useState<{
    platform: SiteAccountPlatform
    siteUrl?: string
  } | null>(null)
  const [cnbDetails, setCnbDetails] = useState<Account | null>(null)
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

  const [metadataDialog, setMetadataDialog] = useState<{
    mode: 'group' | 'tags'
    targets: UnifiedAccountRow[]
  } | null>(null)
  const [batchEdit, setBatchEdit] = useState<{
    targets: BatchEditTarget[]
    initialField?: BatchEditField
  } | null>(null)
  const [batchFailures, setBatchFailures] = useState<
    { rowId: string; name: string; message: string }[]
  >([])
  const [viewMode, setViewMode] = useDataTableViewMode({
    storageKey: ACCOUNTS_VIEW_MODE_STORAGE_KEY,
    defaultMode: 'table',
  })
  const refreshRequest = useRef<ReturnType<typeof scope.begin> | null>(null)
  const [refreshingRowIds, setRefreshingRowIds] = useState<Set<string>>(
    () => new Set()
  )
  const [refreshFeedback, setRefreshFeedback] = useState<{
    running: boolean
    done: number
    total: number
    failed: number
  } | null>(null)
  // Failed CPA credential refreshes by row key. Values are message keys and
  // never include the credential name; the summary adds the credential name
  // once and row cells read the same key without it.
  const [cpaRowErrors, setCpaRowErrors] = useState<Map<string, string>>(
    () => new Map()
  )
  // Per-row refresh failures that isolate one CPA source until a saved probe
  // succeeds, so further clicks on that source cannot hammer a failing upstream.
  const [cpaSourceStops, setCpaSourceStops] = useState<Map<number, string>>(
    () => new Map()
  )
  // Snapshots produced by a manual refresh on this page. The list refetch that
  // follows a refresh can still carry the snapshot the server held when the
  // request started, so the newer local result stays visible until the server
  // reports an equal or newer `fetched_at`.
  const [refreshedUsage, setRefreshedUsage] = useState<
    Map<string, AccountUsage>
  >(() => new Map())
  const stopCpaSource = useCallback((sourceId: number, code: string) => {
    setCpaSourceStops((previous) => {
      if (previous.get(sourceId) === code) return previous
      const next = new Map(previous)
      next.set(sourceId, code)
      return next
    })
  }, [])
  const clearCpaRowError = useCallback((key: string) => {
    setCpaRowErrors((previous) => {
      if (!previous.has(key)) return previous
      const next = new Map(previous)
      next.delete(key)
      return next
    })
  }, [])
  const clearCpaRowErrors = useCallback((keys: string[]) => {
    setCpaRowErrors((previous) => {
      let next: Map<string, string> | null = null
      for (const key of keys) {
        if (!previous.has(key)) continue
        next ??= new Map(previous)
        next.delete(key)
      }
      return next ?? previous
    })
  }, [])
  // The credential keys currently in the list, kept fresh so a failure that
  // arrives while the list is refetching is not pruned.
  const liveRowKeysRef = useRef<Set<string> | null>(null)

  // The channel check-in panel asks for a site account or an import without
  // leaving its own page; these page-level hooks carry the request over.
  useEffect(() => {
    const handleSiteCreate = (event: Event) => {
      const detail = (event as CustomEvent<SiteAccountCreateDetail>).detail
      if (!detail?.platform) return
      setSiteCreate({
        platform: detail.platform,
        siteUrl: detail.siteUrl?.trim() || undefined,
      })
    }
    const handleImport = () => setImportOpen(true)
    window.addEventListener(SITE_ACCOUNT_CREATE_EVENT, handleSiteCreate)
    window.addEventListener(CHECKIN_IMPORT_EVENT, handleImport)
    return () => {
      window.removeEventListener(SITE_ACCOUNT_CREATE_EVENT, handleSiteCreate)
      window.removeEventListener(CHECKIN_IMPORT_EVENT, handleImport)
    }
  }, [])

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
      { columnId: 'group_name', searchKey: 'group_name', type: 'array' },
      { columnId: 'pinned', searchKey: 'pinned', type: 'array' },
      { columnId: 'visibility', searchKey: 'visibility', type: 'array' },
      { columnId: 'sort', searchKey: 'sort', type: 'array' },
    ],
  })

  const filters = Object.fromEntries(
    state.columnFilters.map((filter) => [
      filter.id,
      (filter.value as string[])[0],
    ])
  )
  const sourceFilter = filters.source ?? ''
  const groupNameFilter = filters.group_name ?? ''
  const pinnedFilter = filters.pinned ?? ''
  const visibilityFilter = filters.visibility ?? 'visible'
  const statusFilter = filters.status ?? ''
  // Rate limiting is derived from active-account cooldown timestamps, which the
  // credentials endpoint cannot match, so that option filters the page instead
  // of the server query.
  const rateLimitedOnly = statusFilter === 'rate_limited'
  const serverStatusFilter = rateLimitedOnly ? '' : statusFilter
  const sortFilter = filters.sort ?? 'priority'

  const pageIndex = state.pagination.pageIndex
  const pageSize = Math.min(state.pagination.pageSize, 100)
  // Three-state filter: an unset pin filter stays `undefined` so the server
  // does not narrow the list to either pinned or unpinned rows.
  let pinnedParam: boolean | undefined
  if (pinnedFilter === 'true') pinnedParam = true
  else if (pinnedFilter === 'false') pinnedParam = false
  const params = {
    p: pageIndex + 1,
    page_size: pageSize,
    keyword: state.globalFilter,
    platform: filters.platform,
    type: filters.type,
    status: serverStatusFilter || undefined,
    group_name: groupNameFilter || undefined,
    pinned: pinnedParam,
    visibility: visibilityFilter as 'visible' | 'all' | 'hidden',
    sort: sortFilter as
      | 'priority'
      | 'weight'
      | 'recent'
      | 'quota_remaining'
      | 'created',
  }
  const sourceScopeFilter = sourceFilter || 'all'
  const selectionScope = JSON.stringify({ ...params, sourceScopeFilter })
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

  // The unified credentials endpoint is the sole list authority. It applies
  // source/platform/type/status/visibility/pinned/group filters, sorting and
  // pagination on the server; the page never falls back to an unfiltered
  // legacy list. `type` stays a supported filter (local + CPA projection).
  const credentialsQuery = useQuery({
    queryKey: [...scope.queryKey, 'credentials', selectionScope],
    queryFn: ({ signal }) =>
      getAccountCredentials(
        {
          p: params.p,
          page_size: params.page_size,
          keyword: params.keyword,
          platform: params.platform,
          type: params.type,
          status: serverStatusFilter,
          group_name: params.group_name,
          pinned: params.pinned,
          visibility: params.visibility,
          sort: params.sort,
          source: sourceScopeFilter,
        },
        signal
      ),
    enabled: isRoot,
    retry: false,
    meta: { errorToast: false },
  })
  const credentials = credentialsQuery.data

  // CNB organizations are an operation overlay on ordinary `platform='cnb'`
  // credential rows: the credentials endpoint stays the sole list authority,
  // and this projection only adds status/quota/rotation to matching rows.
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

  const groupsQuery = useQuery({
    queryKey: [...scope.queryKey, 'account-groups', sourceScopeFilter],
    queryFn: ({ signal }) =>
      getAccountGroups(
        sourceScopeFilter === 'all' ? undefined : sourceScopeFilter,
        signal
      ),
    enabled: isRoot,
    retry: false,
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

  const sourceRevisionMap = useMemo(
    () => new Map(cpaSources.map((source) => [source.id, source.revision])),
    [cpaSources]
  )
  const sourceNameMap = useMemo(
    () => new Map(cpaSources.map((source) => [source.id, source.name])),
    [cpaSources]
  )
  // A server snapshot strictly newer than the local refresh wins; otherwise the
  // local result stays on screen so a stale refetch cannot roll it back.
  const freshUsage = useCallback(
    (key: string, server: AccountUsage | null | undefined) => {
      const local = refreshedUsage.get(key)
      if (!local) return server ?? null
      if ((local.fetched_at ?? 0) < (server?.fetched_at ?? 0)) return server
      return local
    },
    [refreshedUsage]
  )
  const freshCpaUsage = useCallback(
    (
      key: string,
      server: CpaUsageSnapshot | AccountUsage | null | undefined
    ): CpaUsageSnapshot | null => {
      const stored = normalizeCpaUsageSnapshot(server)
      const usage = freshUsage(key, stored?.usage)
      if (!usage) return stored
      return { ...stored, usage, fetched_at: usage.fetched_at }
    },
    [freshUsage]
  )
  const unifiedRows = useMemo<UnifiedAccountRow[]>(() => {
    return (credentials?.items ?? []).map((row) => {
      const raw = row as unknown as Record<string, unknown>
      if (row.kind === 'cpa') {
        const cpa = row as Extract<UnifiedAccountRow, { kind: 'cpa' }>
        const sourceId = cpa.sourceId ?? cpa.credential?.source_id ?? 0
        const sourceName =
          cpa.sourceName ||
          cpa.credential?.source_name ||
          sourceNameMap.get(sourceId) ||
          'CPA'
        return {
          ...cpa,
          sourceId,
          sourceName,
          sourceKey:
            cpa.sourceKey || (raw.source_key as string) || `cpa:${sourceId}`,
          sourceLabel:
            cpa.sourceLabel ||
            cpa.source_label ||
            (raw.source_label as string) ||
            `CPA · ${sourceName}`,
          rowId:
            cpa.rowId ||
            cpa.row_id ||
            (raw.row_id as string) ||
            `cpa:${sourceId}:${cpa.credential?.auth_index ?? cpa.name}`,
          name:
            cpa.credential?.email?.trim() ||
            cpa.credential?.account?.trim() ||
            cpa.credential?.label?.trim() ||
            cpa.name ||
            cpa.credential?.name ||
            cpa.credential?.auth_index ||
            '',
          platform: canonicalPlatform(cpa.platform || ''),
          type: cpa.type || cpaRowType(cpa.credential),
          status: cpa.status || cpaRowStatus(cpa.credential),
          pinned: Boolean(raw.pinned),
          hidden: Boolean(raw.hidden),
          group_name: typeof raw.group_name === 'string' ? raw.group_name : '',
          tags: Array.isArray(raw.tags) ? (raw.tags as string[]) : [],
          usage_snapshot: freshCpaUsage(
            `cpa:${sourceId}:${cpa.credential?.auth_index ?? ''}`,
            cpa.usage_snapshot ?? cpa.credential?.usage_snapshot
          ),
          usage_supported:
            cpa.usage_supported ?? cpa.credential?.usage_supported,
        }
      }
      // Contract kind is "local"; map it onto the existing native row shape.
      const account = (raw.account ?? raw) as Account
      const accountId = account.id ?? (raw.account_id as number)
      const local = row as unknown as Extract<
        UnifiedAccountRow,
        { kind: 'native' }
      >
      return {
        kind: 'native',
        rowId:
          local.rowId ||
          local.row_id ||
          (raw.row_id as string) ||
          `native:${accountId}`,
        sourceKey: 'local',
        sourceLabel:
          local.sourceLabel || (raw.source_label as string) || t('Local'),
        name: local.name || account.name || '',
        platform: canonicalPlatform(local.platform || account.platform || ''),
        type: local.type || account.type || '',
        status: local.status || account.status || '',
        pinned: Boolean(raw.pinned),
        hidden: Boolean(raw.hidden),
        group_name: typeof raw.group_name === 'string' ? raw.group_name : '',
        tags: Array.isArray(raw.tags) ? (raw.tags as string[]) : [],
        account: {
          ...account,
          id: accountId,
          usage_snapshot:
            freshUsage(`local:${accountId}`, account.usage_snapshot) ?? null,
        },
        cnb:
          canonicalPlatform(local.platform || account.platform || '') === 'cnb'
            ? cnbByAccountId.get(accountId)
            : undefined,
      }
    })
  }, [
    cnbByAccountId,
    credentials?.items,
    freshCpaUsage,
    freshUsage,
    sourceNameMap,
    t,
  ])

  // A deleted credential or a source that no longer exists in this scope
  // cannot keep a stale per-row refresh error on screen. A refresh failure
  // that arrives while the list is still loading stays until the list settles.
  useEffect(() => {
    if (unifiedRows.length === 0) return
    const liveKeys = new Set<string>()
    for (const row of unifiedRows) {
      if (row.kind !== 'cpa' || !row.sourceId) continue
      liveKeys.add(`cpa:${row.sourceId}:${row.credential.auth_index}`)
    }
    liveRowKeysRef.current = liveKeys
    setCpaRowErrors((previous) => {
      let next: Map<string, string> | null = null
      for (const key of previous.keys()) {
        if (liveKeys.has(key)) continue
        next ??= new Map(previous)
        next.delete(key)
      }
      return next ?? previous
    })
  }, [unifiedRows])

  const accounts = useMemo(
    () =>
      unifiedRows.flatMap((row) =>
        row.kind === 'native' ? [row.account] : []
      ),
    [unifiedRows]
  )
  const currentAccounts = useRef(accounts)
  useEffect(() => {
    currentAccounts.current = accounts
  }, [accounts])
  const details = useRowDetails(accounts, selectionScope)

  // The credentials response is re-created per fetch; memoize the error list so
  // the derived memos below keep stable identities between unrelated renders.
  const cpaErrors = useMemo(
    () => credentials?.errors ?? [],
    [credentials?.errors]
  )
  const rawCpaItems = useMemo(
    () =>
      unifiedRows.flatMap((row) =>
        row.kind === 'cpa' ? [row.credential] : []
      ),
    [unifiedRows]
  )

  const cpaErrorAlerts = useMemo(() => {
    const bySource = new Map<
      number,
      { sourceId: number; sourceName: string; code: string }
    >()
    for (const entry of cpaErrors) {
      const sourceId = entry.source_id ?? 0
      const code = entry.code || entry.error_class || ''
      bySource.set(sourceId, {
        sourceId,
        sourceName: entry.source_name || sourceNameMap.get(sourceId) || 'CPA',
        code,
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
    for (const [sourceId, code] of cpaSourceStops) {
      if (!bySource.has(sourceId)) {
        bySource.set(sourceId, {
          sourceId,
          sourceName: sourceNameMap.get(sourceId) || 'CPA',
          code,
        })
      }
    }
    return [...bySource.values()]
  }, [cpaErrors, runtimeStoppedSources, cpaSourceStops, sourceNameMap])

  const totalCount = credentials?.total ?? 0

  // The server counts every matching credential across local and CPA sources
  // before paging, so chip numbers never depend on the current page.
  const statCounts = credentials?.stats ?? EMPTY_STAT_COUNTS

  // The active chip is derived from the current filters instead of stored, so
  // URL navigation and a chip click can never disagree. "All" is the absence
  // of a status filter while showing visible rows (hidden rows stay excluded).
  // Rate limiting is a derived condition (an active local account inside its
  // cooldown window), and the credentials endpoint only matches exact stored
  // statuses. The status filter therefore narrows the current page instead of
  // widening the backend query.
  const displayedRows = useMemo(
    () =>
      rateLimitedOnly
        ? unifiedRows.filter(
            (row) =>
              row.kind === 'native' &&
              row.status === 'active' &&
              isNativeRateLimited(row.account)
          )
        : unifiedRows,
    [rateLimitedOnly, unifiedRows]
  )

  let activeStat: AccountStatKey = 'all'
  if (visibilityFilter === 'hidden') activeStat = 'hidden'
  else if (statusFilter === 'disabled') activeStat = 'disabled'
  else if (statusFilter === 'error') activeStat = 'abnormal'

  // Clicking a chip applies the filter it describes; clicking the active chip
  // clears back to "All". Visibility always resets to visible except for the
  // Hidden chip, which is the only chip that shows hidden rows.
  const applyStat = (next: AccountStatKey) => {
    const target = activeStat === next ? 'all' : next
    let nextStatus = ''
    if (target === 'disabled') nextStatus = 'disabled'
    else if (target === 'abnormal') nextStatus = 'error'
    else if (target === 'normal') nextStatus = 'active'
    const nextVisibility = target === 'hidden' ? 'hidden' : 'visible'
    state.onColumnFiltersChange((previous) => {
      const rest = previous.filter(
        (filter) => filter.id !== 'status' && filter.id !== 'visibility'
      )
      return [
        ...rest,
        ...(nextStatus ? [{ id: 'status', value: [nextStatus] }] : []),
        ...(nextVisibility === 'visible'
          ? []
          : [{ id: 'visibility', value: [nextVisibility] }]),
      ]
    })
  }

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
    return [...seen.entries()].map(([value, label]) => ({
      value,
      label,
      iconNode: (
        <span aria-hidden='true' className='inline-flex'>
          {getLobeIcon(platformIconKey(value) ?? label, 16)}
        </span>
      ),
    }))
  }, [accounts, rawCpaItems])

  const groupFilterOptions = useMemo(() => {
    const names = new Set<string>()
    for (const group of groupsQuery.data?.items ?? []) {
      if (group.name) names.add(group.name)
    }
    for (const group of credentials?.groups ?? []) {
      if (group) names.add(group)
    }
    for (const row of unifiedRows) {
      if (row.group_name) names.add(row.group_name)
    }
    return [...names]
      .sort((a, b) => a.localeCompare(b))
      .map((name) => ({ value: name, label: name }))
  }, [credentials?.groups, groupsQuery.data?.items, unifiedRows])

  const pinnedFilterOptions = useMemo(
    () => [
      { value: 'true', label: t('Pinned') },
      { value: 'false', label: t('Unpinned') },
    ],
    [t]
  )
  const visibilityFilterOptions = useMemo(
    () => [
      { value: 'visible', label: t('Visible') },
      { value: 'all', label: t('All') },
      { value: 'hidden', label: t('Hidden') },
    ],
    [t]
  )
  const sortFilterOptions = useMemo(
    () => [
      { value: 'priority', label: t('Priority') },
      { value: 'weight', label: t('Weight') },
      { value: 'recent', label: t('Recently used') },
      { value: 'quota_remaining', label: t('Remaining quota') },
      { value: 'created', label: t('Created time') },
    ],
    [t]
  )

  const markRefreshing = useCallback((keys: string[], active: boolean) => {
    setRefreshingRowIds((previous) => {
      const next = new Set(previous)
      for (const key of keys) {
        if (active) next.add(key)
        else next.delete(key)
      }
      return next
    })
  }, [])

  // Refresh results are written into the list cache before the refetch settles
  // so the row, its card and the details dialog all show the new snapshot
  // immediately. The refetch then reconciles with the stored server value.
  const applyUsageResults = useCallback(
    (results: AccountUsageBatchItem[]) => {
      const byAccount = new Map<number, AccountUsage>()
      const byCredential = new Map<string, AccountUsage>()
      for (const result of results) {
        // CPA results carry `{usage, fetched_at}`; local results carry the
        // usage object itself. Both are reduced to the rendered snapshot.
        const usage = normalizeCpaUsageSnapshot(result.usage_snapshot)?.usage
        if (!usage) continue
        if (typeof result.id === 'number') {
          byAccount.set(result.id, usage)
          continue
        }
        if (result.source_id && result.auth_index) {
          byCredential.set(`${result.source_id}:${result.auth_index}`, usage)
          continue
        }
        if (result.kind === 'cpa' && result.auth_index) {
          const source = cpaSources.find((candidate) =>
            unifiedRows.some(
              (row) =>
                row.kind === 'cpa' &&
                row.sourceId === candidate.id &&
                row.credential.auth_index === result.auth_index
            )
          )
          if (source) {
            byCredential.set(`${source.id}:${result.auth_index}`, usage)
          }
        }
      }
      if (byAccount.size === 0 && byCredential.size === 0) return
      setRefreshedUsage((previous) => {
        const next = new Map(previous)
        for (const [id, snapshot] of byAccount) {
          next.set(`local:${id}`, snapshot)
        }
        for (const [key, snapshot] of byCredential) {
          next.set(`cpa:${key}`, snapshot)
        }
        return next
      })
      // A successful refresh replaces the previous failure of that row.
      clearCpaRowErrors([...byCredential.keys()].map((key) => `cpa:${key}`))
      // Only the pages currently on screen are rewritten. Other cached pages
      // were invalidated by a filter change; writing them would also clear the
      // invalidated flag and show stale rows again on return.
      const credentialQueryKey = [...scope.queryKey, 'credentials']
      for (const query of client
        .getQueryCache()
        .findAll({ queryKey: credentialQueryKey })) {
        if (query.getObserversCount() === 0) continue
        client.setQueryData<AccountCredentialListResponse>(
          query.queryKey,
          (previous) => {
            if (!previous || !Array.isArray(previous.items)) return undefined
            const items = previous.items.map((row) => {
              if (row.kind === 'native') {
                const account = (row as Record<string, unknown>).account as
                  | Account
                  | undefined
                const snapshot = account ? byAccount.get(account.id) : undefined
                if (!account || !snapshot) return row
                return {
                  ...row,
                  account: {
                    ...account,
                    usage_snapshot: snapshot,
                    usage_fetched_at: snapshot.fetched_at,
                  },
                }
              }
              const credential = (
                row as Extract<UnifiedAccountRow, { kind: 'cpa' }>
              ).credential
              const sourceId = credential.source_id
              if (!sourceId) return row
              const snapshot = byCredential.get(
                `${sourceId}:${credential.auth_index}`
              )
              if (!snapshot) return row
              return {
                ...row,
                credential: {
                  ...credential,
                  usage_snapshot: {
                    usage: snapshot,
                    fetched_at: snapshot.fetched_at,
                  },
                },
              }
            })
            const changed = items.some(
              (item, index) => item !== previous.items[index]
            )
            return changed ? { ...previous, items } : undefined
          }
        )
      }
    },
    [clearCpaRowErrors, client, cpaSources, scope.queryKey, unifiedRows]
  )

  // One failure handler for both branches of a row refresh: a source-level
  // failure stops the whole source, a credential-level failure keeps the source
  // usable and shows that row's real reason in its meter, the summary alert and
  // a toast.
  const applyCpaRefreshFailure = useCallback(
    (key: string, rowName: string, failure: CpaRefreshFailure) => {
      if (failure.sourceStopCode) {
        const sourceId = Number(key.split(':')[1])
        stopCpaSource(sourceId, failure.sourceStopCode)
        clearCpaRowError(key)
        return
      }
      setCpaRowErrors((previous) => {
        const next = new Map(previous)
        next.set(key, failure.messageKey)
        return next
      })
      toast.error(`${rowName}: ${t(failure.messageKey)}`)
    },
    [clearCpaRowError, stopCpaSource, t]
  )
  // Mixed batch refresh: up to 100 items per request, local ids and CPA
  // credentials in the same call. Progress and the failure count stay visible
  // until the next refresh starts.
  const refresh = useMutation({
    mutationFn: async (items: (number | CpaUsageItem)[]) => {
      const owner = scope.begin()
      refreshRequest.current?.abort()
      refreshRequest.current = owner
      let done = 0
      let failed = 0
      try {
        setRefreshFeedback({ running: true, done, total: items.length, failed })
        for (
          let offset = 0;
          offset < items.length && owner.isCurrent();
          offset += REFRESH_BATCH_SIZE
        ) {
          const chunk = items.slice(offset, offset + REFRESH_BATCH_SIZE)
          markRefreshing(chunk.map(refreshItemKey), true)
          try {
            const results = await batchRefreshAccountUsage(chunk, owner.signal)
            if (!owner.isCurrent()) return
            const list = Array.isArray(results) ? results : []
            for (const entry of list) {
              if (entry.success === false) continue
              const entryKey = refreshEntryKey(chunk, entry, cpaSources)
              if (entryKey) clearCpaRowError(entryKey)
            }
            failed += list.filter((entry) => entry.success === false).length
            applyUsageResults(list)
            done += chunk.length
            setRefreshFeedback({
              running: done < items.length,
              done,
              total: items.length,
              failed,
            })
          } catch (error) {
            if (owner.isCurrent()) {
              failed += chunk.length
              done += chunk.length
              setRefreshFeedback({
                running: done < items.length,
                done,
                total: items.length,
                failed,
              })
              handleServerError(error)
            }
          } finally {
            markRefreshing(chunk.map(refreshItemKey), false)
          }
        }
        if (owner.isCurrent()) {
          await client.invalidateQueries({ queryKey: scope.queryKey })
          setRefreshFeedback((previous) =>
            previous ? { ...previous, running: false } : previous
          )
        }
      } finally {
        owner.finish()
      }
    },
    meta: { errorToast: false },
  })
  useEffect(() => () => refreshRequest.current?.abort(), [selectionScope])

  const refreshOne = useCallback(
    async (row: UnifiedAccountRow) => {
      const item: number | CpaUsageItem =
        row.kind === 'native'
          ? row.account.id
          : { source_id: row.sourceId, auth_index: row.credential.auth_index }
      const key = refreshItemKey(item)
      if (row.kind === 'cpa' && cpaSourceStops.has(row.sourceId)) return
      markRefreshing([key], true)
      clearCpaRowError(key)
      try {
        const results = await batchRefreshAccountUsage([item])
        applyUsageResults(Array.isArray(results) ? results : [])
        const failure =
          (results ?? []).find(
            (entry: AccountUsageBatchItem) => entry.success === false
          ) ?? null
        if (failure) {
          if (row.kind === 'cpa') {
            applyCpaRefreshFailure(key, row.name, cpaRefreshFailure(failure))
          } else {
            handleServerError(new Error(failure.message))
          }
        } else {
          clearCpaRowError(key)
        }
        await client.invalidateQueries({ queryKey: scope.queryKey })
      } catch (error) {
        if (row.kind === 'cpa') {
          applyCpaRefreshFailure(key, row.name, cpaRefreshFailure(error))
        } else {
          handleServerError(error)
        }
      } finally {
        markRefreshing([key], false)
      }
    },
    [
      applyCpaRefreshFailure,
      applyUsageResults,
      clearCpaRowError,
      client,
      cpaSourceStops,
      markRefreshing,
      scope.queryKey,
    ]
  )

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

  const handleCpaSourceRecovered = useCallback((source: CpaSource) => {
    setCpaSourceStops((previous) => {
      if (!previous.has(source.id)) return previous
      const next = new Map(previous)
      next.delete(source.id)
      return next
    })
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

  // Metadata writes always send only the explicitly changed fields: a pin
  // toggle sends just `pinned`, hiding sends just `hidden`, and group/tags
  // edits come from the dialog. Never a whole row back to the server.
  const metadataUpdate = useMutation({
    mutationFn: async (input: {
      targets: UnifiedAccountRow[]
      patch: AccountMetadataPatch
    }) => {
      const owner = scope.begin()
      try {
        const items: AccountCredentialIdentity[] = input.targets.map((target) =>
          metadataIdentity(target)
        )
        const result = await patchAccountMetadata(
          items,
          input.patch,
          owner.signal
        )
        if (!owner.isCurrent()) return
        const changed = new Set(
          input.targets.map((target) => identityKey(metadataIdentity(target)))
        )
        await client.invalidateQueries({ queryKey: scope.queryKey })
        if (result.updated !== changed.size) {
          handleServerError(new Error(t('Failed to update account metadata')))
        }
        setMetadataDialog(null)
      } catch (error) {
        if (owner.isCurrent()) handleServerError(error)
      } finally {
        owner.finish()
      }
    },
    retry: false,
    meta: { errorToast: false },
  })

  const togglePin = useCallback(
    (row: UnifiedAccountRow) => {
      metadataUpdate.mutate({ targets: [row], patch: { pinned: !row.pinned } })
    },
    [metadataUpdate]
  )
  const toggleHidden = useCallback(
    (row: UnifiedAccountRow) => {
      metadataUpdate.mutate({ targets: [row], patch: { hidden: !row.hidden } })
    },
    [metadataUpdate]
  )
  const openGroupEdit = useCallback((row: UnifiedAccountRow) => {
    setMetadataDialog({ mode: 'group', targets: [row] })
  }, [])
  const openTagsEdit = useCallback((row: UnifiedAccountRow) => {
    setMetadataDialog({ mode: 'tags', targets: [row] })
  }, [])

  const columns = useAccountsColumns({
    sourceRevisionMap,
    refreshingRowIds,
    stoppedSourceIds: new Set(cpaSourceStops.keys()),
    cpaRowErrors,
    onRefreshUsage: refreshOne,
    onEdit: setEditor,
    onDelete: (account) => setDeleteTargets([account]),
    onTest: (account) => testing.mutate(account),
    onManageCnb: (account) => {
      const owner = scope.begin()
      void getAccount(account.id, owner.signal)
        .then((fresh) => {
          if (owner.isCurrent()) setCnbDetails(fresh)
        })
        .catch((error: unknown) => {
          if (owner.isCurrent()) handleServerError(error)
        })
        .finally(() => owner.finish())
    },
    onManageCpaSource: handleManageCpaSource,
    onTogglePin: togglePin,
    onToggleHidden: toggleHidden,
    onEditGroup: openGroupEdit,
    onEditTags: openTagsEdit,
  })

  const visibleRowKeys = useMemo(
    () => new Set(unifiedRows.map((row) => row.rowId)),
    [unifiedRows]
  )
  const { constrainedRowSelection, selectionConstrained } = useMemo(() => {
    const constrained: RowSelectionState = {}
    let pruned = false
    for (const [key, isSelected] of Object.entries(rowSelection)) {
      if (!isSelected) continue
      // Selection may only reference rows on the current data/page, so drop
      // keys that just left the page before the table derives selected rows.
      if (visibleRowKeys.has(key)) constrained[key] = true
      else pruned = true
    }
    return {
      constrainedRowSelection: constrained,
      selectionConstrained: pruned,
    }
  }, [rowSelection, visibleRowKeys])
  // React's documented render-time state adjustment: keys that left the page
  // are dropped from the state itself, so returning to that page cannot
  // resurrect a stale selection.
  if (selectionConstrained) setRowSelection(constrainedRowSelection)

  // Pagination correction only after the unified query settled.
  const { table } = useDataTable({
    data: displayedRows,
    columns,
    ...state,
    pagination: { pageIndex, pageSize },
    ensurePageInRange:
      credentialsQuery.isSuccess && !credentialsQuery.isFetching
        ? state.ensurePageInRange
        : undefined,
    rowSelection: constrainedRowSelection,
    onRowSelectionChange: setRowSelection,
    manualPagination: true,
    manualFiltering: true,
    enableRowSelection: true,
    getRowId: (row) => row.rowId,
    totalCount,
    initialColumnVisibility: hiddenFilterColumns,
  })

  const selectedRows = table
    .getFilteredSelectedRowModel()
    .rows.map((row) => row.original)
  const selected = selectedRows.flatMap((row) =>
    row.kind === 'native' ? [row.account] : []
  )
  const selectedNativeIDs = selected.map((account) => account.id)
  const selectedCpaItems: CpaUsageItem[] = selectedRows.flatMap((row) =>
    row.kind === 'cpa'
      ? [{ source_id: row.sourceId, auth_index: row.credential.auth_index }]
      : []
  )
  const visibleNativeIDs = accounts.map((account) => account.id)
  // Export scope: a CPA-only selection holds no local accounts, so local export
  // stays disabled instead of widening to page rows. Only an empty selection
  // falls back to the local accounts on the current page.
  const exportIDs =
    selectedRows.length > 0 ? selectedNativeIDs : visibleNativeIDs

  const closeCredentials = () => {
    if (credentialUpdate.isPending) return
    setCredentialTargets(null)
    setCredentialJSON('')
    setClearFields('')
    setCredentialError('')
  }

  const handleRefreshAll = () => {
    const items: (number | CpaUsageItem)[] = [
      ...accounts.map((account) => account.id),
      ...(selectedRows.length > 0
        ? selectedCpaItems
        : rawCpaItems.flatMap((credential) =>
            credential.source_id
              ? [
                  {
                    source_id: credential.source_id,
                    auth_index: credential.auth_index,
                  },
                ]
              : []
          )),
    ]
    if (items.length > 0) {
      refresh.mutate(items)
    } else {
      void credentialsQuery.refetch()
    }
  }

  const openBatchEdit = (initialField?: BatchEditField) => {
    const targets: BatchEditTarget[] = selectedRows.map((row) => ({
      id: metadataIdentity(row),
      rowId: row.rowId,
      name: row.name,
      kind: row.kind === 'native' ? 'local' : 'cpa',
      accountId: row.kind === 'native' ? row.account.id : undefined,
      groupName: row.group_name ?? '',
      tags: row.tags ?? [],
    }))
    setBatchFailures([])
    setBatchEdit({ targets, initialField })
  }

  // Applies one batch edit submission: metadata first, then the local-only
  // patch. Per-item failures come back with the item id so the dialog can keep
  // exactly those rows selected and show each reason.
  const applyBatchEdit = async (submission: BatchEditSubmission) => {
    const owner = scope.begin()
    const failures: { rowId: string; name: string; message: string }[] = []
    const targetsById = new Map(
      (batchEdit?.targets ?? []).map((target) => [
        identityKey(target.id),
        target,
      ])
    )
    try {
      if (submission.metadata) {
        try {
          const result = await patchAccountMetadata(
            submission.metadata.items,
            submission.metadata.patch,
            owner.signal
          )
          if (!owner.isCurrent()) return
          if (result.updated !== submission.metadata.items.length) {
            // The endpoint only reports how many items it wrote, not which
            // ones failed, so the dialog names the gap and keeps every
            // selected row instead of claiming success.
            const missing = submission.metadata.items.length - result.updated
            for (let index = 0; index < missing; index += 1) {
              failures.push({
                rowId: '',
                name: t('Account metadata'),
                message: t('Failed to update account metadata'),
              })
            }
          }
        } catch (error) {
          const message =
            error instanceof Error && error.message
              ? error.message
              : t('Failed to update account metadata')
          for (const item of submission.metadata.items) {
            const target = targetsById.get(identityKey(item))
            failures.push({
              rowId: target?.rowId ?? '',
              name: target?.name ?? '',
              message,
            })
          }
        }
      }
      if (submission.update && submission.update.ids.length > 0) {
        try {
          const results = await batchUpdateAccounts(
            submission.update.ids,
            submission.update.patch,
            owner.signal
          )
          if (!owner.isCurrent()) return
          for (const entry of results ?? []) {
            if (entry.success) continue
            const rowId = `local:${entry.id}`
            const target = [...targetsById.values()].find(
              (candidate) => candidate.rowId === rowId
            )
            failures.push({
              rowId,
              name: target?.name ?? `#${entry.id}`,
              message: entry.message || t('Failed to update the account'),
            })
          }
        } catch (error) {
          const message =
            error instanceof Error && error.message
              ? error.message
              : t('Failed to update the account')
          for (const id of submission.update.ids) {
            const rowId = `local:${id}`
            const target = [...targetsById.values()].find(
              (candidate) => candidate.rowId === rowId
            )
            failures.push({
              rowId,
              name: target?.name ?? `#${id}`,
              message,
            })
          }
        }
      }
      if (!owner.isCurrent()) return
      // Report failures before the list refetch: the refetch rebuilds rows and
      // must never wait for, or swallow, the per-item reasons.
      if (failures.length > 0) {
        setBatchFailures(failures)
        // A metadata count gap has no failing row id; keep the whole
        // selection so the operator can inspect and retry.
        const metadataPartialFailure = failures.some(
          (entry) => entry.rowId === '' && entry.name === t('Account metadata')
        )
        const failedIds = new Set(
          failures.map((entry) => entry.rowId).filter(Boolean)
        )
        table.setRowSelection(
          metadataPartialFailure
            ? Object.fromEntries(
                (batchEdit?.targets ?? []).map((target) => [target.rowId, true])
              )
            : Object.fromEntries([...failedIds].map((id) => [id, true]))
        )
      } else {
        setBatchEdit(null)
        setBatchFailures([])
      }
      await client.invalidateQueries({ queryKey: scope.queryKey })
    } finally {
      owner.finish()
    }
  }

  const batchEditSubmit = useMutation({
    mutationFn: (submission: BatchEditSubmission) => applyBatchEdit(submission),
    retry: false,
    meta: { errorToast: false },
  })

  // Enables or disables the selection. Local rows go through the batch status
  // patch; CPA rows travel per source because the (source_id, auth_index) pair,
  // not the visible name, identifies them upstream. A mixed selection sends
  // both calls and merges the per-item results, naming every failure.
  const enableDisable = useMutation({
    mutationFn: async (disabled: boolean) => {
      const owner = scope.begin()
      const failures: string[] = []
      try {
        if (selectedNativeIDs.length > 0) {
          const local = await setAccountEnabled(
            selectedNativeIDs,
            disabled,
            owner.signal
          )
          for (const entry of local) {
            if (entry.success) continue
            const name =
              selected.find((item) => item.id === entry.id)?.name ??
              String(entry.id ?? '')
            failures.push(`${name}: ${entry.message ?? t('Failed')}`)
          }
        }
        const bySource = new Map<number, string[]>()
        for (const item of selectedCpaItems) {
          const list = bySource.get(item.source_id) ?? []
          list.push(item.auth_index)
          bySource.set(item.source_id, list)
        }
        for (const [sourceId, authIndexes] of bySource) {
          const sourceRows = selectedRows.filter(
            (candidate) =>
              candidate.kind === 'cpa' && candidate.sourceId === sourceId
          )
          const sourceFailure = (name: string | undefined, message: string) =>
            `${name ?? t('CPA source')}: ${message}`
          try {
            const result = await setCpaCredentialsDisabled(
              sourceId,
              authIndexes.map((authIndex) => ({
                auth_index: authIndex,
                disabled,
              })),
              owner.signal
            )
            for (const entry of result.items ?? []) {
              if (entry.success) continue
              const row = sourceRows.find(
                (candidate) =>
                  candidate.kind === 'cpa' &&
                  candidate.credential.auth_index === entry.auth_index
              )
              failures.push(
                sourceFailure(
                  row?.name ?? entry.auth_index,
                  entry.message ?? t('Failed')
                )
              )
            }
          } catch (error) {
            const message =
              error instanceof Error && error.message
                ? error.message
                : t('Failed')
            for (const authIndex of authIndexes) {
              const row = sourceRows.find(
                (candidate) =>
                  candidate.kind === 'cpa' &&
                  candidate.credential.auth_index === authIndex
              )
              failures.push(sourceFailure(row?.name ?? authIndex, message))
            }
          }
        }
        if (owner.isCurrent()) {
          if (failures.length > 0) {
            toast.error(failures.join('\n'))
          } else {
            toast.success(
              disabled ? t('Accounts disabled') : t('Accounts enabled')
            )
          }
          await client.invalidateQueries({ queryKey: scope.queryKey })
        }
      } catch (error) {
        if (owner.isCurrent()) handleServerError(error)
      } finally {
        owner.finish()
      }
    },
    retry: false,
    meta: { errorToast: false },
  })

  const isLoading = credentialsQuery.isLoading
  const isFetching = credentialsQuery.isFetching
  // Mobile keeps the compact single-column list; the card-grid view and its
  // 2/3-column breakpoints only apply to desktop widths.
  const isMobileViewport = useMediaQuery('(max-width: 640px)')

  return (
    <>
      <SectionPageLayout fixedContent stackActionsOnMobile>
        <SectionPageLayout.Title>{t('Accounts')}</SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <div className='flex flex-wrap items-center gap-2'>
            <Button
              size='sm'
              variant='outline'
              disabled={
                refresh.isPending ||
                (accounts.length === 0 && enabledCpaSources.length === 0)
              }
              onClick={handleRefreshAll}
            >
              <RefreshCw
                className={cn('size-4', refresh.isPending && 'animate-spin')}
                aria-hidden='true'
              />
              {t('Refresh usage')}
            </Button>
            <Button size='sm' onClick={() => setEditor('create')}>
              <Plus className='size-4' aria-hidden='true' />
              {t('Create account')}
            </Button>
            <DropdownMenu modal={false}>
              <DropdownMenuTrigger
                render={
                  <Button size='sm' variant='outline' aria-label={t('More')}>
                    <MoreHorizontal className='size-4' aria-hidden='true' />
                  </Button>
                }
              />
              <DropdownMenuContent align='end' className='w-52'>
                <DropdownMenuItem onClick={() => setCpaDialog({ open: true })}>
                  <Server className='size-4' aria-hidden='true' />
                  {cpaSources.length > 0
                    ? t('CPA sources ({{count}})', {
                        count: cpaSources.length,
                      })
                    : t('CPA sources')}
                </DropdownMenuItem>
                <DropdownMenuItem onClick={() => setImportOpen(true)}>
                  <Upload className='size-4' aria-hidden='true' />
                  {t('Import accounts')}
                </DropdownMenuItem>
                <DropdownMenuItem
                  disabled={exportIDs.length === 0}
                  onClick={() => setExportTargets(exportIDs)}
                >
                  <Download className='size-4' aria-hidden='true' />
                  {t('Export accounts')}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          {credentialsQuery.isError ? (
            <ErrorState
              title={t('Failed to load accounts')}
              onRetry={() => {
                void credentialsQuery.refetch()
              }}
            />
          ) : (
            <div className='flex h-full min-h-0 flex-col gap-3'>
              {refreshFeedback && (
                <p
                  role='status'
                  className='text-muted-foreground text-xs tabular-nums'
                >
                  {refreshFeedback.running
                    ? t('Refreshing usage {{done}}/{{total}}', {
                        done: refreshFeedback.done,
                        total: refreshFeedback.total,
                      })
                    : t('Usage refreshed: {{done}} done, {{failed}} failed', {
                        done: refreshFeedback.total,
                        failed: refreshFeedback.failed,
                      })}
                </p>
              )}
              {cpaRowErrors.size > 0 && (
                <Alert variant='destructive'>
                  <AlertTitle>{t('CPA credential refresh failed')}</AlertTitle>
                  <AlertDescription>
                    <ul className='list-inside list-disc text-sm'>
                      {[...cpaRowErrors.entries()].map(([key, message]) => {
                        const row = unifiedRows.find(
                          (candidate) => refreshItemKeyForRow(candidate) === key
                        )
                        return (
                          <li key={key}>
                            {row
                              ? `${row.name}: ${t(message)}`
                              : `${key}: ${t(message)}`}
                          </li>
                        )
                      })}
                    </ul>
                  </AlertDescription>
                </Alert>
              )}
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
                      <Server className='size-4' aria-hidden='true' />
                      {t('Manage source')}
                    </Button>
                  </AlertDescription>
                </Alert>
              )}
              <div
                className='flex min-h-0 flex-1 flex-col gap-2'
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
                  enableCardView={!isMobileViewport}
                  viewMode={viewMode}
                  onViewModeChange={setViewMode}
                  renderCard={(row, { isSelected }) => {
                    const original = row.original
                    const rowProps =
                      original.kind === 'native'
                        ? {
                            ...details.getRowProps(
                              original.account,
                              `${t('Details')} #${original.account.id}: ${original.account.name}`
                            ),
                          }
                        : { 'aria-label': original.name }
                    return (
                      <AccountsCard
                        row={row}
                        isSelected={isSelected}
                        interactive={original.kind === 'native'}
                        rowProps={rowProps}
                      />
                    )
                  }}
                  cardGridClassName='grid grid-cols-1 gap-3 sm:gap-4 md:grid-cols-2 lg:grid-cols-3'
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
                  toolbar={
                    <FilterCard
                      role='region'
                      aria-label={t('Account filters')}
                      className='space-y-2'
                    >
                      <AccountsStatChips
                        active={activeStat}
                        counts={statCounts}
                        isLoading={isLoading}
                        onChange={applyStat}
                      />
                      <DataTableToolbar
                        table={table}
                        searchPlaceholder={t('Filter by name...')}
                        searchDebounceMs={400}
                        onReset={() => setRowSelection({})}
                        additionalSearch={
                          <div className='flex min-w-0 flex-wrap items-center gap-2'>
                            <DataTableFacetedFilter
                              column={table.getColumn('source')}
                              title={t('Source')}
                              options={sourceFilterOptions}
                              singleSelect
                            />
                            <DataTableFacetedFilter
                              column={table.getColumn('platform')}
                              title={t('Platform')}
                              options={platformFilterOptions}
                              singleSelect
                            />
                            <DataTableFacetedFilter
                              column={table.getColumn('type')}
                              title={t('Type')}
                              options={[
                                { value: 'oauth', label: 'OAuth' },
                                {
                                  value: 'setup-token',
                                  label: t('Setup token'),
                                },
                                { value: 'apikey', label: t('API Key') },
                                { value: 'upstream', label: t('Upstream') },
                              ]}
                              singleSelect
                            />
                            <DataTableFacetedFilter
                              column={table.getColumn('status')}
                              title={t('Status')}
                              options={[
                                { value: 'active', label: t('Active') },
                                { value: 'disabled', label: t('Disabled') },
                                { value: 'error', label: t('Error') },
                                {
                                  value: 'rate_limited',
                                  label: t('Rate limited'),
                                },
                              ]}
                              singleSelect
                            />
                            <DataTableFacetedFilter
                              column={table.getColumn('group_name')}
                              title={t('Group')}
                              options={groupFilterOptions}
                              singleSelect
                            />
                            <DataTableFacetedFilter
                              column={table.getColumn('pinned')}
                              title={t('Pinned')}
                              options={pinnedFilterOptions}
                              singleSelect
                            />
                            <DataTableFacetedFilter
                              column={table.getColumn('visibility')}
                              title={t('Visibility')}
                              options={visibilityFilterOptions}
                              singleSelect
                            />
                            <Select
                              value={sortFilter}
                              items={sortFilterOptions}
                              onValueChange={(value) => {
                                if (!value) return
                                state.onColumnFiltersChange((previous) => {
                                  const rest = previous.filter(
                                    (filter) => filter.id !== 'sort'
                                  )
                                  return value === 'priority'
                                    ? rest
                                    : [...rest, { id: 'sort', value: [value] }]
                                })
                              }}
                            >
                              <SelectTrigger
                                aria-label={t('Sort')}
                                className='bg-background w-[140px]'
                              >
                                <SelectValue />
                              </SelectTrigger>
                              <SelectContent>
                                {sortFilterOptions.map((option) => (
                                  <SelectItem
                                    key={option.value}
                                    value={option.value}
                                  >
                                    {option.label}
                                  </SelectItem>
                                ))}
                              </SelectContent>
                            </Select>
                            <DataTableViewModeToggle
                              value={viewMode}
                              onChange={setViewMode}
                            />
                          </div>
                        }
                      />
                    </FilterCard>
                  }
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
                      entityName={t('Account')}
                      placement='inline'
                    >
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={selectedRows.length === 0}
                        onClick={() => openBatchEdit()}
                      >
                        {t('Batch edit')}
                      </Button>
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={
                          refresh.isPending ||
                          (selectedNativeIDs.length === 0 &&
                            selectedCpaItems.length === 0)
                        }
                        onClick={() =>
                          refresh.mutate(
                            selectedRows.map((row) =>
                              row.kind === 'native'
                                ? row.account.id
                                : {
                                    source_id: row.sourceId,
                                    auth_index: row.credential.auth_index,
                                  }
                            )
                          )
                        }
                      >
                        <RefreshCw className='size-4' aria-hidden='true' />
                        {t('Refresh usage')}
                      </Button>
                      <DropdownMenu modal={false}>
                        <DropdownMenuTrigger
                          render={
                            <Button
                              size='sm'
                              variant='outline'
                              aria-label={t('More')}
                            >
                              <MoreHorizontal
                                className='size-4'
                                aria-hidden='true'
                              />
                            </Button>
                          }
                        />
                        <DropdownMenuContent align='start' className='w-56'>
                          <DropdownMenuItem
                            disabled={
                              metadataUpdate.isPending ||
                              selectedRows.length === 0
                            }
                            onClick={() =>
                              metadataUpdate.mutate({
                                targets: selectedRows,
                                patch: { pinned: true },
                              })
                            }
                          >
                            <Pin className='size-4' aria-hidden='true' />
                            {t('Pin')}
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            disabled={
                              metadataUpdate.isPending ||
                              selectedRows.length === 0
                            }
                            onClick={() =>
                              metadataUpdate.mutate({
                                targets: selectedRows,
                                patch: { pinned: false },
                              })
                            }
                          >
                            <PinOff className='size-4' aria-hidden='true' />
                            {t('Unpin')}
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            disabled={
                              metadataUpdate.isPending ||
                              selectedRows.length === 0
                            }
                            onClick={() =>
                              metadataUpdate.mutate({
                                targets: selectedRows,
                                patch: { hidden: true },
                              })
                            }
                          >
                            <EyeOff className='size-4' aria-hidden='true' />
                            {t('Hide')}
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            disabled={
                              metadataUpdate.isPending ||
                              selectedRows.length === 0
                            }
                            onClick={() =>
                              metadataUpdate.mutate({
                                targets: selectedRows,
                                patch: { hidden: false },
                              })
                            }
                          >
                            <Eye className='size-4' aria-hidden='true' />
                            {t('Restore')}
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            disabled={
                              metadataUpdate.isPending ||
                              selectedRows.length === 0
                            }
                            onClick={() =>
                              setMetadataDialog({
                                mode: 'group',
                                targets: selectedRows,
                              })
                            }
                          >
                            <Layers className='size-4' aria-hidden='true' />
                            {t('Change group')}
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            disabled={
                              metadataUpdate.isPending ||
                              selectedRows.length === 0
                            }
                            onClick={() =>
                              setMetadataDialog({
                                mode: 'tags',
                                targets: selectedRows,
                              })
                            }
                          >
                            <Tags className='size-4' aria-hidden='true' />
                            {t('Edit tags')}
                          </DropdownMenuItem>
                          <DropdownMenuSeparator />
                          <DropdownMenuItem
                            disabled={
                              clearError.isPending ||
                              selectedNativeIDs.length === 0
                            }
                            onClick={() => clearError.mutate(selectedNativeIDs)}
                          >
                            <ListChecks className='size-4' aria-hidden='true' />
                            {t('Clear errors')}
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            disabled={selectedNativeIDs.length === 0}
                            onClick={() => {
                              setCredentialError('')
                              setCredentialJSON('')
                              setClearFields('')
                              setCredentialTargets(selectedNativeIDs)
                            }}
                          >
                            <KeyRound className='size-4' aria-hidden='true' />
                            {t('Update credentials')}
                          </DropdownMenuItem>
                          <DropdownMenuSeparator />
                          <DropdownMenuItem
                            disabled={enableDisable.isPending}
                            onClick={() => enableDisable.mutate(false)}
                          >
                            {t('Enable')}
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            disabled={enableDisable.isPending}
                            onClick={() => enableDisable.mutate(true)}
                          >
                            {t('Disable')}
                          </DropdownMenuItem>
                          <DropdownMenuSeparator />
                          <DropdownMenuItem
                            variant='destructive'
                            disabled={selectedNativeIDs.length === 0}
                            onClick={() => setDeleteTargets(selected)}
                          >
                            <Trash2 className='size-4' aria-hidden='true' />
                            {t('Delete selected accounts')}
                          </DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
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
      {siteCreate && (
        <AccountsMutateDrawer
          key={`site-create-${siteCreate.platform}-${siteCreate.siteUrl ?? ''}`}
          initialPlatform={siteCreate.platform}
          initialSiteUrl={siteCreate.siteUrl}
          onClose={() => setSiteCreate(null)}
        />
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
      {cnbDetails && (
        <AccountsDetailsDialog
          account={cnbDetails}
          cnb={cnbByAccountId.get(cnbDetails.id)}
          onEditCnb={(organization) => {
            const owner = scope.begin()
            void getAccount(organization.id, owner.signal)
              .then((account) => {
                if (owner.isCurrent()) {
                  setCnbDetails(null)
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
                  setCnbDetails(null)
                  setDeleteTargets([account])
                }
              })
              .catch((error: unknown) => {
                if (owner.isCurrent()) handleServerError(error)
              })
              .finally(() => owner.finish())
          }}
          onClose={() => setCnbDetails(null)}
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
      {metadataDialog && (
        <AccountsMetadataDialog
          mode={metadataDialog.mode}
          count={metadataDialog.targets.length}
          initialGroup={
            metadataDialog.targets.length === 1
              ? metadataDialog.targets[0].group_name
              : undefined
          }
          initialTags={
            metadataDialog.targets.length === 1
              ? metadataDialog.targets[0].tags
              : undefined
          }
          isPending={metadataUpdate.isPending}
          onClose={() => {
            if (!metadataUpdate.isPending) setMetadataDialog(null)
          }}
          onSubmit={(patch) =>
            metadataUpdate.mutate({ targets: metadataDialog.targets, patch })
          }
        />
      )}
      {batchEdit && (
        <AccountsBatchEditDialog
          targets={batchEdit.targets}
          initialField={batchEdit.initialField}
          failures={batchFailures}
          isPending={batchEditSubmit.isPending}
          onClose={() => {
            if (!batchEditSubmit.isPending) {
              setBatchEdit(null)
              setBatchFailures([])
            }
          }}
          onSubmit={(submission) => batchEditSubmit.mutate(submission)}
        />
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
