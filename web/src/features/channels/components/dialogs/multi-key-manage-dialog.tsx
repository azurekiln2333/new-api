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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  CloudDownload,
  Layers,
  Loader2,
  Plus,
  Power,
  PowerOff,
  RefreshCw,
  Trash2,
} from 'lucide-react'
import { useCallback, useState, useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { ScrollArea } from '@/components/ui/scroll-area'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { toIntlLocale } from '@/i18n/languages'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { formatQuotaWithCurrency } from '@/lib/currency'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import {
  getServerErrorMessage,
  getServerMessage,
  requireServerSuccess,
  translateServerText,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'
import { useKeyManagerPreferencesStore } from '@/stores/key-manager-preferences-store'

import {
  getChannel,
  getAllModels,
  getKeyConcurrencyGroups,
  getMultiKeyStatus,
  manageMultiKeys,
  setMultiKeyConfiguration,
  enableMultiKey,
  disableMultiKey,
  deleteMultiKey,
  setMultiKeyModels,
  enableAllMultiKeys,
  disableAllMultiKeys,
  deleteDisabledMultiKeys,
  deduplicateMultiKeys,
  resetMultiKeyQuota,
  setMultiKeyRouting,
  setMultiKeyModelMapping,
  syncMultiKeyModels,
  setMultiKeyUser,
  setMultiKeyQuota,
  updateChannel,
} from '../../api'
import {
  CHANNEL_TYPE_TASK_PLUGIN,
  MULTI_KEY_FILTER_OPTIONS,
} from '../../constants'
import {
  canAppendStaticAllocation,
  channelsQueryKeys,
  formatTimestamp,
  getMultiKeyStatusConfig,
  getMultiKeyConfirmMessage,
  isDestructiveAction,
  parseModelsList,
} from '../../lib'
import { formatChannelBalanceSummary } from '../../lib/channel-balance'
import { invalidateChannelRoutingQueries } from '../../lib/channel-route-invalidation'
import { parseChannelOtherSettings } from '../../lib/channel-utils'
import {
  keyConfigurationErrorFieldFrom,
  type KeyConfigurationField,
} from '../../lib/key-configuration'
import {
  extractMappingSourceModels,
  getEffectiveKeyModelMapping,
} from '../../lib/model-mapping-validation'
import { isQuotaConflict, newQuotaOperationId } from '../../lib/quota-operation'
import type {
  KeyConcurrencyGroup,
  KeyStatus,
  MultiKeyConfirmAction,
  MultiKeyDedupResult,
  MultiKeyModelSelection,
  MultiKeyModelSyncResult,
} from '../../types'
import { ChannelBalanceDetails } from '../channel-balance-details'
import { useChannels } from '../channels-provider'
import type { ModelMappingDraftRequest } from '../model-mapping-editor'
import { KeyRoutingPolicyEditor } from './key-routing-policy-editor'
import {
  MultiKeyAppendFields,
  type KeyAppendDraft,
} from './multi-key-append-fields'
import {
  MultiKeyBatchEditor,
  type BatchKeyEdit,
} from './multi-key-batch-editor'
import {
  MultiKeyConcurrencyGroups,
  type ConcurrencyGroupChange,
} from './multi-key-concurrency-groups'
import { MultiKeyDedupDialog } from './multi-key-dedup-dialog'
import {
  MultiKeyKeyEditor,
  type KeyConfigurationChange,
} from './multi-key-key-editor'
import { MultiKeyModelMappingEditor } from './multi-key-model-mapping-editor'
import { MultiKeyModelsEditor } from './multi-key-models-editor'
import { MultiKeyQuotaEditor } from './multi-key-quota-editor'
import { StatisticsCard } from './multi-key-statistics-card'
import { MultiKeySyncDialog } from './multi-key-sync-dialog'
import { MultiKeyTableRowActions } from './multi-key-table-row-actions'

// The table scrolls inside its own region, so the header sticks to that region
// and the actions column stays reachable without scrolling horizontally.
const stickyHeadClassName = 'sticky top-0 z-10 bg-popover'
const stickyActionsHeadClassName = `${stickyHeadClassName} right-0 z-20 text-right`
const stickyActionsCellClassName =
  'sticky right-0 z-10 w-auto max-w-none overflow-visible bg-popover text-right shadow-[-8px_0_10px_-10px_hsl(var(--foreground))]'
const keyPageSizeOptions = [10, 20, 30, 40, 50, 100]

type MultiKeyManageDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function MultiKeyManageDialog({
  open,
  onOpenChange,
}: MultiKeyManageDialogProps) {
  const { t, i18n } = useTranslation()
  const {
    currentRow,
    setCurrentRow,
    refreshChannelConcurrency: {
      refresh: refreshConcurrency,
      isRefreshing: isRefreshingConcurrency,
      canOperate: canRefreshConcurrency,
      registerProjection,
    },
  } = useChannels()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  // A plugin channel queries the balance of each key.
  const keyBalances =
    currentRow?.type === CHANNEL_TYPE_TASK_PLUGIN
      ? currentRow.balance_detail?.keys
      : undefined
  const queryClient = useQueryClient()
  const singleKey = currentRow?.channel_info?.is_multi_key !== true
  const currentUser = useAuthStore((s) => s.auth.user)
  const sessionId = useAuthStore((s) => s.auth.session?.sid)
  const canOperate = hasPermission(
    currentUser,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.OPERATE
  )
  const canEditSensitive =
    canOperate &&
    hasPermission(
      currentUser,
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
    )
  const canAppend =
    !!currentRow &&
    canEditSensitive &&
    canAppendStaticAllocation(currentRow) &&
    hasPermission(
      currentUser,
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.WRITE
    )

  // Data state
  const [isLoading, setIsLoading] = useState(false)
  const [keys, setKeys] = useState<KeyStatus[]>([])
  const [revision, setRevision] = useState<number | undefined>()
  const [quotaSupported, setQuotaSupported] = useState(false)
  const [statusError, setStatusError] = useState<string | null>(null)
  const [currentPage, setCurrentPage] = useState(1)
  const [pageSize, setPageSize] = useState(10)
  const [total, setTotal] = useState(0)
  const [totalPages, setTotalPages] = useState(0)
  const [enabledCount, setEnabledCount] = useState(0)
  const [manualDisabledCount, setManualDisabledCount] = useState(0)
  const [autoDisabledCount, setAutoDisabledCount] = useState(0)

  // UI state
  const statusFilter = useKeyManagerPreferencesStore((s) => s.statusFilter)
  const [groupFilter, setGroupFilter] = useState('')
  const setStatusFilter = useKeyManagerPreferencesStore(
    (s) => s.setStatusFilter
  )
  const [confirmAction, setConfirmAction] =
    useState<MultiKeyConfirmAction | null>(null)
  const [isPerformingAction, setIsPerformingAction] = useState(false)
  const actionWrite = useRef(false)
  const [pendingPowerKey, setPendingPowerKey] = useState<
    string | number | null
  >(null)
  // A confirmed action reloads the table, which can remove the button that
  // asked for it. Focus then comes back into this dialog rather than to
  // whatever opened the dialog, so the next Escape closes only this dialog.
  const confirmOpenerRef = useRef<HTMLElement | null>(null)
  const bodyRef = useRef<HTMLDivElement>(null)
  const statusRequest = useRef(0)
  const statusController = useRef<AbortController | null>(null)
  const editorSession = useRef(0)

  const openConfirm = (action: MultiKeyConfirmAction) => {
    const opener = document.activeElement
    confirmOpenerRef.current = opener instanceof HTMLElement ? opener : null
    setConfirmAction({ ...action, expectedRevision: revision })
  }

  const getConfirmFinalFocus = () => {
    const opener = confirmOpenerRef.current
    return opener && bodyRef.current?.contains(opener)
      ? opener
      : bodyRef.current
  }

  // Per-key model scope, user binding and budget editors
  const [modelsEditor, setModelsEditor] = useState<{
    keyStatus: KeyStatus
    models: string[]
    mappingModelAdditions?: { revision: number; models: string[] }
  } | null>(null)
  const [mappingEditor, setMappingEditor] = useState<{
    channelId: number
    keyStatus: KeyStatus
    draftRequest?: ModelMappingDraftRequest
    models?: string[]
  } | null>(null)
  const [showModelMapping, setShowModelMapping] = useState(false)
  const mappingOpenerRef = useRef<HTMLElement | null>(null)
  const mappingPaneRef = useRef<HTMLDivElement>(null)
  const keyEditorMappingPaneRef = useRef<HTMLDivElement>(null)
  const modelsPaneRef = useRef<HTMLDivElement>(null)
  const keyEditorPaneRef = useRef<HTMLDivElement>(null)
  const [discoveredModels, setDiscoveredModels] = useState<string[]>([])
  const [keyEditor, setKeyEditor] = useState<{
    channelId: number
    keyStatus: KeyStatus
    models?: string[]
    mappingModelAdditions?: { revision: number; models: string[] }
  } | null>(null)
  const [isSavingConfiguration, setIsSavingConfiguration] = useState(false)
  const [batchEditorOpen, setBatchEditorOpen] = useState(false)
  const [batchEditorKeys, setBatchEditorKeys] = useState<KeyStatus[]>([])
  const [isLoadingBatchEditor, setIsLoadingBatchEditor] = useState(false)
  const configurationWrite = useRef(false)
  // A group sample is accepted only for the revision it was read with: a
  // slower response can never describe a newer Key table; the previous copy
  // stays visible and is marked stale instead.
  const [savedGroups, setSavedGroups] = useState<KeyConcurrencyGroup[]>([])
  const [groupsStale, setGroupsStale] = useState(false)
  const [concurrencyGroupsOpen, setConcurrencyGroupsOpen] = useState(false)
  // The picker needs every live allocation, not just the current page, so the
  // manager list is read separately and cached per revision.
  const [groupPickerKeys, setGroupPickerKeys] = useState<KeyStatus[]>([])
  const [groupPickerLoading, setGroupPickerLoading] = useState(false)
  const [groupPickerError, setGroupPickerError] = useState<string | null>(null)
  const [isSavingConcurrencyGroup, setIsSavingConcurrencyGroup] =
    useState(false)
  const groupsReceivedAt = useRef<number | undefined>(undefined)
  // A ref mirrors the open state so a key-status response that resolves after
  // the manager opened still refreshes the group list instead of a stale closure.
  const concurrencyGroupsOpenRef = useRef(false)
  const pickerKeysReceivedAt = useRef<number | undefined>(undefined)
  const groupsRequest = useRef(0)
  const concurrencyGroupWrite = useRef(false)
  const [configurationErrorField, setConfigurationErrorField] =
    useState<KeyConfigurationField | null>(null)
  const [routingEditor, setRoutingEditor] = useState<{
    channelId: number
    keyStatus: KeyStatus
  } | null>(null)
  const [isSavingRouting, setIsSavingRouting] = useState(false)
  const routingWrite = useRef(false)
  const [isSavingMapping, setIsSavingMapping] = useState(false)
  const mappingRequest = useRef(0)
  const [userEditor, setUserEditor] = useState<{
    keyStatus: KeyStatus
    userId: string
  } | null>(null)
  const [unbindTarget, setUnbindTarget] = useState<KeyStatus | null>(null)
  const [isSavingAssignment, setIsSavingAssignment] = useState(false)

  // Per-key budget: editing a limit and resetting the used amount are
  // deliberately separate operations with different confirmation copy.
  const [quotaEditor, setQuotaEditor] = useState<KeyStatus | null>(null)
  const [isSavingQuota, setIsSavingQuota] = useState(false)
  const [resetQuotaTarget, setResetQuotaTarget] = useState<KeyStatus | null>(
    null
  )
  const [isResettingQuota, setIsResettingQuota] = useState(false)
  const [quotaResetOperationId, setQuotaResetOperationId] = useState('')

  // Explicit dedup: preview first, commit only on confirmation.
  const [dedupOpen, setDedupOpen] = useState(false)
  const [dedupPreview, setDedupPreview] = useState<MultiKeyDedupResult | null>(
    null
  )
  const [isDedupFetching, setIsDedupFetching] = useState(false)
  const [isDedupApplying, setIsDedupApplying] = useState(false)
  const [dedupError, setDedupError] = useState<string | null>(null)

  // Upstream model sync preview
  const [syncOpen, setSyncOpen] = useState(false)
  const [isSyncing, setIsSyncing] = useState(false)
  const [isApplyingSync, setIsApplyingSync] = useState(false)
  const [syncPreview, setSyncPreview] =
    useState<MultiKeyModelSyncResult | null>(null)
  const [syncError, setSyncError] = useState<string | null>(null)

  const channelModels = parseModelsList(currentRow?.models ?? '')
  const modelCatalogQuery = useQuery({
    queryKey: [
      'channel-model-catalog',
      currentUser?.id,
      currentUser?.role,
      canEditSensitive,
    ],
    queryFn: async () => {
      const response = requireServerSuccess(await getAllModels())
      return (response.data ?? []).map((model) => model.id).filter(Boolean)
    },
    enabled: open && canEditSensitive && mappingEditor !== null,
    staleTime: 5 * 60 * 1000,
    meta: { errorToast: false },
  })
  const [appendOpen, setAppendOpen] = useState(false)
  const [appendKey, setAppendKey] = useState('')
  const [appendName, setAppendName] = useState('')
  const [appendRemark, setAppendRemark] = useState('')
  const [batchAppend, setBatchAppend] = useState(false)
  const appendDraftId = useRef(0)
  const [appendDrafts, setAppendDrafts] = useState<KeyAppendDraft[]>([])
  const appendWrite = useRef(false)
  const [isAppending, setIsAppending] = useState(false)
  const appendMetadataValid = (value: string) =>
    [...value].length <= 255 && !value.includes('\0')
  const ledgerEnabled = quotaSupported
  const canSubmitAppend =
    canAppend &&
    (singleKey || revision != null) &&
    (!(batchAppend || appendName !== '' || appendRemark !== '') ||
      (Number.isSafeInteger(revision) && (revision ?? 0) > 0)) &&
    (batchAppend
      ? appendDrafts.length > 0 &&
        appendDrafts.every(
          (draft) =>
            draft.key.trim() &&
            appendMetadataValid(draft.name) &&
            appendMetadataValid(draft.remark)
        )
      : !!appendKey.trim() &&
        appendMetadataValid(appendName) &&
        appendMetadataValid(appendRemark)) &&
    !isAppending
  const mutationInProgress =
    isLoadingBatchEditor ||
    isPerformingAction ||
    isSavingMapping ||
    isSavingConfiguration ||
    isSavingConcurrencyGroup ||
    isSavingRouting ||
    isSavingAssignment ||
    isSavingQuota ||
    isResettingQuota ||
    isApplyingSync ||
    isDedupApplying ||
    isAppending
  const parsedUserId = Number(userEditor?.userId ?? '')
  const userIdValid =
    /^\d+$/.test(userEditor?.userId ?? '') &&
    Number.isSafeInteger(parsedUserId) &&
    parsedUserId > 0

  useEffect(() => {
    if (showModelMapping) {
      ;(keyEditorMappingPaneRef.current ?? mappingPaneRef.current)?.focus()
      return
    }
    const opener = mappingOpenerRef.current
    mappingOpenerRef.current = null
    if (opener?.isConnected) opener.focus()
    else if (opener) modelsPaneRef.current?.focus()
  }, [showModelMapping])

  // Reset and load data when dialog opens
  useEffect(() => {
    setBatchEditorOpen(false)
    setBatchEditorKeys([])
    setIsLoadingBatchEditor(false)
    setAppendKey('')
    setAppendName('')
    setAppendRemark('')
    setBatchAppend(false)
    setAppendDrafts([])
    setIsAppending(false)
    appendWrite.current = false
    setIsPerformingAction(false)
    actionWrite.current = false
    setPendingPowerKey(null)
    setMappingEditor(null)
    setShowModelMapping(false)
    setKeyEditor(null)
    setIsSavingConfiguration(false)
    configurationWrite.current = false
    setConfigurationErrorField(null)
    concurrencyGroupsOpenRef.current = false
    setConcurrencyGroupsOpen(false)
    setIsSavingConcurrencyGroup(false)
    concurrencyGroupWrite.current = false
    setRoutingEditor(null)
    setIsSavingRouting(false)
    routingWrite.current = false
    setDiscoveredModels([])
    setIsSavingMapping(false)
    setUserEditor(null)
    setQuotaEditor(null)
    setIsSavingAssignment(false)
    setIsSavingQuota(false)
    setIsSyncing(false)
    setIsApplyingSync(false)
    setSyncPreview(null)
    setSyncError(null)
    if (open && currentRow) {
      setKeys([])
      setTotal(0)
      setTotalPages(0)
      setEnabledCount(0)
      setManualDisabledCount(0)
      setAutoDisabledCount(0)
      setRevision(undefined)
      setQuotaSupported(false)
      setModelsEditor(null)
      setResetQuotaTarget(null)
      setConfirmAction(null)
      setUnbindTarget(null)
      setDedupOpen(false)
      setSyncOpen(false)
      setAppendOpen(false)
      setCurrentPage(1)
      setGroupFilter('')
      setKeyEditor(null)
      setIsSavingConfiguration(false)
      configurationWrite.current = false
      setSavedGroups([])
      setGroupsStale(false)
      setGroupPickerKeys([])
      setGroupPickerLoading(false)
      setGroupPickerError(null)
      groupsReceivedAt.current = undefined
      pickerKeysReceivedAt.current = undefined
      concurrencyGroupsOpenRef.current = false
      void loadKeyStatus(1, pageSize, singleKey ? null : statusFilter, {
        groupFilter: '',
      })
    } else {
      setIsLoading(false)
    }
    return () => {
      statusRequest.current += 1
      statusController.current?.abort()
      statusController.current = null
      editorSession.current += 1
      mappingRequest.current += 1
      groupsRequest.current += 1
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    open,
    currentRow?.id,
    singleKey,
    currentUser?.id,
    currentUser?.role,
    sessionId,
    canEditSensitive,
  ])

  // Groups travel with the Key table revision: a response is accepted only when
  // its own revision matches the table the operator is looking at. A slower or
  // failed read keeps the last saved copy and marks it stale.
  const loadConcurrencyGroups = useCallback(
    async (
      channelId: number,
      tableRevision: number | undefined,
      stillCurrent: () => boolean
    ) => {
      const requestId = ++groupsRequest.current
      try {
        const data = await getKeyConcurrencyGroups(channelId)
        if (
          requestId !== groupsRequest.current ||
          !stillCurrent() ||
          tableRevision == null
        ) {
          return
        }
        if (data.revision !== tableRevision) {
          groupsReceivedAt.current = undefined
          setGroupsStale(true)
          return
        }
        groupsReceivedAt.current = tableRevision
        setSavedGroups(data.concurrency_groups ?? [])
        setGroupsStale(false)
      } catch {
        if (requestId === groupsRequest.current && stillCurrent()) {
          groupsReceivedAt.current = undefined
          setGroupsStale(true)
        }
      }
    },
    []
  )

  // A group sample is shared by the Key list badge, the Key editor selector and
  // the manager. It is read once per revision, and only when a caller needs it,
  // so a channel that uses no groups never pays for a second request.
  // groupsRequest is bumped whenever this dialog closes, so a late response for
  // a previous channel cannot land in the new one.
  const ensureConcurrencyGroups = useCallback(
    (channelId: number, tableRevision: number | undefined) => {
      if (tableRevision == null || groupsReceivedAt.current === tableRevision) {
        return
      }
      groupsReceivedAt.current = tableRevision
      void loadConcurrencyGroups(channelId, tableRevision, () => true)
    },
    [loadConcurrencyGroups]
  )

  const readKeyPages = useCallback(
    async (
      channelId: number,
      tableRevision: number,
      session: number,
      status?: number,
      filter?: string
    ) => {
      const collected: KeyStatus[] = []
      let pageCount = 1
      for (let page = 1; page <= pageCount; page++) {
        const { data } = requireServerSuccess(
          await getMultiKeyStatus(
            channelId,
            page,
            100,
            status,
            undefined,
            filter
          )
        )
        if (
          session !== editorSession.current ||
          !data ||
          data.revision !== tableRevision ||
          data.page !== page
        ) {
          throw new Error(
            t('Channel key configuration changed, reload and retry')
          )
        }
        const rows = data.keys ?? []
        if (
          !Number.isSafeInteger(data.total_pages) ||
          data.total_pages < 1 ||
          !Number.isSafeInteger(data.total) ||
          data.total < 0 ||
          data.total_pages > Math.max(1, data.total) ||
          (page > 1 && data.total_pages !== pageCount) ||
          (!rows.length && data.total_pages > 1)
        ) {
          throw new Error(t('Failed to load key status'))
        }
        pageCount = data.total_pages
        collected.push(...rows)
      }
      return collected
    },
    [t]
  )

  // The manager picker lists every Key of the channel, not just the visible
  // page, so it pages through get_key_status once per revision while the
  // manager is open.
  const loadConcurrencyGroupPickerKeys = useCallback(
    async (channelId: number, tableRevision: number | undefined) => {
      if (
        tableRevision == null ||
        pickerKeysReceivedAt.current === tableRevision
      ) {
        return
      }
      const session = editorSession.current
      const isCurrent = () =>
        session === editorSession.current &&
        pickerKeysReceivedAt.current === tableRevision
      pickerKeysReceivedAt.current = tableRevision
      setGroupPickerLoading(true)
      setGroupPickerError(null)
      try {
        const collected = await readKeyPages(channelId, tableRevision, session)
        if (isCurrent()) {
          setGroupPickerKeys(collected)
        }
      } catch (error: unknown) {
        if (isCurrent()) {
          pickerKeysReceivedAt.current = undefined
          setGroupPickerLoading(false)
          setGroupPickerError(
            getServerErrorMessage(error, t('Failed to load key status'))
          )
        }
      } finally {
        if (isCurrent()) setGroupPickerLoading(false)
      }
    },
    [t, readKeyPages]
  )

  // A single toolbar control serves both audiences. A viewer who may run the
  // site-wide concurrency reconciliation gets it on click, and its registered
  // projections re-read this dialog's Key status list. Everyone else, including
  // a channel operator whose role the concurrency action does not accept, keeps
  // the same control and reloads the Key list they can already read.
  const refreshToolbar = () => {
    if (canRefreshConcurrency) {
      void refreshConcurrency()
      return
    }
    void loadKeyStatus(currentPage, pageSize, singleKey ? null : statusFilter)
  }
  const isRefreshingToolbar = canRefreshConcurrency
    ? isRefreshingConcurrency
    : isLoading
  const toolbarRefreshDisabled =
    isLoading ||
    (canRefreshConcurrency && isRefreshingConcurrency) ||
    mutationInProgress

  const openConcurrencyGroups = useCallback(
    (channelId: number, tableRevision: number | undefined) => {
      concurrencyGroupsOpenRef.current = true
      setConcurrencyGroupsOpen(true)
      ensureConcurrencyGroups(channelId, tableRevision)
      void loadConcurrencyGroupPickerKeys(channelId, tableRevision)
    },
    [ensureConcurrencyGroups, loadConcurrencyGroupPickerKeys]
  )

  const closeConcurrencyGroups = useCallback(() => {
    concurrencyGroupsOpenRef.current = false
    setConcurrencyGroupsOpen(false)
  }, [])

  const loadKeyStatus = useCallback(
    async (
      page: number = currentPage,
      size: number = pageSize,
      status: number | null = singleKey ? null : statusFilter,
      options?: {
        signal?: AbortSignal
        propagate?: boolean
        groupFilter?: string
      }
    ) => {
      if (!currentRow) {
        setIsLoading(false)
        return
      }
      const externalSignal = options?.signal
      const propagate = options?.propagate ?? false
      externalSignal?.throwIfAborted()

      statusController.current?.abort()
      const requestController = new AbortController()
      statusController.current = requestController
      const abortFromRefresh = () =>
        requestController.abort(externalSignal?.reason)
      externalSignal?.addEventListener('abort', abortFromRefresh, {
        once: true,
      })
      if (externalSignal?.aborted) abortFromRefresh()

      const requestId = ++statusRequest.current
      const editorGeneration = editorSession.current
      const channelId = currentRow.id
      const actorId = currentUser?.id
      const actorRole = currentUser?.role
      const requestIsCurrent = () => {
        const auth = useAuthStore.getState().auth
        return (
          requestId === statusRequest.current &&
          editorGeneration === editorSession.current &&
          currentRow?.id === channelId &&
          auth.user?.id === actorId &&
          auth.user?.role === actorRole &&
          auth.session?.sid === sessionId
        )
      }
      setIsLoading(true)
      setStatusError(null)
      try {
        const response = requireServerSuccess(
          await getMultiKeyStatus(
            channelId,
            page,
            size,
            status === null ? undefined : status,
            requestController.signal,
            (options?.groupFilter ?? groupFilter) || undefined
          )
        )

        requestController.signal.throwIfAborted()
        if (!requestIsCurrent()) {
          if (propagate) throw new DOMException('Aborted', 'AbortError')
          return
        }
        if (response.data) {
          const rows = response.data.keys ?? []
          if (concurrencyGroupsOpenRef.current) {
            void loadConcurrencyGroupPickerKeys(
              channelId,
              response.data.revision
            )
          }
          setRevision(response.data.revision)
          setQuotaSupported(
            response.data.quota_supported ??
              rows.some((key) => key.quota?.ledger_enabled === true)
          )
          setKeys(rows)
          setTotal(response.data.total || 0)
          setCurrentPage(response.data.page || 1)
          setPageSize(response.data.page_size || 10)
          setTotalPages(response.data.total_pages || 0)
          setEnabledCount(response.data.enabled_count || 0)
          setManualDisabledCount(response.data.manual_disabled_count || 0)
          setAutoDisabledCount(response.data.auto_disabled_count || 0)
          // The manager always needs the authoritative group list: a channel with
          // zero members still owns named groups, and a newly created group has no
          // members yet. Loading only when a row carries a membership left the
          // manager stale after create and after deleting the last group.
          if (
            concurrencyGroupsOpenRef.current ||
            groupFilter ||
            rows.some((key) => key.concurrency_group_id)
          ) {
            ensureConcurrencyGroups(channelId, response.data.revision)
          }
        } else {
          throw new Error(t('Failed to load key status'))
        }
      } catch (error: unknown) {
        if (!requestController.signal.aborted && requestIsCurrent()) {
          setStatusError(
            getServerErrorMessage(error, t('Failed to load key status'))
          )
        }
        if (!requestController.signal.aborted && propagate) throw error
      } finally {
        externalSignal?.removeEventListener('abort', abortFromRefresh)
        if (statusController.current === requestController) {
          statusController.current = null
        }
        if (!requestController.signal.aborted && requestIsCurrent()) {
          setIsLoading(false)
        }
      }
    },
    [
      currentRow,
      currentPage,
      pageSize,
      singleKey,
      statusFilter,
      groupFilter,
      currentUser?.id,
      currentUser?.role,
      sessionId,
      t,
      ensureConcurrencyGroups,
      loadConcurrencyGroupPickerKeys,
    ]
  )
  useEffect(() => {
    if (!open || !currentRow) return
    return registerProjection((signal) =>
      loadKeyStatus(currentPage, pageSize, singleKey ? null : statusFilter, {
        signal,
        propagate: true,
      })
    )
  }, [
    open,
    currentRow,
    registerProjection,
    loadKeyStatus,
    currentPage,
    pageSize,
    singleKey,
    statusFilter,
  ])

  const reloadAfterConflict = async () => {
    setKeyEditor(null)
    setRoutingEditor(null)
    setMappingEditor(null)
    setShowModelMapping(false)
    setModelsEditor(null)
    setUserEditor(null)
    setQuotaEditor(null)
    setResetQuotaTarget(null)
    concurrencyGroupsOpenRef.current = false
    setConcurrencyGroupsOpen(false)
    await loadKeyStatus()
    toast.error(t('Channel key configuration changed, reload and retry'))
  }

  // Every group write runs inside the server's Key-entry CAS transaction. A
  // stale revision reloads the authoritative list and closes the manager so
  // the operator never edits a group ID that no longer exists.
  const saveGroupChange = async (
    change: ConcurrencyGroupChange
  ): Promise<boolean> => {
    if (
      !open ||
      !currentRow ||
      !canEditSensitive ||
      revision == null ||
      concurrencyGroupWrite.current ||
      isLoading ||
      statusError
    ) {
      return false
    }
    const session = editorSession.current
    concurrencyGroupWrite.current = true
    setIsSavingConcurrencyGroup(true)
    try {
      const response = await manageMultiKeys({
        channel_id: currentRow.id,
        action: change.action,
        expected_revision: revision,
        ...(change.group_id !== undefined ? { group_id: change.group_id } : {}),
        ...(change.name !== undefined ? { name: change.name } : {}),
        ...(change.max_concurrent_requests !== undefined
          ? { max_concurrent_requests: change.max_concurrent_requests }
          : {}),
        ...(change.confirm_assigned ? { confirm_assigned: true } : {}),
        ...(change.key_entry_ids !== undefined
          ? { key_entry_ids: change.key_entry_ids }
          : {}),
        ...(change.append_keys !== undefined
          ? { append_keys: change.append_keys }
          : {}),
        ...(change.concurrency_groups !== undefined
          ? { concurrency_groups: change.concurrency_groups }
          : {}),
      })
      if (session !== editorSession.current) return false
      if (isQuotaConflict(response)) {
        closeConcurrencyGroups()
        await reloadAfterConflict()
        return false
      }
      if (!response.success) {
        handleServerError(response, t('Operation failed'))
        return false
      }
      toast.success(getServerMessage(response) || t('Operation successful'))
      // A group write always changes the group document, including a create with
      // no members and the delete of the last group. Drop the cached revision so
      // the list is re-read instead of being considered current. The Key reload
      // then carries both the new group list and the new Key membership, so the
      // manager opens on authoritative member_key_ids without an extra round trip.
      groupsReceivedAt.current = undefined
      pickerKeysReceivedAt.current = undefined
      if (
        change.action === 'delete_concurrency_group' &&
        change.group_id === groupFilter
      ) {
        setGroupFilter('')
        await loadKeyStatus(1, pageSize, statusFilter, { groupFilter: '' })
      } else await loadKeyStatus()
      return true
    } catch (error: unknown) {
      if (session !== editorSession.current) return false
      if (isQuotaConflict(error)) {
        closeConcurrencyGroups()
        await reloadAfterConflict()
      } else {
        handleServerError(error, t('Operation failed'))
      }
      return false
    } finally {
      if (session === editorSession.current) {
        concurrencyGroupWrite.current = false
        setIsSavingConcurrencyGroup(false)
      }
    }
  }

  // A group write also changes which Keys are members, so the full Key list the
  // picker shows is re-read with the Key table instead of being trusted.
  const handleStatusFilterChange = (value: string) => {
    if (!MULTI_KEY_FILTER_OPTIONS.some((option) => option.value === value)) {
      return
    }
    const newFilter = value === 'all' ? null : Number.parseInt(value)
    setStatusFilter(newFilter)
    setCurrentPage(1)
    loadKeyStatus(1, pageSize, newFilter)
  }

  const handlePageChange = (newPage: number) => {
    setCurrentPage(newPage)
    loadKeyStatus(newPage, pageSize)
  }

  const handleGroupFilterChange = (value: string | null) => {
    if (
      value === null ||
      (value !== 'all' &&
        value !== 'none' &&
        !savedGroups.some((group) => group.id === value))
    ) {
      return
    }
    const nextFilter = value === 'all' ? '' : value
    setGroupFilter(nextFilter)
    setCurrentPage(1)
    void loadKeyStatus(1, pageSize, singleKey ? null : statusFilter, {
      groupFilter: nextFilter,
    })
  }

  const handlePageSizeChange = (value: string | null) => {
    const size = Number(value)
    if (!keyPageSizeOptions.includes(size)) return
    setPageSize(size)
    setCurrentPage(1)
    void loadKeyStatus(1, size)
  }

  const performAction = async (
    action: MultiKeyConfirmAction | null = confirmAction
  ) => {
    if (
      !action ||
      !currentRow ||
      !canOperate ||
      mutationInProgress ||
      actionWrite.current
    ) {
      return
    }
    if (
      !canEditSensitive &&
      (action.type === 'delete' || action.type === 'delete-disabled')
    ) {
      setConfirmAction(null)
      return
    }

    const session = editorSession.current
    actionWrite.current = true
    setIsPerformingAction(true)
    if (action.type === 'enable' || action.type === 'disable') {
      setPendingPowerKey(action.keyEntryId ?? action.keyIndex ?? null)
    }
    try {
      const { type, keyIndex, keyEntryId, expectedRev, expectedRevision } =
        action
      let response

      // Execute the appropriate action
      if (type === 'enable' && keyIndex !== undefined) {
        response = await enableMultiKey(
          currentRow.id,
          keyIndex,
          keyEntryId,
          expectedRev
        )
      } else if (type === 'disable' && keyIndex !== undefined) {
        response = await disableMultiKey(
          currentRow.id,
          keyIndex,
          keyEntryId,
          expectedRev
        )
      } else if (type === 'delete' && keyIndex !== undefined) {
        response = await deleteMultiKey(
          currentRow.id,
          keyIndex,
          keyEntryId,
          expectedRev
        )
      } else if (type === 'enable-all') {
        response = await enableAllMultiKeys(currentRow.id, expectedRevision)
      } else if (type === 'disable-all') {
        response = await disableAllMultiKeys(currentRow.id, expectedRevision)
      } else if (type === 'delete-disabled') {
        response = await deleteDisabledMultiKeys(
          currentRow.id,
          expectedRevision
        )
      }

      if (session !== editorSession.current) return
      if (response?.success) {
        toast.success(getServerMessage(response) || t('Operation successful'))
        queryClient.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
        // A plugin channel's edit drawer lists the same lines beside this dialog.
        queryClient.invalidateQueries({
          queryKey: channelsQueryKeys.pluginCredentials(currentRow.id),
        })

        // Reload data - reset to page 1 for bulk actions
        const isBulkAction = type.includes('all') || type === 'delete-disabled'
        if (isBulkAction) setCurrentPage(1)
        const reload = loadKeyStatus(isBulkAction ? 1 : currentPage, pageSize)
        if (type === 'enable' || type === 'disable') await reload
      } else if (isQuotaConflict(response)) {
        await reloadAfterConflict()
      } else {
        handleServerError(response, t('Operation failed'))
      }
    } catch (error: unknown) {
      if (session !== editorSession.current) return
      if (isQuotaConflict(error)) {
        await reloadAfterConflict()
      } else {
        handleServerError(error, t('Operation failed'))
      }
    } finally {
      if (session === editorSession.current) {
        actionWrite.current = false
        setIsPerformingAction(false)
        setPendingPowerKey(null)
        setConfirmAction(null)
        if (action.type === 'enable' || action.type === 'disable') {
          bodyRef.current?.focus()
        }
      }
    }
  }

  // Owner and model-scope changes both rebuild abilities on the server.
  const saveKeyAssignment = async (
    request: () => Promise<{
      success: boolean
      message?: string
      data?: { revision?: number; channel_models?: string[] }
    }>
  ) => {
    if (!canEditSensitive || isSavingAssignment) return
    const session = editorSession.current
    setIsSavingAssignment(true)
    try {
      const response = await request()
      if (session !== editorSession.current) return
      if (response.success) {
        if (response.data?.channel_models && currentRow) {
          setCurrentRow({
            ...currentRow,
            models: response.data.channel_models.join(','),
          })
        }
        toast.success(getServerMessage(response) || t('Operation successful'))
        invalidateChannelRoutingQueries(queryClient)
        setModelsEditor(null)
        setMappingEditor(null)
        setShowModelMapping(false)
        setUserEditor(null)
        await loadKeyStatus()
      } else if (isQuotaConflict(response)) {
        await reloadAfterConflict()
      } else {
        handleServerError(response, t('Operation failed'))
      }
    } catch (error: unknown) {
      if (session !== editorSession.current) return
      if (isQuotaConflict(error)) {
        await reloadAfterConflict()
      } else {
        handleServerError(error, t('Operation failed'))
      }
    } finally {
      if (session === editorSession.current) setIsSavingAssignment(false)
    }
  }

  const openBatchEditor = async () => {
    if (
      !currentRow ||
      !canEditSensitive ||
      revision == null ||
      isLoading ||
      statusError ||
      mutationInProgress
    ) {
      return
    }
    const session = editorSession.current
    setIsLoadingBatchEditor(true)
    ensureConcurrencyGroups(currentRow.id, revision)
    try {
      const collected = await readKeyPages(
        currentRow.id,
        revision,
        session,
        statusFilter ?? undefined,
        groupFilter || undefined
      )
      if (session !== editorSession.current) return
      setBatchEditorKeys(collected)
      setBatchEditorOpen(true)
    } catch (error: unknown) {
      if (session === editorSession.current) {
        handleServerError(error, t('Failed to load key status'))
      }
    } finally {
      if (session === editorSession.current) setIsLoadingBatchEditor(false)
    }
  }

  const saveBatchKeyConfiguration = async (
    changes: BatchKeyEdit[]
  ): Promise<boolean> => {
    if (
      !open ||
      !currentRow ||
      !canEditSensitive ||
      !batchEditorOpen ||
      revision == null ||
      configurationWrite.current ||
      isLoading ||
      statusError
    ) {
      return false
    }
    const session = editorSession.current
    let expectedRevision = revision
    let completed = 0
    configurationWrite.current = true
    setIsSavingConfiguration(true)
    try {
      for (const { id, rev, ...change } of changes) {
        const result = await setMultiKeyConfiguration({
          channelId: currentRow.id,
          keyEntryId: id,
          expectedRev: rev,
          expectedRevision,
          ...change,
        })
        if (session !== editorSession.current) return false
        if (!result.success) throw result
        const saved = result.data
        if (
          !saved ||
          saved.key_entry_id !== id ||
          !Number.isSafeInteger(saved.rev) ||
          saved.rev < 1 ||
          !Number.isSafeInteger(saved.revision) ||
          saved.revision < 1
        ) {
          throw new Error(
            t('Channel key configuration changed, reload and retry')
          )
        }
        completed++
        expectedRevision = saved.revision
      }
      setRevision(expectedRevision)
      toast.success(t('Operation successful'))
      return true
    } catch (error: unknown) {
      if (session !== editorSession.current) return false
      if (completed > 0 || isQuotaConflict(error)) {
        setBatchEditorOpen(false)
        setBatchEditorKeys([])
      }
      toast.error(
        t(
          'Saved {{saved}} of {{total}} Keys. Check the list before retrying.',
          { saved: completed, total: changes.length }
        )
      )
      return false
    } finally {
      if (session === editorSession.current) {
        invalidateChannelRoutingQueries(queryClient)
        await loadKeyStatus()
        if (session === editorSession.current) {
          configurationWrite.current = false
          setIsSavingConfiguration(false)
        }
      }
    }
  }

  const saveKeyConfiguration = async (
    change: KeyConfigurationChange
  ): Promise<boolean> => {
    const target = keyEditor
    if (
      !open ||
      !currentRow ||
      !target ||
      target.channelId !== currentRow.id ||
      !canEditSensitive ||
      revision == null ||
      configurationWrite.current ||
      isLoading ||
      statusError ||
      !target.keyStatus.id ||
      !/^[1-9]\d*$/.test(target.keyStatus.id) ||
      target.keyStatus.rev == null ||
      !Number.isSafeInteger(target.keyStatus.rev) ||
      target.keyStatus.rev < 1
    ) {
      return false
    }
    const session = editorSession.current
    configurationWrite.current = true
    setIsSavingConfiguration(true)
    setConfigurationErrorField(null)
    try {
      const response = await setMultiKeyConfiguration({
        channelId: currentRow.id,
        keyEntryId: target.keyStatus.id,
        expectedRev: target.keyStatus.rev,
        expectedRevision: revision,
        ...change,
      })
      if (session !== editorSession.current) return false
      if (isQuotaConflict(response)) {
        setKeyEditor(null)
        await reloadAfterConflict()
        return false
      }
      if (!response.success) {
        const field = keyConfigurationErrorFieldFrom(response)
        setConfigurationErrorField(field)
        if (!field) handleServerError(response, t('Operation failed'))
        return false
      }
      const saved = response.data
      if (
        !saved ||
        saved.key_entry_id !== target.keyStatus.id ||
        !Number.isSafeInteger(saved.rev) ||
        saved.rev < 1 ||
        !Number.isSafeInteger(saved.revision) ||
        saved.revision < 1
      ) {
        await reloadAfterConflict()
        return false
      }
      setRevision(saved.revision)
      setKeyEditor(null)
      toast.success(t('Operation successful'))
      // The channel catalog can grow when an allowlist Key adds a model the
      // channel never listed; the response carries the authoritative catalog.
      const authoritativeModels = saved.channel_models
      if (currentRow) {
        let nextModels = currentRow.models
        if (Array.isArray(authoritativeModels)) {
          nextModels = authoritativeModels.join(',')
        } else if (change.scopeMode === 'allowlist' && change.models?.length) {
          nextModels = [
            ...new Set([
              ...parseModelsList(currentRow.models ?? ''),
              ...change.models,
            ]),
          ].join(',')
        }
        setCurrentRow({ ...currentRow, models: nextModels })
      }
      invalidateChannelRoutingQueries(queryClient)
      await loadKeyStatus()
      return true
    } catch (error: unknown) {
      if (session !== editorSession.current) return false
      if (isQuotaConflict(error)) {
        setKeyEditor(null)
        await reloadAfterConflict()
      } else {
        const field = keyConfigurationErrorFieldFrom(error)
        if (field) {
          setConfigurationErrorField(field)
        } else {
          handleServerError(error, t('Operation failed'))
        }
      }
      return false
    } finally {
      if (session === editorSession.current) {
        configurationWrite.current = false
        setIsSavingConfiguration(false)
      }
    }
  }

  const openModelMapping = (
    draft?: Omit<ModelMappingDraftRequest, 'token'>,
    models?: string[]
  ) => {
    const activeKeyStatus = modelsEditor?.keyStatus ?? keyEditor?.keyStatus
    if (
      !currentRow ||
      !activeKeyStatus?.id ||
      !activeKeyStatus.rev ||
      !canEditSensitive ||
      isSavingAssignment ||
      isSavingMapping ||
      isSavingConfiguration
    ) {
      return
    }
    const opener = document.activeElement
    mappingOpenerRef.current = opener instanceof HTMLElement ? opener : null
    const token = ++mappingRequest.current
    setMappingEditor((current) => {
      if (
        current?.channelId === currentRow.id &&
        current.keyStatus.id === activeKeyStatus.id &&
        current.keyStatus.rev === activeKeyStatus.rev
      ) {
        return draft
          ? {
              ...current,
              models: models ?? current.models,
              draftRequest: { ...draft, token },
            }
          : { ...current, models: models ?? current.models }
      }
      return {
        channelId: currentRow.id,
        keyStatus: activeKeyStatus,
        models,
        draftRequest: draft ? { ...draft, token } : undefined,
      }
    })
    setShowModelMapping(true)
  }

  const saveMapping = async (
    value: string,
    mode: 'inherit' | 'replace',
    models?: string[],
    preserveModels?: boolean
  ) => {
    if (
      !mappingEditor ||
      !currentRow ||
      mappingEditor.channelId !== currentRow.id ||
      !canEditSensitive ||
      isSavingMapping
    ) {
      return
    }
    const target = mappingEditor
    if (!target.keyStatus.id || !target.keyStatus.rev) return
    const generation = ++mappingRequest.current
    const session = editorSession.current
    setIsSavingMapping(true)
    try {
      const response = requireServerSuccess(
        await setMultiKeyModelMapping({
          channelId: target.channelId,
          keyEntryId: target.keyStatus.id,
          expectedRev: target.keyStatus.rev,
          modelMapping: value,
          mode,
          ...(models !== undefined ? { models } : {}),
          ...(preserveModels ? { preserveModels: true } : {}),
        })
      )
      if (
        generation !== mappingRequest.current ||
        session !== editorSession.current
      ) {
        return
      }
      if (response.data?.key_entry_id !== target.keyStatus.id) {
        throw new Error('Channel key configuration changed, reload and retry')
      }
      const savedMapping = response.data
      if (
        !Number.isSafeInteger(savedMapping.rev) ||
        savedMapping.rev <= target.keyStatus.rev ||
        !Number.isSafeInteger(savedMapping.revision) ||
        savedMapping.revision <= 0 ||
        !Array.isArray(savedMapping.models) ||
        !savedMapping.models.every((model) => typeof model === 'string') ||
        (savedMapping.scope_mode !== 'all' &&
          savedMapping.scope_mode !== 'allowlist') ||
        !Array.isArray(savedMapping.channel_models) ||
        !savedMapping.channel_models.every((model) => typeof model === 'string')
      ) {
        throw new Error('Channel key configuration changed, reload and retry')
      }
      const previousModels = new Set([
        ...(target.keyStatus.models ?? []),
        ...extractMappingSourceModels(target.keyStatus.model_mapping ?? ''),
      ])
      const mappingModels = extractMappingSourceModels(
        savedMapping.model_mapping
      ).filter(
        (model) =>
          !previousModels.has(model) && savedMapping.models.includes(model)
      )
      setKeys((current) =>
        current.map((key) =>
          key.id === savedMapping.key_entry_id
            ? {
                ...key,
                rev: savedMapping.rev,
                model_mapping: savedMapping.model_mapping,
                model_mapping_mode: savedMapping.model_mapping_mode ?? mode,
                effective_model_mapping: savedMapping.effective_model_mapping,
                models: savedMapping.models,
                scope_mode: savedMapping.scope_mode,
              }
            : key
        )
      )
      setRevision(savedMapping.revision)
      setCurrentRow({
        ...currentRow,
        models: savedMapping.channel_models.join(','),
      })
      setModelsEditor((current) =>
        current?.keyStatus.id === savedMapping.key_entry_id
          ? {
              ...current,
              keyStatus: {
                ...current.keyStatus,
                rev: savedMapping.rev,
                model_mapping: savedMapping.model_mapping,
                model_mapping_mode: savedMapping.model_mapping_mode ?? mode,
                effective_model_mapping: savedMapping.effective_model_mapping,
                models: savedMapping.models,
                scope_mode: savedMapping.scope_mode,
              },
              models: models ?? current.models,
              mappingModelAdditions: {
                revision: savedMapping.rev,
                models:
                  models === undefined && !preserveModels ? mappingModels : [],
              },
            }
          : current
      )
      setKeyEditor((current) =>
        current?.keyStatus.id === savedMapping.key_entry_id
          ? {
              ...current,
              keyStatus: {
                ...current.keyStatus,
                rev: savedMapping.rev,
                model_mapping: savedMapping.model_mapping,
                model_mapping_mode: savedMapping.model_mapping_mode ?? mode,
                effective_model_mapping: savedMapping.effective_model_mapping,
                models: savedMapping.models,
                scope_mode: savedMapping.scope_mode,
              },
              mappingModelAdditions: {
                revision: savedMapping.rev,
                models:
                  models === undefined && !preserveModels ? mappingModels : [],
              },
              models: models ?? current.models,
            }
          : current
      )
      setMappingEditor(null)
      setShowModelMapping(false)
      toast.success(getServerMessage(response) || t('Operation successful'))
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.lists(),
      })
      void loadKeyStatus()
    } catch (error: unknown) {
      if (
        generation !== mappingRequest.current ||
        session !== editorSession.current
      ) {
        return
      }
      if (isQuotaConflict(error)) await reloadAfterConflict()
      else handleServerError(error, t('Operation failed'))
    } finally {
      if (
        generation === mappingRequest.current &&
        session === editorSession.current
      ) {
        setIsSavingMapping(false)
      }
    }
  }

  const saveRouting = async (
    priority: number | null,
    weight: number | null
  ) => {
    const target = routingEditor
    if (
      !open ||
      !target ||
      !currentRow ||
      target.channelId !== currentRow.id ||
      !canEditSensitive ||
      routingWrite.current ||
      !target.keyStatus.id ||
      !/^[1-9]\d*$/.test(target.keyStatus.id) ||
      target.keyStatus.rev == null ||
      !Number.isSafeInteger(target.keyStatus.rev) ||
      target.keyStatus.rev < 1 ||
      (priority !== null && !Number.isSafeInteger(priority)) ||
      (weight !== null &&
        (!Number.isSafeInteger(weight) || weight < 0 || weight > 1000000))
    ) {
      return
    }
    const session = editorSession.current
    routingWrite.current = true
    setIsSavingRouting(true)
    try {
      const response = requireServerSuccess(
        await setMultiKeyRouting({
          channelId: target.channelId,
          keyEntryId: target.keyStatus.id,
          expectedRev: target.keyStatus.rev,
          priority,
          weight,
        })
      )
      if (session !== editorSession.current) return
      const saved = response.data
      if (
        !saved ||
        saved.key_entry_id !== target.keyStatus.id ||
        !Number.isSafeInteger(saved.revision) ||
        saved.revision < 1 ||
        !Number.isSafeInteger(saved.rev) ||
        saved.rev <= target.keyStatus.rev ||
        saved.priority !== priority ||
        saved.weight !== weight
      ) {
        throw new Error('Channel key configuration changed, reload and retry')
      }
      setRevision(saved.revision)
      setKeys((current) =>
        current.map((key) =>
          key.id === saved.key_entry_id && key.rev === target.keyStatus.rev
            ? {
                ...key,
                rev: saved.rev,
                priority: saved.priority,
                weight: saved.weight,
              }
            : key
        )
      )
      setRoutingEditor(null)
      toast.success(getServerMessage(response) || t('Operation successful'))
      invalidateChannelRoutingQueries(queryClient)
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.lists(),
      })
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.multiKeyStatus(target.channelId),
      })
    } catch (error: unknown) {
      if (session !== editorSession.current) return
      if (isQuotaConflict(error)) await reloadAfterConflict()
      else handleServerError(error, t('Operation failed'))
    } finally {
      if (session === editorSession.current) {
        routingWrite.current = false
        setIsSavingRouting(false)
      }
    }
  }

  const saveUser = () => {
    if (!userEditor || !currentRow || !userIdValid) return
    const keyStatus = userEditor.keyStatus
    void saveKeyAssignment(() =>
      setMultiKeyUser(
        currentRow.id,
        keyStatus.index,
        parsedUserId,
        keyStatus.id,
        keyStatus.rev
      )
    )
  }

  const unbindUser = async () => {
    if (!unbindTarget || !currentRow) return
    const keyStatus = unbindTarget
    setUnbindTarget(null)
    await saveKeyAssignment(() =>
      setMultiKeyUser(
        currentRow.id,
        keyStatus.index,
        0,
        keyStatus.id,
        keyStatus.rev
      )
    )
  }

  // Preview which models every enabled key serves before writing anything.
  const openSync = async () => {
    if (!currentRow || !canEditSensitive || isSyncing) return
    const session = editorSession.current
    setSyncOpen(true)
    setSyncPreview(null)
    setSyncError(null)
    setIsSyncing(true)
    try {
      const response = await syncMultiKeyModels(currentRow.id, false, revision)
      if (session !== editorSession.current) return
      if (!response.success || !response.data) {
        setSyncError(
          getServerErrorMessage(response, t('Failed to fetch models'))
        )
        return
      }
      setSyncPreview(response.data)
    } catch (error: unknown) {
      if (session === editorSession.current) {
        setSyncError(getServerErrorMessage(error, t('Failed to fetch models')))
      }
    } finally {
      if (session === editorSession.current) setIsSyncing(false)
    }
  }

  const applySync = async (selections: MultiKeyModelSelection[]) => {
    if (
      !currentRow ||
      !canEditSensitive ||
      !syncPreview ||
      syncPreview.applied ||
      !syncPreview.preview_token ||
      selections.length === 0 ||
      isApplyingSync
    ) {
      return
    }
    const session = editorSession.current
    setIsApplyingSync(true)
    try {
      const response = requireServerSuccess(
        await syncMultiKeyModels(
          currentRow.id,
          true,
          syncPreview.revision,
          syncPreview.preview_token,
          selections
        )
      )
      if (session !== editorSession.current) return
      if (!response.data?.applied) {
        setSyncError(t('Operation failed'))
        return
      }
      setSyncPreview(response.data)
      const models = [
        ...new Set([
          ...(response.data.channel_models ?? channelModels),
          ...response.data.added_models,
        ]),
      ]
      setCurrentRow({ ...currentRow, models: models.join(',') })
      toast.success(
        t('Added {{count}} model(s) to the channel', {
          count: response.data.added_models.length,
        })
      )
      // The saved scope is committed: close the preview, then refresh both the
      // channel catalog and the per-Key table so the list shows the new scopes.
      setSyncOpen(false)
      setSyncPreview(null)
      queryClient.invalidateQueries({ queryKey: channelsQueryKeys.all })
      await loadKeyStatus()
    } catch (error: unknown) {
      if (session !== editorSession.current) return
      if (isQuotaConflict(error)) {
        setSyncOpen(false)
        setSyncPreview(null)
        await reloadAfterConflict()
      } else {
        setSyncError(getServerErrorMessage(error, t('Operation failed')))
      }
    } finally {
      if (session === editorSession.current) setIsApplyingSync(false)
    }
  }

  // Limit edits preserve the current usage; the request carries both the
  // allocation revision and the budget account version the console rendered.
  const saveQuota = async (values: {
    enabled: boolean
    limitQuota: number
  }) => {
    if (
      !canEditSensitive ||
      isSavingQuota ||
      !quotaEditor?.id ||
      !quotaEditor.quota?.ledger_enabled ||
      quotaEditor.rev == null ||
      !currentRow
    ) {
      return
    }
    const session = editorSession.current
    setIsSavingQuota(true)
    try {
      const response = await setMultiKeyQuota({
        channelId: currentRow.id,
        keyEntryId: quotaEditor.id,
        expectedRev: quotaEditor.rev,
        expectedConfigVersion: quotaEditor.quota.config_version,
        enabled: values.enabled,
        limitQuota: values.limitQuota,
      })
      if (session !== editorSession.current) return
      if (response.success) {
        toast.success(getServerMessage(response) || t('Operation successful'))
        setQuotaEditor(null)
        invalidateChannelRoutingQueries(queryClient)
        await loadKeyStatus()
        return
      }
      if (isQuotaConflict(response)) {
        await reloadAfterConflict()
        return
      }
      handleServerError(response, t('Operation failed'))
    } catch (error: unknown) {
      if (session !== editorSession.current) return
      if (isQuotaConflict(error)) {
        await reloadAfterConflict()
      } else {
        handleServerError(error, t('Operation failed'))
      }
    } finally {
      if (session === editorSession.current) setIsSavingQuota(false)
    }
  }

  const resetQuota = async () => {
    if (
      !canEditSensitive ||
      isResettingQuota ||
      !resetQuotaTarget?.id ||
      !resetQuotaTarget.quota?.ledger_enabled ||
      resetQuotaTarget.rev == null ||
      !currentRow
    ) {
      return
    }
    setIsResettingQuota(true)
    try {
      const response = await resetMultiKeyQuota({
        channelId: currentRow.id,
        keyEntryId: resetQuotaTarget.id,
        expectedRev: resetQuotaTarget.rev,
        expectedConfigVersion: resetQuotaTarget.quota.config_version,
        operationId: quotaResetOperationId,
      })
      if (response.success) {
        toast.success(getServerMessage(response) || t('Operation successful'))
        setResetQuotaTarget(null)
        invalidateChannelRoutingQueries(queryClient)
        await loadKeyStatus()
        return
      }
      if (isQuotaConflict(response)) {
        await reloadAfterConflict()
        return
      }
      handleServerError(response, t('Operation failed'))
    } catch (error: unknown) {
      if (isQuotaConflict(error)) {
        await reloadAfterConflict()
      } else {
        handleServerError(error, t('Operation failed'))
      }
    } finally {
      setIsResettingQuota(false)
    }
  }

  const loadDedupPreview = async () => {
    if (!currentRow || !canEditSensitive || !ledgerEnabled || isDedupFetching) {
      return
    }
    setIsDedupFetching(true)
    setDedupPreview(null)
    setDedupError(null)
    try {
      const response = await deduplicateMultiKeys(currentRow.id, false)
      if (!response.success || !response.data) {
        setDedupError(
          getServerMessage(response) || t('Failed to load the preview')
        )
        return
      }
      setDedupPreview(response.data)
    } catch (error: unknown) {
      setDedupError(
        getServerErrorMessage(error, t('Failed to load the preview'))
      )
    } finally {
      setIsDedupFetching(false)
    }
  }

  const openDedup = () => {
    setDedupOpen(true)
    setDedupPreview(null)
    void loadDedupPreview()
  }

  const applyDedup = async () => {
    if (
      !currentRow ||
      !canEditSensitive ||
      !ledgerEnabled ||
      isDedupApplying ||
      isDedupFetching ||
      dedupPreview?.applied ||
      !dedupPreview?.preview_token ||
      dedupPreview.revision == null
    ) {
      return
    }
    setIsDedupApplying(true)
    try {
      const response = requireServerSuccess(
        await deduplicateMultiKeys(
          currentRow.id,
          true,
          dedupPreview.revision,
          dedupPreview.preview_token
        )
      )
      if (!response.data?.applied) {
        setDedupError(t('Operation failed'))
        return
      }
      const merged = response.data.merged_groups ?? 0
      const retired = response.data.retired_entries ?? 0
      const skipped = response.data.skipped_entries ?? 0
      toast.success(
        t(
          'Merged {{merged}} group(s), retired {{retired}} key(s), skipped {{skipped}}.',
          { merged, retired, skipped }
        )
      )
      setDedupPreview(null)
      setDedupOpen(false)
      queryClient.invalidateQueries({ queryKey: channelsQueryKeys.all })
      setCurrentPage(1)
      await loadKeyStatus(1, pageSize)
    } catch (error: unknown) {
      setDedupError(getServerErrorMessage(error, t('Operation failed')))
      setDedupPreview(null)
      if (isQuotaConflict(error)) await loadKeyStatus()
    } finally {
      setIsDedupApplying(false)
    }
  }

  const appendAllocation = async () => {
    if (!currentRow || !canSubmitAppend || appendWrite.current) return
    const session = editorSession.current
    const withMetadata = batchAppend || appendName !== '' || appendRemark !== ''
    appendWrite.current = true
    setIsAppending(true)
    try {
      requireServerSuccess(
        withMetadata
          ? await manageMultiKeys({
              channel_id: currentRow.id,
              action: 'append_keys',
              expected_revision:
                revision ?? currentRow.channel_info?.key_entry_revision,
              append_keys: batchAppend
                ? appendDrafts.map(({ key, name, remark }) => ({
                    key,
                    name,
                    remark,
                  }))
                : [
                    {
                      key: appendKey.trim(),
                      name: appendName,
                      remark: appendRemark,
                    },
                  ],
            })
          : await updateChannel(currentRow.id, {
              key: appendKey.trim(),
              key_mode: 'append',
              to_multi_key: singleKey ? true : undefined,
              expected_revision: singleKey
                ? (revision ?? currentRow.channel_info?.key_entry_revision)
                : revision,
            })
      )
      void queryClient.invalidateQueries({ queryKey: channelsQueryKeys.all })
      if (session !== editorSession.current) return
      setAppendKey('')
      setAppendName('')
      setAppendRemark('')
      setAppendDrafts([])
      setBatchAppend(false)
      setAppendOpen(false)
      if (singleKey) {
        // The PATCH reply may omit channel configuration; retain the session's
        // display data and let get_key_status supply the new authoritative IDs.
        setCurrentRow({
          ...currentRow,
          channel_info: {
            ...currentRow.channel_info,
            is_multi_key: true,
          },
        })
      }
      toast.success(t('Key added. Set its user, models and quota below.'))
      if (!singleKey) {
        await loadKeyStatus(currentPage, pageSize, statusFilter)
      }
    } catch (error: unknown) {
      if (session !== editorSession.current) return
      if (isQuotaConflict(error)) {
        if (!withMetadata) {
          // Keep the existing unannotated append conflict flow.
          setAppendKey('')
          setAppendOpen(false)
        }
        // Annotated and batch additions keep their draft for an explicit retry.
        if (!singleKey) await reloadAfterConflict()
        else {
          try {
            const fresh = requireServerSuccess(
              await getChannel(currentRow.id)
            ).data
            if (fresh && session === editorSession.current) setCurrentRow(fresh)
          } catch (refreshError) {
            if (session === editorSession.current) {
              handleServerError(refreshError, t('Failed to load channel'))
            }
          }
          if (session === editorSession.current) {
            handleServerError(error, t('Operation failed'))
          }
        }
        return
      }
      handleServerError(error, t('Operation failed'))
    } finally {
      if (session === editorSession.current) {
        appendWrite.current = false
        setIsAppending(false)
      }
    }
  }

  const renderStatusBadge = (status: number) => {
    const config = getMultiKeyStatusConfig(status)
    return (
      <StatusBadge
        label={t(config.label)}
        variant={config.variant}
        showDot
        copyable={false}
      />
    )
  }

  const formatKeyTimestamp = (timestamp?: number) => {
    if (!timestamp) return '-'
    return formatTimestamp(timestamp)
  }

  if (!currentRow) return null

  const openBatchAppend = () => {
    setAppendKey('')
    setAppendName('')
    setAppendRemark('')
    setBatchAppend(true)
    setAppendDrafts([
      { id: ++appendDraftId.current, key: '', name: '', remark: '' },
    ])
    if (!singleKey) setAppendOpen(true)
  }

  const appendInput = batchAppend ? (
    <MultiKeyAppendFields
      drafts={appendDrafts}
      disabled={!canAppend || isAppending}
      onChange={(id, field, value) =>
        setAppendDrafts((drafts) =>
          drafts.map((draft) =>
            draft.id === id ? { ...draft, [field]: value } : draft
          )
        )
      }
      onAdd={() => {
        const draft = {
          id: ++appendDraftId.current,
          key: '',
          name: '',
          remark: '',
        }
        setAppendDrafts((drafts) => [...drafts, draft])
      }}
      onRemove={(id) =>
        setAppendDrafts((drafts) => drafts.filter((draft) => draft.id !== id))
      }
    />
  ) : (
    <div className='grid gap-2'>
      <Label htmlFor='allocation-key'>{t('Upstream Key')}</Label>
      <Input
        id='allocation-key'
        type='password'
        autoComplete='off'
        value={appendKey}
        onChange={(event) => setAppendKey(event.target.value)}
        disabled={!canAppend || isAppending}
      />
      <Label htmlFor='append-allocation-name'>
        {t('Name')} · {t('Optional')}
      </Label>
      <Input
        id='append-allocation-name'
        value={appendName}
        onChange={(event) => setAppendName(event.target.value)}
        disabled={!canAppend || isAppending}
      />
      <Label htmlFor='append-allocation-remark'>
        {t('Remark')} · {t('Optional')}
      </Label>
      <Textarea
        id='append-allocation-remark'
        rows={2}
        value={appendRemark}
        onChange={(event) => setAppendRemark(event.target.value)}
        disabled={!canAppend || isAppending}
      />
    </div>
  )

  const mappingEditorContent = mappingEditor &&
    mappingEditor.channelId === currentRow.id && (
      <>
        {modelCatalogQuery.isPending && (
          <LoadingState size='sm' className='min-h-0 shrink-0 py-2' />
        )}
        {modelCatalogQuery.isError && (
          <ErrorState
            className='min-h-0 py-2'
            title={t('Failed to fetch models')}
            onRetry={() => void modelCatalogQuery.refetch()}
          />
        )}
        <MultiKeyModelMappingEditor
          key={`${mappingEditor.channelId}:${mappingEditor.keyStatus.id}:${mappingEditor.keyStatus.rev}`}
          value={
            mappingEditor.keyStatus.effective_model_mapping ??
            getEffectiveKeyModelMapping(
              currentRow.model_mapping ?? '',
              mappingEditor.keyStatus.model_mapping ?? '',
              mappingEditor.keyStatus.model_mapping_mode
            ) ??
            ''
          }
          mode={
            mappingEditor.keyStatus.model_mapping_mode ??
            (extractMappingSourceModels(
              mappingEditor.keyStatus.model_mapping ?? ''
            ).length
              ? 'overlay'
              : 'inherit')
          }
          channelMapping={currentRow.model_mapping ?? ''}
          models={
            mappingEditor.models ??
            (mappingEditor.keyStatus.scope_mode === 'all' &&
            !mappingEditor.keyStatus.models?.length
              ? channelModels
              : (mappingEditor.keyStatus.models ?? []))
          }
          sourceModelOptions={
            modelCatalogQuery.isError ? [] : (modelCatalogQuery.data ?? [])
          }
          targetModelOptions={[
            ...new Set([...channelModels, ...discoveredModels]),
          ]}
          draftRequest={mappingEditor.draftRequest}
          isSaving={isSavingMapping}
          onCancel={() => {
            mappingRequest.current += 1
            if (modelsEditor || keyEditor) setShowModelMapping(false)
            else setMappingEditor(null)
          }}
          onSave={(value, mode, models, preserveModels) =>
            void saveMapping(value, mode, models, preserveModels)
          }
        />
      </>
    )

  const renderConcurrencyGroupsDialog = () => (
    <MultiKeyConcurrencyGroups
      open={
        open &&
        canEditSensitive &&
        concurrencyGroupsOpen &&
        currentRow.channel_info?.is_multi_key === true
      }
      groups={savedGroups}
      keys={groupPickerKeys}
      keysLoading={groupPickerLoading}
      keysError={groupPickerError}
      canEdit={
        canEditSensitive &&
        revision != null &&
        !isLoading &&
        !statusError &&
        !mutationInProgress
      }
      canAppend={canAppend}
      busy={isSavingConcurrencyGroup}
      stale={groupsStale}
      onOpenChange={(next) => {
        if (!next && isSavingConcurrencyGroup) return
        if (next) {
          openConcurrencyGroups(currentRow.id, revision)
        } else {
          closeConcurrencyGroups()
        }
      }}
      onSave={saveGroupChange}
      onRefresh={() => {
        if (revision != null) {
          groupsReceivedAt.current = undefined
          pickerKeysReceivedAt.current = undefined
          ensureConcurrencyGroups(currentRow.id, revision)
          void loadConcurrencyGroupPickerKeys(currentRow.id, revision)
        }
      }}
    />
  )

  const renderKeyEditorDialog = () => (
    <Dialog
      open={
        open &&
        canEditSensitive &&
        keyEditor !== null &&
        keyEditor.channelId === currentRow.id
      }
      onOpenChange={(next) => {
        if (next || isSavingConfiguration || isSavingMapping) return
        if (showModelMapping && !modelsEditor) {
          mappingRequest.current += 1
          setShowModelMapping(false)
          return
        }
        mappingRequest.current += 1
        setShowModelMapping(false)
        setMappingEditor(null)
        setKeyEditor(null)
      }}
      onOpenChangeComplete={(next) => {
        if (!next && open) bodyRef.current?.focus()
      }}
      title={
        showModelMapping && !modelsEditor ? t('Model Mapping') : t('Edit Key')
      }
      description={
        showModelMapping && !modelsEditor
          ? undefined
          : `${t('Key ID')}: ${keyEditor?.keyStatus.id || '-'}`
      }
      contentClassName='h-[min(80dvh,var(--dialog-available-height))] min-h-0 w-[min(96vw,56rem)] min-w-0 overflow-hidden sm:max-w-[min(96vw,56rem)] [&>div.overscroll-contain]:flex-1 [&>div.overscroll-contain]:overflow-hidden'
      bodyClassName='flex h-full min-h-0 min-w-0 flex-col'
    >
      <div
        ref={keyEditorPaneRef}
        tabIndex={-1}
        hidden={showModelMapping && !modelsEditor}
        className={
          showModelMapping && !modelsEditor
            ? 'hidden'
            : 'flex h-full min-h-0 w-full min-w-0 flex-col overflow-x-hidden overflow-y-auto outline-none'
        }
      >
        {keyEditor && (
          <MultiKeyKeyEditor
            channelId={currentRow.id}
            channelType={currentRow.type}
            vertexKeyType={
              parseChannelOtherSettings(currentRow.settings).vertex_key_type
            }
            channelModels={channelModels}
            channelModelMapping={currentRow.model_mapping ?? ''}
            keyStatus={keyEditor.keyStatus}
            initialModels={keyEditor.models}
            concurrencyGroups={savedGroups}
            onManageConcurrencyGroups={
              canEditSensitive && !mutationInProgress
                ? () => {
                    openConcurrencyGroups(currentRow.id, revision)
                  }
                : undefined
            }
            isSaving={
              isSavingConfiguration ||
              isSavingMapping ||
              isLoading ||
              !!statusError
            }
            statusBlocked={isLoading || !!statusError}
            onRetryLoad={statusError ? () => void loadKeyStatus() : undefined}
            serverErrorField={configurationErrorField}
            mappingModelAdditions={keyEditor.mappingModelAdditions}
            onUpstreamModelsChange={setDiscoveredModels}
            onEditMapping={
              keyEditor.keyStatus.id && keyEditor.keyStatus.rev
                ? (models) => openModelMapping(undefined, models)
                : undefined
            }
            onHintClick={(from, to, models) =>
              openModelMapping({ from, to, focus: 'to' }, models)
            }
            onSave={async (change) => {
              const saved = await saveKeyConfiguration(change)
              if (saved) setConfigurationErrorField(null)
              return saved
            }}
            onConflict={() => void reloadAfterConflict()}
            onCancel={() => {
              if (!isSavingConfiguration && !isSavingMapping) {
                mappingRequest.current += 1
                setShowModelMapping(false)
                setMappingEditor(null)
                setKeyEditor(null)
              }
            }}
          />
        )}
      </div>
      <div
        ref={keyEditorMappingPaneRef}
        tabIndex={-1}
        hidden={!(showModelMapping && !modelsEditor)}
        className={
          showModelMapping && !modelsEditor
            ? 'flex h-full min-h-0 flex-col gap-2 outline-none'
            : 'hidden'
        }
      >
        {keyEditor && !modelsEditor && mappingEditorContent}
      </div>
    </Dialog>
  )

  if (singleKey) {
    const singleKeyStatus = keys[0]
    if (!singleKeyStatus) {
      let statusContent = <p role='status'>{t('No keys found')}</p>
      if (statusError) {
        statusContent = (
          <ErrorState
            className='min-h-0 py-3'
            title={statusError}
            onRetry={() => void loadKeyStatus()}
          />
        )
      } else if (isLoading) {
        statusContent = (
          <LoadingState inline size='sm' message={t('Loading...')} />
        )
      }
      return (
        <Dialog
          open={open}
          onOpenChange={(next) => {
            if (!mutationInProgress) onOpenChange(next)
          }}
          title={t('Multi-Key Management')}
          description={t(
            'Manage multi-key status and configuration for this channel'
          )}
        >
          {statusContent}
        </Dialog>
      )
    }
    const singleKeyContent = (
      <div ref={bodyRef} tabIndex={-1} className='grid gap-4 outline-none'>
        <div className='flex flex-wrap justify-end'>
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={refreshToolbar}
            disabled={toolbarRefreshDisabled}
            aria-label={t('Refresh')}
            aria-busy={isRefreshingToolbar}
          >
            <RefreshCw
              className={isRefreshingToolbar ? 'animate-spin' : undefined}
              aria-hidden
            />
            {t('Refresh')}
          </Button>
        </div>
        <div className='grid gap-1'>
          <Label>{t('Key ID')}</Label>
          <span className='font-mono text-sm'>{singleKeyStatus.id || '-'}</span>
        </div>
        {(() => {
          const group = savedGroups.find(
            (item) => item.id === singleKeyStatus.concurrency_group_id
          )
          if (!singleKeyStatus.concurrency_group_id) return null
          return (
            <div className='grid gap-1'>
              <Label>{t('Concurrency group')}</Label>
              <div className='flex items-center gap-2'>
                <Badge variant='secondary'>
                  {group
                    ? group.name
                    : `#${singleKeyStatus.concurrency_group_id}`}
                  {group &&
                    ` · ${formatNumber(group.current, locale)} / ${formatNumber(group.max_concurrent_requests, locale)} · ${group.scope === 'cluster' ? t('Cluster') : t('Instance')}`}
                </Badge>
              </div>
            </div>
          )
        })()}
        <div className='grid gap-2'>
          <Label>{t('Name')}</Label>
          <div className='flex items-center gap-2'>
            <span
              className='min-w-0 flex-1 truncate text-sm'
              title={singleKeyStatus.name ?? ''}
            >
              {singleKeyStatus.name || '-'}
            </span>
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={
                !canEditSensitive ||
                mutationInProgress ||
                !singleKeyStatus.id ||
                !/^[1-9]\d*$/.test(singleKeyStatus.id) ||
                !Number.isSafeInteger(singleKeyStatus.rev) ||
                (singleKeyStatus.rev ?? 0) < 1
              }
              onClick={() => {
                setKeyEditor({
                  channelId: currentRow.id,
                  keyStatus: singleKeyStatus,
                  models: singleKeyStatus.models ?? [],
                })
              }}
            >
              {t('Edit')}
            </Button>
          </div>
        </div>
        <dl className='flex flex-wrap gap-x-5 gap-y-2 text-sm'>
          <div>
            <dt className='text-muted-foreground'>{t('Priority')}</dt>
            <dd className='font-mono'>
              {formatNumber(singleKeyStatus.priority ?? 0, locale)}
              {singleKeyStatus.priority == null ? ` · ${t('Default')}` : ''}
            </dd>
          </div>
          <div>
            <dt className='text-muted-foreground'>{t('Weight')}</dt>
            <dd className='font-mono'>
              {formatNumber(singleKeyStatus.weight ?? 1, locale)}
              {singleKeyStatus.weight == null ? ` · ${t('Default')}` : ''}
            </dd>
          </div>
        </dl>
        {canEditSensitive ? (
          <div className='grid gap-3'>
            {canAppend && (
              <>
                {appendInput}
                <Button
                  type='button'
                  variant='outline'
                  disabled={mutationInProgress || revision == null}
                  onClick={
                    batchAppend ? () => setBatchAppend(false) : openBatchAppend
                  }
                >
                  {batchAppend ? t('Add key') : t('Batch Add')}
                </Button>
              </>
            )}
            <div className='flex flex-wrap justify-end gap-2'>
              <Button
                type='button'
                variant='outline'
                disabled={
                  mutationInProgress ||
                  !canEditSensitive ||
                  !/^[1-9]\d*$/.test(singleKeyStatus.id ?? '') ||
                  singleKeyStatus.rev == null ||
                  !Number.isSafeInteger(singleKeyStatus.rev) ||
                  singleKeyStatus.rev < 1
                }
                onClick={() => {
                  setKeyEditor(null)
                  setRoutingEditor({
                    channelId: currentRow.id,
                    keyStatus: singleKeyStatus,
                  })
                }}
              >
                {t('Edit Key routing')}
              </Button>
              <Button
                variant='outline'
                disabled={
                  mutationInProgress ||
                  !/^[1-9]\d*$/.test(singleKeyStatus.id ?? '') ||
                  singleKeyStatus.rev == null ||
                  !Number.isSafeInteger(singleKeyStatus.rev) ||
                  singleKeyStatus.rev < 1
                }
                onClick={() => {
                  mappingRequest.current += 1
                  setShowModelMapping(false)
                  setDiscoveredModels([])
                  setMappingEditor(null)
                  setKeyEditor({
                    channelId: currentRow.id,
                    keyStatus: singleKeyStatus,
                    models: singleKeyStatus.models ?? [],
                  })
                }}
              >
                {t('Key concurrency limit')}
              </Button>
            </div>
            {!canAppend && (
              <p role='status'>
                {t('This channel type does not support multiple keys')}
              </p>
            )}
          </div>
        ) : (
          <p role='status'>{t('No permission to perform this action')}</p>
        )}
      </div>
    )
    return (
      <>
        {canAppend ? (
          <ConfirmDialog
            open={open}
            onOpenChange={(next) => {
              if (!mutationInProgress) {
                onOpenChange(next)
                if (!next) setAppendKey('')
              }
            }}
            title={t('Multi-Key Management')}
            desc={t(
              'The same credential can be added as separate keys. Each new key starts in the public pool with all channel models.'
            )}
            confirmText={batchAppend ? t('Add') : t('Add key')}
            handleConfirm={() => void appendAllocation()}
            disabled={!canSubmitAppend}
            isLoading={isAppending}
          >
            {singleKeyContent}
          </ConfirmDialog>
        ) : (
          <Dialog
            open={open}
            onOpenChange={(next) => {
              if (!mutationInProgress) onOpenChange(next)
            }}
            title={t('Multi-Key Management')}
            description={t(
              'Manage multi-key status and configuration for this channel'
            )}
          >
            {singleKeyContent}
          </Dialog>
        )}
        {renderConcurrencyGroupsDialog()}
        {renderKeyEditorDialog()}
        <Dialog
          open={
            open &&
            canEditSensitive &&
            routingEditor !== null &&
            routingEditor.channelId === currentRow.id
          }
          onOpenChange={(next) => {
            if (!next && !isSavingRouting) setRoutingEditor(null)
          }}
          onOpenChangeComplete={(next) => {
            if (!next && open) bodyRef.current?.focus()
          }}
          title={t('Edit Key routing')}
          description={
            routingEditor
              ? `${t('Key ID')}: ${routingEditor.keyStatus.id ?? '-'}`
              : undefined
          }
        >
          {routingEditor && routingEditor.channelId === currentRow.id && (
            <KeyRoutingPolicyEditor
              key={`${routingEditor.channelId}:${routingEditor.keyStatus.id}:${routingEditor.keyStatus.rev}`}
              priority={routingEditor.keyStatus.priority ?? null}
              weight={routingEditor.keyStatus.weight ?? null}
              description={t(
                'Priority and weight are scoped within this channel and do not change channel priority.'
              )}
              isSaving={isSavingRouting}
              onCancel={() => setRoutingEditor(null)}
              onSave={(priority, weight) => void saveRouting(priority, weight)}
            />
          )}
        </Dialog>
      </>
    )
  }

  return (
    <>
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!mutationInProgress) onOpenChange(next)
        }}
        title={
          <>
            {t('Multi-Key Management')}
            <StatusBadge
              label={currentRow.name}
              variant='neutral'
              copyable={false}
            />
            {currentRow.channel_info?.multi_key_mode && (
              <StatusBadge
                label={
                  currentRow.channel_info.multi_key_mode === 'random'
                    ? t('Random')
                    : t('Polling')
                }
                variant='neutral'
                copyable={false}
              />
            )}
          </>
        }
        description={t(
          'Manage multi-key status and configuration for this channel'
        )}
        contentClassName='h-[min(90dvh,var(--dialog-available-height))] min-h-0 max-w-[calc(100%-2rem)] overflow-hidden sm:max-w-[min(90vw,72rem)] [&>div.overscroll-contain]:flex-1 [&>div.overscroll-contain]:overflow-hidden'
        titleClassName='flex items-center gap-2'
        contentHeight='min(78dvh, 760px)'
        bodyClassName='flex h-full min-h-0 flex-col overflow-hidden'
      >
        <div
          ref={bodyRef}
          tabIndex={-1}
          className='flex min-h-0 flex-1 flex-col gap-3 overflow-hidden outline-none'
        >
          {/* Statistics stay pinned above the scrolling key list */}
          <div className='grid shrink-0 grid-cols-3 gap-3'>
            <StatisticsCard
              label={t('Enabled')}
              count={enabledCount}
              total={total}
            />
            <StatisticsCard
              label={t('Manual Disabled')}
              count={manualDisabledCount}
              total={total}
            />
            <StatisticsCard
              label={t('Auto Disabled')}
              count={autoDisabledCount}
              total={total}
            />
          </div>

          {/* Toolbar */}
          <div className='flex shrink-0 flex-wrap items-center justify-between gap-2'>
            <Select
              items={MULTI_KEY_FILTER_OPTIONS.map((option) => ({
                value: option.value,
                label: t(option.label),
              }))}
              value={statusFilter === null ? 'all' : statusFilter.toString()}
              disabled={mutationInProgress}
              onValueChange={(v) => v !== null && handleStatusFilterChange(v)}
            >
              <SelectTrigger className='w-40' aria-label={t('Status')}>
                <SelectValue placeholder={t('All Status')} />
              </SelectTrigger>
              <SelectContent alignItemWithTrigger={false}>
                <SelectGroup>
                  {MULTI_KEY_FILTER_OPTIONS.map((option) => (
                    <SelectItem key={option.value} value={option.value}>
                      {t(option.label)}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>

            {!singleKey && (
              <Select
                items={[
                  { value: 'all', label: t('All groups') },
                  { value: 'none', label: t('No concurrency group') },
                  ...savedGroups.map((group) => ({
                    value: group.id,
                    label: group.name,
                  })),
                ]}
                value={groupFilter === '' ? 'all' : groupFilter}
                disabled={mutationInProgress || isLoading}
                onOpenChange={(next) => {
                  if (next) ensureConcurrencyGroups(currentRow.id, revision)
                }}
                onValueChange={handleGroupFilterChange}
              >
                <SelectTrigger
                  className='w-48'
                  aria-label={t('Filter by concurrency group')}
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent alignItemWithTrigger={false}>
                  <SelectGroup>
                    <SelectItem value='all'>{t('All groups')}</SelectItem>
                    <SelectItem value='none'>
                      {t('No concurrency group')}
                    </SelectItem>
                    {savedGroups.map((group) => (
                      <SelectItem key={group.id} value={group.id}>
                        {group.name}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            )}

            <div className='flex flex-wrap items-center gap-2'>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={refreshToolbar}
                disabled={toolbarRefreshDisabled}
                aria-label={t('Refresh')}
                aria-busy={isRefreshingToolbar}
              >
                <RefreshCw
                  className={isRefreshingToolbar ? 'animate-spin' : undefined}
                  aria-hidden
                />
                {t('Refresh')}
              </Button>
              {canAppend && (
                <Button
                  variant='outline'
                  size='sm'
                  onClick={() => {
                    setBatchAppend(false)
                    setAppendOpen(true)
                  }}
                  disabled={
                    isLoading ||
                    !!statusError ||
                    revision == null ||
                    mutationInProgress
                  }
                >
                  <Plus className='mr-2 size-4' aria-hidden />
                  {t('Add key')}
                </Button>
              )}
              {canAppend && (
                <Button
                  variant='outline'
                  size='sm'
                  onClick={openBatchAppend}
                  disabled={
                    isLoading ||
                    !!statusError ||
                    revision == null ||
                    mutationInProgress
                  }
                >
                  {t('Batch Add')}
                </Button>
              )}
              {canEditSensitive && (
                <Button
                  variant='outline'
                  size='sm'
                  onClick={() => void openBatchEditor()}
                  disabled={
                    isLoading ||
                    !!statusError ||
                    revision == null ||
                    mutationInProgress ||
                    keys.length === 0
                  }
                >
                  {t('Batch Edit')}
                </Button>
              )}
              <Button
                variant='outline'
                size='sm'
                onClick={() => {
                  openConcurrencyGroups(currentRow.id, revision)
                }}
                disabled={
                  isLoading ||
                  !canEditSensitive ||
                  revision == null ||
                  !!statusError ||
                  mutationInProgress ||
                  currentRow.channel_info?.is_multi_key !== true
                }
                title={
                  canEditSensitive
                    ? t(
                        'Share one concurrency limit between named groups of Keys'
                      )
                    : t('No permission to perform this action')
                }
              >
                <Layers className='mr-2 h-4 w-4' />
                {t('Concurrency groups')}
              </Button>

              <Button
                variant='outline'
                size='sm'
                onClick={() => void openSync()}
                disabled={
                  isLoading ||
                  isSyncing ||
                  !canEditSensitive ||
                  !!statusError ||
                  mutationInProgress
                }
                title={
                  isLoading
                    ? t('Wait for the key status to load')
                    : t(
                        'Fetch the upstream models of every enabled key before changing anything'
                      )
                }
              >
                {isSyncing ? (
                  <Loader2 className='mr-2 h-4 w-4 animate-spin' />
                ) : (
                  <CloudDownload className='mr-2 h-4 w-4' />
                )}
                {t('Sync models from upstream')}
              </Button>

              <Button
                variant='outline'
                size='sm'
                onClick={openDedup}
                disabled={
                  isLoading ||
                  !canEditSensitive ||
                  !ledgerEnabled ||
                  !!statusError ||
                  mutationInProgress
                }
                title={
                  canEditSensitive
                    ? t('Preview and merge equivalent keys')
                    : t('No permission to perform this action')
                }
              >
                <Layers className='mr-2 h-4 w-4' />
                {t('Deduplicate Keys')}
              </Button>

              {manualDisabledCount + autoDisabledCount > 0 && (
                <Button
                  variant='default'
                  size='sm'
                  onClick={() => openConfirm({ type: 'enable-all' })}
                  disabled={
                    !canOperate ||
                    revision == null ||
                    isLoading ||
                    !!statusError ||
                    mutationInProgress
                  }
                >
                  <Power className='mr-2 h-4 w-4' />
                  {t('Enable All')}
                </Button>
              )}

              {enabledCount > 0 && (
                <Button
                  variant='destructive'
                  size='sm'
                  onClick={() => openConfirm({ type: 'disable-all' })}
                  disabled={
                    !canOperate ||
                    revision == null ||
                    isLoading ||
                    !!statusError ||
                    mutationInProgress
                  }
                >
                  <PowerOff className='mr-2 h-4 w-4' />
                  {t('Disable All')}
                </Button>
              )}

              {autoDisabledCount > 0 && (
                <Button
                  variant='destructive'
                  size='sm'
                  onClick={() => {
                    if (!canEditSensitive) return
                    openConfirm({ type: 'delete-disabled' })
                  }}
                  disabled={
                    !canEditSensitive ||
                    revision == null ||
                    isLoading ||
                    !!statusError ||
                    mutationInProgress
                  }
                  title={
                    canEditSensitive
                      ? undefined
                      : t('No permission to perform this action')
                  }
                >
                  <Trash2 className='mr-2 h-4 w-4' />
                  {t('Delete Auto-Disabled')}
                </Button>
              )}
            </div>
          </div>
          {!canEditSensitive && (
            <p className='text-muted-foreground text-xs'>
              {t('No permission to perform this action')}
            </p>
          )}
          {!isLoading &&
            !statusError &&
            !ledgerEnabled &&
            keys.some((key) => key.quota?.ledger_enabled === false) && (
              <p role='status' className='text-muted-foreground text-sm'>
                {t('Channel budget accounting is not enabled')}
              </p>
            )}

          <Dialog
            open={open && canEditSensitive && modelsEditor !== null}
            onOpenChange={(next) => {
              if (next || isSavingAssignment || isSavingMapping) return
              if (showModelMapping) {
                setShowModelMapping(false)
                return
              }
              setModelsEditor(null)
              setMappingEditor(null)
            }}
            onOpenChangeComplete={(next) => {
              if (!next && open) bodyRef.current?.focus()
            }}
            title={showModelMapping ? t('Model Mapping') : t('Allowed Models')}
            contentClassName='h-[min(80dvh,var(--dialog-available-height))] min-h-0 w-[min(96vw,56rem)] min-w-0 overflow-hidden sm:max-w-[min(96vw,56rem)] [&>div.overscroll-contain]:flex-1 [&>div.overscroll-contain]:overflow-hidden'
            bodyClassName='flex h-full min-h-0 min-w-0 flex-col'
          >
            <div
              ref={modelsPaneRef}
              tabIndex={-1}
              hidden={showModelMapping}
              className={
                showModelMapping
                  ? 'hidden'
                  : 'flex h-full min-h-0 w-full min-w-0 flex-col overflow-x-hidden outline-none'
              }
            >
              {modelsEditor && currentRow && (
                <MultiKeyModelsEditor
                  key={`${modelsEditor.keyStatus.id ?? modelsEditor.keyStatus.index}:${modelsEditor.models.join(',')}`}
                  channelId={currentRow.id}
                  keyIndex={modelsEditor.keyStatus.index}
                  keyEntryId={modelsEditor.keyStatus.id}
                  expectedRev={modelsEditor.keyStatus.rev}
                  initialScopeMode={modelsEditor.keyStatus.scope_mode}
                  channelModels={channelModels}
                  channelModelMapping={currentRow.model_mapping ?? undefined}
                  keyModelMapping={modelsEditor.keyStatus.model_mapping}
                  keyModelMappingMode={
                    modelsEditor.keyStatus.model_mapping_mode
                  }
                  effectiveModelMapping={
                    modelsEditor.keyStatus.effective_model_mapping
                  }
                  initialModels={modelsEditor.models}
                  mappingModelAdditions={modelsEditor.mappingModelAdditions}
                  isSaving={isSavingAssignment || isSavingMapping}
                  onUpstreamModelsChange={setDiscoveredModels}
                  onEditMapping={
                    modelsEditor.keyStatus.id && modelsEditor.keyStatus.rev
                      ? (models) => openModelMapping(undefined, models)
                      : undefined
                  }
                  onHintClick={(from, to, models) =>
                    openModelMapping({ from, to, focus: 'to' }, models)
                  }
                  onCancel={() => {
                    setModelsEditor(null)
                    setMappingEditor(null)
                  }}
                  onConflict={() => void reloadAfterConflict()}
                  onSave={(models, scopeMode) =>
                    void saveKeyAssignment(() =>
                      setMultiKeyModels(
                        currentRow.id,
                        modelsEditor.keyStatus.index,
                        models,
                        modelsEditor.keyStatus.id,
                        modelsEditor.keyStatus.rev,
                        scopeMode
                      )
                    )
                  }
                />
              )}
            </div>
            {/* Keep both editors mounted while navigating within this draft. */}
            <div
              ref={mappingPaneRef}
              tabIndex={-1}
              hidden={!showModelMapping}
              className={
                showModelMapping
                  ? 'flex h-full min-h-0 flex-col gap-2 outline-none'
                  : 'hidden'
              }
            >
              {modelsEditor && mappingEditorContent}
            </div>
          </Dialog>

          <Dialog
            open={
              open &&
              canEditSensitive &&
              !modelsEditor &&
              !keyEditor &&
              mappingEditor !== null &&
              mappingEditor.channelId === currentRow.id
            }
            onOpenChange={(next) => {
              if (!next && !isSavingMapping) {
                mappingRequest.current += 1
                setMappingEditor(null)
              }
            }}
            onOpenChangeComplete={(next) => {
              if (!next && open && !modelsEditor) bodyRef.current?.focus()
            }}
            title={t('Model Mapping')}
            contentClassName='h-[min(80dvh,var(--dialog-available-height))] min-h-0 overflow-hidden [&>div.overscroll-contain]:flex-1 [&>div.overscroll-contain]:overflow-hidden'
            bodyClassName='flex h-full min-h-0 flex-col gap-2'
          >
            {!modelsEditor && !keyEditor && mappingEditorContent}
          </Dialog>

          {renderConcurrencyGroupsDialog()}
          {renderKeyEditorDialog()}
          <Dialog
            open={
              open &&
              canEditSensitive &&
              routingEditor !== null &&
              routingEditor.channelId === currentRow.id
            }
            onOpenChange={(next) => {
              if (!next && !isSavingRouting) setRoutingEditor(null)
            }}
            onOpenChangeComplete={(next) => {
              if (!next && open) bodyRef.current?.focus()
            }}
            title={t('Edit Key routing')}
            description={
              routingEditor
                ? `${t('Key ID')}: ${routingEditor.keyStatus.id ?? '-'}`
                : undefined
            }
          >
            {routingEditor && routingEditor.channelId === currentRow.id && (
              <KeyRoutingPolicyEditor
                key={`${routingEditor.channelId}:${routingEditor.keyStatus.id}:${routingEditor.keyStatus.rev}`}
                priority={routingEditor.keyStatus.priority ?? null}
                weight={routingEditor.keyStatus.weight ?? null}
                description={t(
                  'Priority and weight are scoped within this channel and do not change channel priority.'
                )}
                isSaving={isSavingRouting}
                onCancel={() => setRoutingEditor(null)}
                onSave={(priority, weight) =>
                  void saveRouting(priority, weight)
                }
              />
            )}
          </Dialog>

          {/* Keep editors in the modal tree, but outside the fixed-height
              key-list layout so their fields remain scrollable and focused. */}
          <Dialog
            open={open && canEditSensitive && quotaEditor !== null}
            onOpenChange={(next) => {
              if (!next && !isSavingQuota) setQuotaEditor(null)
            }}
            onOpenChangeComplete={(next) => {
              if (!next && open) bodyRef.current?.focus()
            }}
            title={t('Set Quota')}
          >
            {quotaEditor && (
              <MultiKeyQuotaEditor
                key={`${quotaEditor.id ?? quotaEditor.index}:${quotaEditor.quota?.config_version ?? 0}`}
                keyStatus={quotaEditor}
                isSaving={isSavingQuota}
                onCancel={() => setQuotaEditor(null)}
                onSave={(values) => void saveQuota(values)}
              />
            )}
          </Dialog>

          <Dialog
            open={open && canEditSensitive && userEditor !== null}
            onOpenChange={(next) => {
              if (!next && !isSavingAssignment) setUserEditor(null)
            }}
            onOpenChangeComplete={(next) => {
              if (!next && open) bodyRef.current?.focus()
            }}
            title={t('Bind User')}
            description={
              userEditor
                ? `${t('Index')}: ${userEditor.keyStatus.index + 1}`
                : undefined
            }
            footer={
              <>
                <Button
                  type='button'
                  variant='outline'
                  disabled={isSavingAssignment}
                  onClick={() => setUserEditor(null)}
                >
                  {t('Cancel')}
                </Button>
                <Button
                  type='button'
                  disabled={isSavingAssignment || !userIdValid}
                  onClick={saveUser}
                >
                  {isSavingAssignment && (
                    <Loader2 className='mr-2 h-4 w-4 animate-spin' />
                  )}
                  {t('Save')}
                </Button>
              </>
            }
          >
            {userEditor && (
              <div className='space-y-2'>
                <Input
                  type='number'
                  min={1}
                  value={userEditor.userId}
                  onChange={(event) =>
                    setUserEditor((current) =>
                      current
                        ? { ...current, userId: event.target.value }
                        : current
                    )
                  }
                  placeholder={t('User ID')}
                  aria-label={t('User ID')}
                  disabled={isSavingAssignment}
                />
                <p className='text-muted-foreground text-xs'>
                  {t('User ID must be a positive integer.')}
                </p>
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'The key is used only by this user and leaves the public key pool.'
                  )}
                </p>
              </div>
            )}
          </Dialog>

          {/* Table: the only scrolling region of the dialog body */}
          <div
            role='region'
            aria-label={t('API Keys')}
            tabIndex={0}
            className='min-h-0 flex-1 overflow-auto overscroll-contain rounded-md border'
          >
            {isLoading && <LoadingState size='sm' className='min-h-20' />}
            {!isLoading && statusError && (
              <ErrorState
                className='min-h-0 py-3'
                title={statusError}
                onRetry={() => void loadKeyStatus()}
              />
            )}
            {!isLoading && !statusError && keys.length === 0 && (
              <div className='text-muted-foreground py-12 text-center'>
                {t('No keys found')}
              </div>
            )}
            {!isLoading && !statusError && keys.length > 0 && (
              <StaticDataTable
                className='overflow-visible rounded-none border-0'
                tableClassName='min-w-[1200px]'
                tableProps={{ withContainer: false }}
                data={keys}
                getRowKey={(key) => key.id ?? key.index}
                getRowClassName={(key) =>
                  key.status === 1
                    ? undefined
                    : 'bg-muted hover:[background-color:var(--muted)] has-aria-expanded:[background-color:var(--muted)]'
                }
                columns={[
                  {
                    id: 'entry-id',
                    header: t('Key ID'),
                    className: `${stickyHeadClassName} w-32`,
                    cellClassName: 'text-muted-foreground font-mono text-xs',
                    cell: (key) => (
                      <span
                        className='block max-w-28 truncate'
                        title={key.id ?? ''}
                      >
                        {key.id ?? '-'}
                      </span>
                    ),
                  },
                  {
                    id: 'name',
                    header: t('Name'),
                    className: `${stickyHeadClassName} min-w-[180px]`,
                    cell: (key) => (
                      <span
                        className='block max-w-56 truncate text-sm'
                        title={key.name ?? ''}
                      >
                        {key.name || '-'}
                      </span>
                    ),
                  },
                  {
                    id: 'key-preview',
                    header: t('Key'),
                    className: `${stickyHeadClassName} w-40`,
                    cellClassName: 'font-mono text-xs sm:text-sm',
                    cell: (key) => (
                      <>
                        <span className='sr-only'>{key.index + 1}. </span>
                        <span className='block max-w-40 truncate'>
                          {key.key_preview || '-'}
                        </span>
                      </>
                    ),
                  },
                  {
                    id: 'models',
                    header: t('Allowed Models'),
                    className: `${stickyHeadClassName} w-64`,
                    cellClassName: 'text-sm',
                    cell: (key) => (
                      <KeyModelsCell
                        keyStatus={key}
                        channelModels={channelModels}
                      />
                    ),
                  },
                  {
                    id: 'remark',
                    header: t('Remark'),
                    className: `${stickyHeadClassName} min-w-[180px]`,
                    cell: (key) => (
                      <span
                        className='block max-w-56 truncate text-sm'
                        title={key.remark ?? ''}
                      >
                        {key.remark || '-'}
                      </span>
                    ),
                  },
                  {
                    id: 'concurrency-group',
                    header: t('Concurrency group'),
                    className: `${stickyHeadClassName} min-w-[160px]`,
                    cellClassName: 'text-xs',
                    cell: (key) => {
                      if (!key.concurrency_group_id) {
                        return <span className='text-muted-foreground'>-</span>
                      }
                      const group = savedGroups.find(
                        (item) => item.id === key.concurrency_group_id
                      )
                      if (!group) {
                        return (
                          <Badge variant='outline'>
                            #{key.concurrency_group_id}
                          </Badge>
                        )
                      }
                      return (
                        <Badge
                          variant='secondary'
                          title={`${group.name} · ${formatNumber(group.current, locale)} / ${formatNumber(group.max_concurrent_requests, locale)} · ${group.scope === 'cluster' ? t('Cluster') : t('Instance')}`}
                          className='max-w-56 gap-1'
                        >
                          <span className='truncate'>{group.name}</span>
                          <span className='font-mono tabular-nums'>
                            {formatNumber(group.current, locale)} /
                            {formatNumber(
                              group.max_concurrent_requests,
                              locale
                            )}
                          </span>
                          <span className='text-muted-foreground'>
                            {group.scope === 'cluster'
                              ? t('Cluster')
                              : t('Instance')}
                          </span>
                        </Badge>
                      )
                    },
                  },
                  {
                    id: 'priority',
                    header: t('Priority'),
                    className: `${stickyHeadClassName} w-28`,
                    cellClassName: 'font-mono text-sm',
                    cell: (key) => (
                      <span>
                        {formatNumber(key.priority ?? 0, locale)}
                        {key.priority == null && (
                          <span className='text-muted-foreground'>
                            {' '}
                            · {t('Default')}
                          </span>
                        )}
                      </span>
                    ),
                  },
                  {
                    id: 'weight',
                    header: t('Weight'),
                    className: `${stickyHeadClassName} w-24`,
                    cellClassName: 'font-mono text-sm',
                    cell: (key) => (
                      <span>
                        {formatNumber(key.weight ?? 1, locale)}
                        {key.weight == null && (
                          <span className='text-muted-foreground'>
                            {' '}
                            · {t('Default')}
                          </span>
                        )}
                      </span>
                    ),
                  },
                  {
                    id: 'quota',
                    header: t('Quota'),
                    className: `${stickyHeadClassName} min-w-[180px]`,
                    cellClassName: 'text-xs',
                    cell: (key) => (
                      <KeyQuotaCell keyStatus={key} locale={locale} />
                    ),
                  },
                  ...(keyBalances
                    ? [
                        {
                          id: 'balance',
                          header: t('Balance'),
                          className: `${stickyHeadClassName} w-48`,
                          cellClassName: 'text-sm',
                          cell: (key: KeyStatus) => {
                            const result = keyBalances[String(key.index)]
                            if (!result) return '-'
                            // Wraps, so the key actions stay in view.
                            return (
                              <div className='max-w-56 space-y-0.5 whitespace-normal'>
                                <div className='font-medium'>
                                  {/* A key has no USD balance of its own. */}
                                  {formatChannelBalanceSummary(
                                    result,
                                    Number.NaN,
                                    { locale }
                                  )}
                                </div>
                                <ChannelBalanceDetails
                                  result={result}
                                  className='text-muted-foreground'
                                />
                              </div>
                            )
                          },
                        },
                      ]
                    : []),
                  {
                    id: 'user',
                    header: t('Bound User'),
                    className: `${stickyHeadClassName} min-w-[140px]`,
                    cellClassName: 'text-sm',
                    cell: (key) => {
                      if (!key.user_id) return t('Public pool')
                      return key.username
                        ? `${key.username} (#${key.user_id})`
                        : `#${key.user_id}`
                    },
                  },
                  {
                    id: 'reason',
                    header: t('Disabled Reason'),
                    className: `${stickyHeadClassName} min-w-[200px]`,
                    cellClassName: 'max-w-xs truncate text-sm',
                    cell: (key) =>
                      key.reason ? translateServerText(t, key.reason) : '-',
                  },
                  {
                    id: 'disabled-time',
                    header: t('Disabled Time'),
                    className: `${stickyHeadClassName} w-44`,
                    cellClassName: 'text-muted-foreground text-sm',
                    cell: (key) => formatKeyTimestamp(key.disabled_time),
                  },
                  {
                    id: 'status',
                    header: t('Status'),
                    className: `${stickyHeadClassName} w-32`,
                    cell: (key) => renderStatusBadge(key.status),
                  },
                  {
                    id: 'actions',
                    header: t('Actions'),
                    className: stickyActionsHeadClassName,
                    cellClassName: (key) =>
                      key.status === 1
                        ? `${stickyActionsCellClassName} group-hover:[background-color:color-mix(in_oklch,var(--muted)_50%,var(--popover))]`
                        : `${stickyActionsCellClassName} bg-muted`,
                    cell: (key) => (
                      <MultiKeyTableRowActions
                        keyStatus={key}
                        canOperate={canOperate && !mutationInProgress}
                        canManage={canEditSensitive && !mutationInProgress}
                        quotaAvailable={
                          ledgerEnabled &&
                          key.quota?.ledger_enabled === true &&
                          !!key.id &&
                          key.rev != null
                        }
                        onAction={(action) => {
                          if (
                            action.type === 'enable' ||
                            action.type === 'disable'
                          ) {
                            void performAction(action)
                          } else {
                            openConfirm(action)
                          }
                        }}
                        isPowerPending={
                          pendingPowerKey === (key.id ?? key.index)
                        }
                        onEditKey={(keyStatus) => {
                          mappingRequest.current += 1
                          setShowModelMapping(false)
                          setDiscoveredModels([])
                          setMappingEditor(null)
                          setModelsEditor(null)
                          setUserEditor(null)
                          setQuotaEditor(null)
                          setKeyEditor({
                            channelId: currentRow.id,
                            keyStatus,
                            models: keyStatus.models ?? [],
                          })
                        }}
                        onEditMapping={(keyStatus) => {
                          mappingRequest.current += 1
                          setShowModelMapping(false)
                          setDiscoveredModels([])
                          setModelsEditor(null)
                          setUserEditor(null)
                          setQuotaEditor(null)
                          setMappingEditor({
                            channelId: currentRow.id,
                            keyStatus,
                          })
                        }}
                        onEditModels={(keyStatus) => {
                          setShowModelMapping(false)
                          setDiscoveredModels([])
                          setMappingEditor(null)
                          setUserEditor(null)
                          setQuotaEditor(null)
                          setModelsEditor({
                            keyStatus,
                            models: keyStatus.models ?? [],
                          })
                        }}
                        onEditRouting={(keyStatus) => {
                          setKeyEditor(null)
                          setMappingEditor(null)
                          setShowModelMapping(false)
                          setModelsEditor(null)
                          setUserEditor(null)
                          setQuotaEditor(null)
                          setRoutingEditor({
                            channelId: currentRow.id,
                            keyStatus,
                          })
                        }}
                        onEditUser={(keyStatus) => {
                          setMappingEditor(null)
                          setModelsEditor(null)
                          setQuotaEditor(null)
                          setUserEditor({
                            keyStatus,
                            userId: String(keyStatus.user_id ?? ''),
                          })
                        }}
                        onUnbind={setUnbindTarget}
                        onEditQuota={(keyStatus) => {
                          setMappingEditor(null)
                          setModelsEditor(null)
                          setUserEditor(null)
                          setQuotaEditor(keyStatus)
                        }}
                        onResetQuota={(keyStatus) => {
                          setQuotaResetOperationId(newQuotaOperationId())
                          setResetQuotaTarget(keyStatus)
                        }}
                      />
                    ),
                  },
                ]}
              />
            )}
          </div>

          {/* Pagination */}
          <div className='flex shrink-0 flex-wrap items-center justify-between gap-2'>
            <div className='text-muted-foreground text-sm'>
              {t('Page {{current}} of {{total}}', {
                current: currentPage,
                total: Math.max(1, totalPages),
              })}
            </div>
            <div className='flex flex-wrap items-center gap-2'>
              <Label htmlFor='key-page-size'>{t('Keys per page')}</Label>
              <Select
                items={keyPageSizeOptions.map((size) => ({
                  value: String(size),
                  label: String(size),
                }))}
                value={String(pageSize)}
                onValueChange={handlePageSizeChange}
                disabled={isLoading || mutationInProgress}
              >
                <SelectTrigger id='key-page-size' className='h-8 w-20'>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent side='top' alignItemWithTrigger={false}>
                  <SelectGroup>
                    {keyPageSizeOptions.map((size) => (
                      <SelectItem key={size} value={String(size)}>
                        {size}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
              <Button
                variant='outline'
                size='sm'
                onClick={() => handlePageChange(currentPage - 1)}
                disabled={currentPage === 1 || isLoading || mutationInProgress}
              >
                {t('Previous page')}
              </Button>
              <Button
                variant='outline'
                size='sm'
                onClick={() => handlePageChange(currentPage + 1)}
                disabled={
                  currentPage >= totalPages || isLoading || mutationInProgress
                }
              >
                {t('Next page')}
              </Button>
            </div>
          </div>
        </div>
      </Dialog>

      <ConfirmDialog
        open={appendOpen}
        onOpenChange={(next) => {
          if (!isAppending) {
            setAppendOpen(next)
            if (!next) {
              setAppendKey('')
              setAppendName('')
              setAppendRemark('')
              setAppendDrafts([])
              setBatchAppend(false)
            }
          }
        }}
        title={batchAppend ? t('Batch Add') : t('Add key')}
        desc={t(
          'The same credential can be added as separate keys. Each new key starts in the public pool with all channel models.'
        )}
        confirmText={batchAppend ? t('Add') : t('Add key')}
        disabled={!canSubmitAppend}
        isLoading={isAppending}
        handleConfirm={() => void appendAllocation()}
      >
        {appendInput}
      </ConfirmDialog>

      {batchEditorOpen && open && canEditSensitive && (
        <MultiKeyBatchEditor
          key={currentRow.id}
          open={batchEditorOpen}
          keys={batchEditorKeys}
          channelType={currentRow.type}
          vertexKeyType={
            parseChannelOtherSettings(currentRow.settings).vertex_key_type
          }
          groups={savedGroups}
          busy={isSavingConfiguration}
          canReplaceSecret={canEditSensitive}
          onOpenChange={(next) => {
            if (!next) setBatchEditorKeys([])
            setBatchEditorOpen(next)
          }}
          onSave={saveBatchKeyConfiguration}
        />
      )}
      {/* Confirmation Dialog */}
      <ConfirmDialog
        open={confirmAction !== null}
        onOpenChange={(open) => !open && setConfirmAction(null)}
        title={t('Confirm Action')}
        desc={t(getMultiKeyConfirmMessage(confirmAction))}
        destructive={isDestructiveAction(confirmAction)}
        isLoading={isPerformingAction}
        handleConfirm={() => void performAction()}
        finalFocus={getConfirmFinalFocus}
      />

      {/* Upstream model sync preview */}
      <MultiKeySyncDialog
        open={syncOpen}
        onOpenChange={(next) => {
          if (isApplyingSync) return
          setSyncOpen(next)
          if (!next) {
            editorSession.current += 1
            setSyncPreview(null)
            setIsSyncing(false)
          }
        }}
        isFetching={isSyncing}
        isApplying={isApplyingSync}
        preview={syncPreview}
        error={syncError}
        onApply={(selections) => void applySync(selections)}
      />

      {/* Unbind confirmation */}
      <ConfirmDialog
        open={unbindTarget !== null}
        onOpenChange={(open) => !open && setUnbindTarget(null)}
        title={t('Unbind User')}
        desc={t('This key returns to the public key pool.')}
        isLoading={isSavingAssignment}
        handleConfirm={() => void unbindUser()}
      />

      {/* Reset one allocation's used amount; a separate action from editing. */}
      <ConfirmDialog
        open={resetQuotaTarget !== null}
        onOpenChange={(open) =>
          !open && !isResettingQuota && setResetQuotaTarget(null)
        }
        title={t('Reset used amount')}
        desc={t(
          'Reset current-period usage without changing live holds, lifetime usage or user charges.'
        )}
        confirmText={t('Reset')}
        isLoading={isResettingQuota}
        handleConfirm={() => void resetQuota()}
      />

      {/* Explicit dedup preview and apply */}
      <MultiKeyDedupDialog
        open={dedupOpen}
        onOpenChange={(next) => {
          if (isDedupApplying) return
          setDedupOpen(next)
          if (!next) setDedupPreview(null)
        }}
        isFetching={isDedupFetching}
        isApplying={isDedupApplying}
        preview={dedupPreview}
        error={dedupError}
        onRefresh={() => void loadDedupPreview()}
        onApply={() => void applyDedup()}
      />
    </>
  )
}

/** A bounded Key-table summary; the full scope is inspected and copied separately. */
function KeyModelsCell(props: {
  keyStatus: KeyStatus
  channelModels: string[]
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const summaryRef = useRef<HTMLButtonElement>(null)
  const key = props.keyStatus
  const allModels = key.scope_mode === 'all' && !key.models?.length
  const models = allModels ? props.channelModels : (key.models ?? [])
  const visibleModels = models.slice(0, 2)
  const hiddenCount = models.length - visibleModels.length
  let summary = visibleModels.join(', ')
  if (allModels) summary = t('All models')
  else if (models.length === 0) summary = t('No models allowed')

  return (
    <>
      <Button
        ref={summaryRef}
        type='button'
        variant='link'
        size='sm'
        className='h-auto max-w-60 min-w-0 justify-start p-0 text-left font-normal'
        aria-label={t('View models for Key {{id}}', {
          id: key.id ?? key.index + 1,
        })}
        onClick={() => setOpen(true)}
      >
        <span className='min-w-0 truncate'>{summary}</span>
        {!allModels && hiddenCount > 0 && (
          <span className='text-muted-foreground shrink-0'>
            {t('+{{count}} more', { count: hiddenCount })}
          </span>
        )}
      </Button>
      <Dialog
        open={open}
        onOpenChange={setOpen}
        onOpenChangeComplete={(next) => {
          if (!next) summaryRef.current?.focus()
        }}
        title={t('Allowed Models')}
        description={`${t('Key ID')}: ${key.id ?? '-'}`}
        contentClassName='h-[min(70dvh,var(--dialog-available-height))] min-h-0 overflow-hidden [&>div.overscroll-contain]:flex-1 [&>div.overscroll-contain]:overflow-hidden'
        bodyClassName='flex h-full min-h-0 flex-col'
        footer={
          open && models.length > 0 ? (
            <CopyButton
              value={models.join('\n')}
              variant='outline'
              size='default'
              aria-label={t('Copy all models')}
            >
              {t('Copy all models')}
            </CopyButton>
          ) : undefined
        }
      >
        <ScrollArea className='min-h-0 flex-1'>
          {models.length > 0 ? (
            <ul aria-label={t('Allowed Models')} className='space-y-1 pr-3'>
              {open &&
                models.map((model) => (
                  <li
                    key={model}
                    className='flex items-start justify-between gap-2'
                  >
                    <span className='min-w-0 py-2 font-mono text-sm break-all'>
                      {model}
                    </span>
                    <CopyButton value={model} aria-label={t('Copy')} />
                  </li>
                ))}
            </ul>
          ) : (
            <p className='text-muted-foreground text-sm'>
              {allModels ? t('No channel models yet') : t('No models allowed')}
            </p>
          )}
        </ScrollArea>
      </Dialog>
    </>
  )
}

/**
 * Limit, used and remaining of one allocation. An absent budget view means the
 * ledger could not answer for this key, which is never rendered as unlimited.
 */
function KeyQuotaCell(props: { keyStatus: KeyStatus; locale?: string }) {
  const { t } = useTranslation()
  const quota = props.keyStatus.quota
  if (!quota) {
    return <span className='text-muted-foreground'>-</span>
  }
  if (!quota.ledger_enabled) {
    return <span className='text-muted-foreground'>{t('Not enabled')}</span>
  }
  const formatQuota = (value: number | null | undefined) =>
    value == null
      ? '-'
      : formatQuotaWithCurrency(value, {
          digitsLarge: 2,
          digitsSmall: 4,
          locale: props.locale,
        })
  const limitText = quota.enabled
    ? formatQuota(quota.limit_quota)
    : t('Unlimited')
  const remainingText = quota.enabled
    ? formatQuota(quota.remaining_quota)
    : t('Unlimited')
  return (
    <div className='space-y-0.5'>
      <div className='flex items-center gap-1'>
        <span className='text-muted-foreground'>{t('Limit')}</span>
        <span className='font-mono tabular-nums'>{limitText}</span>
        {quota.enabled && quota.exhausted && (
          <StatusBadge
            label={t('Exhausted')}
            variant='red'
            size='sm'
            copyable={false}
            showDot
          />
        )}
      </div>
      <div className='text-muted-foreground'>
        {t('Used')}{' '}
        <span className='text-foreground font-mono tabular-nums'>
          {formatQuota(quota.period_used_quota)}
        </span>
        {' / '}
        {t('Remaining')}{' '}
        <span className='text-foreground font-mono tabular-nums'>
          {remainingText}
        </span>
      </div>
      {quota.reserved_quota > 0 && (
        <div className='text-muted-foreground'>
          {t('Reserved')}{' '}
          <span className='font-mono tabular-nums'>
            {formatQuota(quota.reserved_quota)}
          </span>
        </div>
      )}
    </div>
  )
}
