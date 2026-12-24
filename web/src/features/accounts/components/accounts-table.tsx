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

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  DataTableBulkActions,
  DataTablePage,
  DataTableRow,
  useDataTable,
  useDataTableViewMode,
} from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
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

import {
  clearAccountErrors,
  deleteAccounts,
  getAccount,
  getAccountCredentials,
  getAccountGroups,
  patchAccountMetadata,
  refreshAccountUsage,
  testAccount,
  updateAccountCredentials,
} from '../api'
import { getCNBOrganizations } from '../cnb-api'
import type { CNBOrganization } from '../cnb-types'
import { listCpaSources } from '../cpa-api'
import type { CpaCredential, CpaSource } from '../cpa-types'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import { useAccounts } from '../hooks/use-accounts'
import { identityKey, metadataIdentity } from '../lib/account-metadata'
import {
  CHECKIN_IMPORT_EVENT,
  SITE_ACCOUNT_CREATE_EVENT,
  SITE_ACCOUNT_EDIT_EVENT,
  openSiteAccountCreate,
  type SiteAccountCreateDetail,
  type SiteAccountEditDetail,
  type SiteAccountPlatform,
} from '../lib/site-account'
import type {
  Account,
  AccountCredentialIdentity,
  AccountMetadataPatch,
  AccountUsage,
  UnifiedAccountRow,
} from '../types'
import {
  canonicalPlatform,
  formatPlatformLabel,
  KNOWN_PLATFORM_FILTERS,
  platformIconKey,
} from './account-platform'
import { AccountUsageCell } from './account-usage-cell'
import { AccountsCard } from './accounts-card'
import { useAccountsColumns } from './accounts-columns'
import { AccountsDetailsDialog } from './accounts-details-dialog'
import { AccountsExportDialog } from './accounts-export-dialog'
import { AccountsImportDialog } from './accounts-import-dialog'
import { AccountsMetadataDialog } from './accounts-metadata-dialog'
import { AccountsMutateDrawer } from './accounts-mutate-drawer'
import { cpaErrorMessageKey } from './cpa-source-utils'
import { CpaSourcesDialog } from './cpa-sources-dialog'

const route = getRouteApi('/_authenticated/accounts/')
const emptyCpaSources: CpaSource[] = []
const ACCOUNTS_VIEW_MODE_STORAGE_KEY = 'accounts:view-mode'
// Filter-only columns stay hidden; they only bind toolbar faceted filters.
const hiddenFilterColumns: Record<string, boolean> = {
  group_name: false,
  pinned: false,
  visibility: false,
  sort: false,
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
  const [siteEdit, setSiteEdit] = useState<{
    platform: SiteAccountPlatform
    siteUrl?: string
    accountId?: number
    account?: Account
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
  const [viewMode, setViewMode] = useDataTableViewMode({
    storageKey: ACCOUNTS_VIEW_MODE_STORAGE_KEY,
    defaultMode: 'table',
  })
  // Card/table view applies to the desktop data table. Mobile keeps the
  // existing card list (shared `MobileCardList`) whose rows expose the
  // `role=group` contract used by the mobile flows.
  const isMobileViewport = useMediaQuery('(max-width: 640px)')
  const refreshRequest = useRef<ReturnType<typeof scope.begin> | null>(null)
  const siteEditAlive = useRef(true)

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

  // The check-in panel's "edit site account" link names one account and the
  // address it was bound to (or the site address when the id is unknown).
  useEffect(() => {
    const handleSiteEdit = async (event: Event) => {
      const detail = (event as CustomEvent<SiteAccountEditDetail>).detail
      if (!detail?.platform) return
      const siteUrl = detail.siteUrl?.trim() || undefined
      const accountId = detail.accountId
      if (!accountId || accountId <= 0) {
        openSiteAccountCreate({
          platform: detail.platform,
          siteUrl: detail.siteUrl,
        })
        return
      }
      setSiteEdit({ platform: detail.platform, siteUrl, accountId })
      try {
        const account = await getAccount(accountId)
        if (!siteEditAlive.current) return
        setSiteEdit({ platform: detail.platform, siteUrl, accountId, account })
      } catch (error) {
        if (!siteEditAlive.current) return
        handleServerError(error)
        setSiteEdit(null)
      }
    }
    siteEditAlive.current = true
    window.addEventListener(SITE_ACCOUNT_EDIT_EVENT, handleSiteEdit)
    return () => {
      siteEditAlive.current = false
      window.removeEventListener(SITE_ACCOUNT_EDIT_EVENT, handleSiteEdit)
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
    status: filters.status,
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
          status: params.status,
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
        account: { ...account, id: accountId },
        cnb:
          canonicalPlatform(local.platform || account.platform || '') === 'cnb'
            ? cnbByAccountId.get(accountId)
            : undefined,
      }
    })
  }, [cnbByAccountId, credentials?.items, sourceNameMap, t])

  const accounts = useMemo(
    () =>
      unifiedRows.flatMap((row) =>
        row.kind === 'native' ? [row.account] : []
      ),
    [unifiedRows]
  )
  const currentAccounts = useRef(accounts)
  currentAccounts.current = accounts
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

  const stoppedSources = useMemo(() => {
    const stopped = new Set<number>()
    for (const source of cpaSources) {
      if (!source.enabled || source.auth_failed_at > 0) stopped.add(source.id)
    }
    for (const entry of cpaErrors) {
      if (
        entry.code === 'CPA_AUTH_FAILED' ||
        entry.code === 'CPA_OUTCOME_UNKNOWN'
      ) {
        stopped.add(entry.source_id ?? 0)
      }
    }
    for (const id of runtimeStoppedSources.keys()) stopped.add(id)
    return stopped
  }, [cpaErrors, cpaSources, runtimeStoppedSources])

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
    return [...bySource.values()]
  }, [cpaErrors, runtimeStoppedSources, sourceNameMap])

  const totalCount = credentials?.total ?? 0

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
    stoppedSources,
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
    onCpaSourceStop: handleCpaSourceStop,
    onTogglePin: togglePin,
    onToggleHidden: toggleHidden,
    onEditGroup: openGroupEdit,
    onEditTags: openTagsEdit,
  })

  // Pagination correction only after the unified query settled.
  const { table } = useDataTable({
    data: unifiedRows,
    columns,
    ...state,
    pagination: { pageIndex, pageSize },
    ensurePageInRange:
      credentialsQuery.isSuccess && !credentialsQuery.isFetching
        ? state.ensurePageInRange
        : undefined,
    rowSelection,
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
  const visibleNativeIDs = accounts.map((account) => account.id)
  // Export scope: a CPA-only selection holds no local accounts, so local export
  // stays disabled instead of widening to page rows. Only an empty selection
  // falls back to the local accounts on the current page.
  const exportIDs =
    selectedRows.length > 0 ? selectedNativeIDs : visibleNativeIDs

  // Selection may only reference rows on the current page/data. Clear stale
  // identities so a metadata patch can never target a row the user cannot see
  // (including hidden rows after a visibility/group/source/pagination change).
  useEffect(() => {
    const visibleKeys = new Set(unifiedRows.map((row) => row.rowId))
    setRowSelection((previous) => {
      const next: RowSelectionState = {}
      let changed = false
      for (const [key, value] of Object.entries(previous)) {
        if (value && visibleKeys.has(key)) next[key] = true
        if (!visibleKeys.has(key) && value) changed = true
      }
      return changed ? next : previous
    })
  }, [unifiedRows])

  const closeCredentials = () => {
    if (credentialUpdate.isPending) return
    setCredentialTargets(null)
    setCredentialJSON('')
    setClearFields('')
    setCredentialError('')
  }

  const handleRefreshAll = () => {
    const nativeAccounts = unifiedRows.flatMap((row) =>
      row.kind === 'native' ? [row.account] : []
    )
    if (nativeAccounts.length > 0) {
      refresh.mutate(nativeAccounts.map((account) => account.id))
    } else {
      void credentialsQuery.refetch()
    }
  }

  const isLoading = credentialsQuery.isLoading
  const isFetching = credentialsQuery.isFetching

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
              <RefreshCw className='size-4' aria-hidden='true' />
              {t('Refresh usage')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              onClick={() => setCpaDialog({ open: true })}
            >
              <Server className='size-4' aria-hidden='true' />
              {cpaSources.length > 0
                ? t('CPA sources ({{count}})', { count: cpaSources.length })
                : t('CPA sources')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              onClick={() => setImportOpen(true)}
            >
              <Upload className='size-4' aria-hidden='true' />
              {t('Import accounts')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              disabled={exportIDs.length === 0}
              onClick={() => setExportTargets(exportIDs)}
            >
              <Download className='size-4' aria-hidden='true' />
              {t('Export accounts')}
            </Button>
            <Button size='sm' onClick={() => setEditor('create')}>
              <Plus className='size-4' aria-hidden='true' />
              {t('Create account')}
            </Button>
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
                  cardGridClassName='flex flex-wrap gap-3 sm:gap-4 [&>*]:min-w-0 [&>*]:grow [&>*]:basis-full md:[&>*]:basis-[calc((100%_-_1rem)/2)] lg:[&>*]:basis-[calc((100%_-_2rem)/3)]'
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
                    onReset: () => {
                      setRowSelection({})
                    },
                    additionalSearch: (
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
                          className='bg-background w-full sm:w-[160px]'
                        >
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          {sortFilterOptions.map((option) => (
                            <SelectItem key={option.value} value={option.value}>
                              {option.label}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    ),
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
                      {
                        columnId: 'group_name',
                        title: t('Group'),
                        singleSelect: true,
                        options: groupFilterOptions,
                      },
                      {
                        columnId: 'pinned',
                        title: t('Pinned'),
                        singleSelect: true,
                        options: pinnedFilterOptions,
                      },
                      {
                        columnId: 'visibility',
                        title: t('Visibility'),
                        singleSelect: true,
                        options: visibilityFilterOptions,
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
                        disabled={
                          metadataUpdate.isPending || selectedRows.length === 0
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
                      </Button>
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={
                          metadataUpdate.isPending || selectedRows.length === 0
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
                      </Button>
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={
                          metadataUpdate.isPending || selectedRows.length === 0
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
                      </Button>
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={
                          metadataUpdate.isPending || selectedRows.length === 0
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
                      </Button>
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={
                          metadataUpdate.isPending || selectedRows.length === 0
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
                      </Button>
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={
                          metadataUpdate.isPending || selectedRows.length === 0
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
                      </Button>
                      {selectedNativeIDs.length > 0 && (
                        <>
                          <Button
                            size='sm'
                            variant='outline'
                            disabled={refresh.isPending}
                            onClick={() => refresh.mutate(selectedNativeIDs)}
                          >
                            <RefreshCw className='size-4' aria-hidden='true' />
                            {t('Refresh usage')}
                          </Button>
                          <Button
                            size='sm'
                            variant='outline'
                            disabled={clearError.isPending}
                            onClick={() => clearError.mutate(selectedNativeIDs)}
                          >
                            <ListChecks className='size-4' aria-hidden='true' />
                            {t('Clear errors')}
                          </Button>
                          <Button
                            size='sm'
                            variant='outline'
                            onClick={() => {
                              setCredentialError('')
                              setCredentialJSON('')
                              setClearFields('')
                              setCredentialTargets(selectedNativeIDs)
                            }}
                          >
                            <KeyRound className='size-4' aria-hidden='true' />
                            {t('Update credentials')}
                          </Button>
                          <Button
                            size='sm'
                            variant='destructive'
                            onClick={() => setDeleteTargets(selected)}
                          >
                            <Trash2 className='size-4' aria-hidden='true' />
                            {t('Delete selected accounts')}
                          </Button>
                        </>
                      )}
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
      {siteEdit && (
        <AccountsMutateDrawer
          key={`site-edit-${siteEdit.accountId ?? siteEdit.siteUrl ?? ''}-${siteEdit.account?.id ?? ''}`}
          initialPlatform={siteEdit.platform}
          initialSiteUrl={siteEdit.siteUrl}
          account={siteEdit.account}
          onClose={() => setSiteEdit(null)}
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
