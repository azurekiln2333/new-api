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
  Loader2,
  RefreshCw,
  Trash2,
  Power,
  PowerOff,
  CloudDownload,
  Layers,
  Plus,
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
  getMultiKeyStatus,
  manageMultiKeys,
  enableMultiKey,
  disableMultiKey,
  deleteMultiKey,
  enableAllMultiKeys,
  disableAllMultiKeys,
  deleteDisabledMultiKeys,
  deduplicateMultiKeys,
  resetMultiKeyQuota,
  setMultiKeyModels,
  setMultiKeyConcurrency,
  setMultiKeyModelMapping,
  setMultiKeyName,
  setMultiKeyRemark,
  setMultiKeyProtocol,
  setMultiKeyQuota,
  setMultiKeyRouting,
  setMultiKeyUser,
  syncMultiKeyModels,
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
  supportsChannelUpstreamPool,
} from '../../lib'
import { formatChannelBalanceSummary } from '../../lib/channel-balance'
import { invalidateChannelRoutingQueries } from '../../lib/channel-route-invalidation'
import {
  extractMappingSourceModels,
  getEffectiveKeyModelMapping,
} from '../../lib/model-mapping-validation'
import { isQuotaConflict, newQuotaOperationId } from '../../lib/quota-operation'
import type {
  ChannelUpstreamProtocol,
  KeyStatus,
  MultiKeyConfirmAction,
  MultiKeyDedupResult,
  MultiKeyModelSelection,
  MultiKeyModelSyncResult,
} from '../../types'
import { ChannelBalanceDetails } from '../channel-balance-details'
import { ChannelConcurrencyRefreshButton } from '../channel-concurrency-refresh-button'
import { useChannels } from '../channels-provider'
import type { ModelMappingDraftRequest } from '../model-mapping-editor'
import { KeyRoutingPolicyEditor } from './key-routing-policy-editor'
import {
  MultiKeyAppendFields,
  type KeyAppendDraft,
} from './multi-key-append-fields'
import { MultiKeyConcurrencyEditor } from './multi-key-concurrency-editor'
import { MultiKeyDedupDialog } from './multi-key-dedup-dialog'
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
    refreshChannelConcurrency: { registerProjection },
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
  const protocolWrite = useRef(false)
  const [isSavingProtocol, setIsSavingProtocol] = useState(false)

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
  const modelsPaneRef = useRef<HTMLDivElement>(null)
  const [discoveredModels, setDiscoveredModels] = useState<string[]>([])
  const [remarkEditor, setRemarkEditor] = useState<{
    channelId: number
    keyStatus: KeyStatus
    value: string
    reason: string
  } | null>(null)
  const [isSavingRemark, setIsSavingRemark] = useState(false)
  const remarkWrite = useRef(false)
  const [concurrencyEditor, setConcurrencyEditor] = useState<{
    channelId: number
    keyStatus: KeyStatus
  } | null>(null)
  const [routingEditor, setRoutingEditor] = useState<{
    channelId: number
    keyStatus: KeyStatus
  } | null>(null)
  const [isSavingRouting, setIsSavingRouting] = useState(false)
  const routingWrite = useRef(false)
  const [isSavingConcurrency, setIsSavingConcurrency] = useState(false)
  const concurrencyWrite = useRef(false)
  const [nameEditor, setNameEditor] = useState<{
    channelId: number
    keyStatus: KeyStatus
    value: string
  } | null>(null)
  const [isSavingName, setIsSavingName] = useState(false)
  const nameWrite = useRef(false)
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
    isPerformingAction ||
    isSavingMapping ||
    isSavingRemark ||
    isSavingConcurrency ||
    isSavingRouting ||
    isSavingName ||
    isSavingAssignment ||
    isSavingQuota ||
    isResettingQuota ||
    isApplyingSync ||
    isDedupApplying ||
    isAppending ||
    isSavingProtocol
  const parsedUserId = Number(userEditor?.userId ?? '')
  const remarkValid =
    remarkEditor !== null &&
    [...remarkEditor.value].length <= 255 &&
    !remarkEditor.value.includes('\0')
  const reasonValid =
    remarkEditor !== null &&
    new TextEncoder().encode(remarkEditor.reason).length <= 65535 &&
    !remarkEditor.reason.includes('\0') &&
    (remarkEditor.keyStatus.status !== 1 || remarkEditor.reason === '')
  const nameValid =
    nameEditor !== null &&
    [...nameEditor.value].length <= 255 &&
    !nameEditor.value.includes('\0')
  const userIdValid =
    /^\d+$/.test(userEditor?.userId ?? '') &&
    Number.isSafeInteger(parsedUserId) &&
    parsedUserId > 0

  useEffect(() => {
    if (showModelMapping) {
      mappingPaneRef.current?.focus()
      return
    }
    const opener = mappingOpenerRef.current
    mappingOpenerRef.current = null
    if (opener?.isConnected) opener.focus()
    else if (opener) modelsPaneRef.current?.focus()
  }, [showModelMapping])

  // Reset and load data when dialog opens
  useEffect(() => {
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
    setRemarkEditor(null)
    setIsSavingRemark(false)
    remarkWrite.current = false
    setConcurrencyEditor(null)
    setRoutingEditor(null)
    setIsSavingRouting(false)
    routingWrite.current = false
    setIsSavingConcurrency(false)
    concurrencyWrite.current = false
    setNameEditor(null)
    setIsSavingName(false)
    nameWrite.current = false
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
    setIsSavingProtocol(false)
    protocolWrite.current = false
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
      void loadKeyStatus(1, pageSize, singleKey ? null : statusFilter)
    } else {
      setIsLoading(false)
    }
    return () => {
      statusRequest.current += 1
      statusController.current?.abort()
      statusController.current = null
      editorSession.current += 1
      mappingRequest.current += 1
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

  const loadKeyStatus = useCallback(
    async (
      page: number = currentPage,
      size: number = pageSize,
      status: number | null = singleKey ? null : statusFilter,
      options?: { signal?: AbortSignal; propagate?: boolean }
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
            requestController.signal
          )
        )

        requestController.signal.throwIfAborted()
        if (!requestIsCurrent()) {
          if (propagate) throw new DOMException('Aborted', 'AbortError')
          return
        }
        if (response.data) {
          const rows = response.data.keys ?? []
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
      currentUser?.id,
      currentUser?.role,
      sessionId,
      t,
    ]
  )
  useEffect(() => {
    if (!open || !currentRow || canOperate) return
    // Losing channel operate permission cancels the in-flight Key status read;
    // a reader without operate keeps nothing loaded.
    statusRequest.current += 1
    statusController.current?.abort()
    statusController.current = null
    setIsLoading(false)
    setKeys([])
    setRevision(undefined)
    setTotal(0)
    setTotalPages(0)
    setEnabledCount(0)
    setManualDisabledCount(0)
    setAutoDisabledCount(0)
    setStatusError(null)
  }, [open, currentRow, canOperate])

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
    setConcurrencyEditor(null)
    setRoutingEditor(null)
    setMappingEditor(null)
    setShowModelMapping(false)
    setRemarkEditor(null)
    setNameEditor(null)
    setModelsEditor(null)
    setUserEditor(null)
    setQuotaEditor(null)
    setResetQuotaTarget(null)
    await loadKeyStatus()
    toast.error(t('Channel key configuration changed, reload and retry'))
  }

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

  const saveProtocol = async (
    key: KeyStatus,
    protocol: ChannelUpstreamProtocol
  ) => {
    if (
      !open ||
      !currentRow ||
      !supportsChannelUpstreamPool(currentRow.type) ||
      !canEditSensitive ||
      mutationInProgress ||
      protocolWrite.current ||
      isLoading ||
      statusError ||
      !key.id ||
      !/^[1-9]\d*$/.test(key.id) ||
      key.rev == null ||
      !Number.isSafeInteger(key.rev) ||
      key.rev < 1 ||
      protocol === (key.upstream_protocol || 'inherit')
    ) {
      return
    }
    const session = editorSession.current
    protocolWrite.current = true
    setIsSavingProtocol(true)
    try {
      const response = await setMultiKeyProtocol({
        channelId: currentRow.id,
        keyEntryId: key.id,
        expectedRev: key.rev,
        upstreamProtocol: protocol,
      })
      if (session !== editorSession.current) return
      if (isQuotaConflict(response)) {
        await reloadAfterConflict()
        return
      }
      const data = requireServerSuccess(response).data
      const keyRevision = data?.key_revision ?? data?.rev
      if (
        !data ||
        data.key_entry_id !== key.id ||
        !Number.isSafeInteger(data.revision) ||
        data.revision < 1 ||
        keyRevision == null ||
        !Number.isSafeInteger(keyRevision) ||
        keyRevision < 1 ||
        !['inherit', 'messages', 'chat', 'responses'].includes(
          data.upstream_protocol
        )
      ) {
        await loadKeyStatus()
        if (session === editorSession.current) {
          toast.error(t('Operation failed'))
        }
        return
      }
      setRevision(data.revision)
      setKeys((current) =>
        current.map((entry) =>
          entry.id === data.key_entry_id && entry.rev === key.rev
            ? {
                ...entry,
                rev: keyRevision,
                upstream_protocol: data.upstream_protocol,
              }
            : entry
        )
      )
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.lists(),
      })
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.multiKeyStatus(currentRow.id),
      })
      toast.success(t('Operation successful'))
    } catch (error: unknown) {
      if (session !== editorSession.current) return
      if (isQuotaConflict(error)) await reloadAfterConflict()
      else handleServerError(error, t('Operation failed'))
    } finally {
      if (session === editorSession.current) {
        protocolWrite.current = false
        setIsSavingProtocol(false)
      }
    }
  }

  const saveModels = (models: string[], scopeMode: 'all' | 'allowlist') => {
    if (!modelsEditor || !currentRow) return
    const keyStatus = modelsEditor.keyStatus
    void saveKeyAssignment(() =>
      setMultiKeyModels(
        currentRow.id,
        keyStatus.index,
        models,
        keyStatus.id,
        keyStatus.rev,
        scopeMode
      )
    )
  }

  const openModelMapping = (
    draft?: Omit<ModelMappingDraftRequest, 'token'>,
    models?: string[]
  ) => {
    if (
      !currentRow ||
      !modelsEditor?.keyStatus.id ||
      !modelsEditor.keyStatus.rev ||
      !canEditSensitive ||
      isSavingAssignment ||
      isSavingMapping
    ) {
      return
    }
    const opener = document.activeElement
    mappingOpenerRef.current = opener instanceof HTMLElement ? opener : null
    const token = ++mappingRequest.current
    setMappingEditor((current) => {
      if (
        current?.channelId === currentRow.id &&
        current.keyStatus.id === modelsEditor.keyStatus.id &&
        current.keyStatus.rev === modelsEditor.keyStatus.rev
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
        keyStatus: modelsEditor.keyStatus,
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

  const saveConcurrency = async (limit: number | null) => {
    const target = concurrencyEditor
    if (
      !open ||
      !target ||
      !currentRow ||
      target.channelId !== currentRow.id ||
      !canEditSensitive ||
      concurrencyWrite.current ||
      !target.keyStatus.id ||
      !/^[1-9]\d*$/.test(target.keyStatus.id) ||
      target.keyStatus.rev == null ||
      !Number.isSafeInteger(target.keyStatus.rev) ||
      target.keyStatus.rev < 1 ||
      (limit !== null &&
        (!Number.isSafeInteger(limit) || limit < 0 || limit > 1000000))
    ) {
      return
    }
    const session = editorSession.current
    concurrencyWrite.current = true
    setIsSavingConcurrency(true)
    try {
      const response = requireServerSuccess(
        await setMultiKeyConcurrency({
          channelId: target.channelId,
          keyEntryId: target.keyStatus.id,
          expectedRev: target.keyStatus.rev,
          maxConcurrentRequests: limit,
        })
      )
      if (session !== editorSession.current) return
      const saved = response.data
      if (
        !saved ||
        saved.key_entry_id !== target.keyStatus.id ||
        !Number.isSafeInteger(saved.rev) ||
        saved.rev <= target.keyStatus.rev ||
        saved.max_concurrent_requests !== limit
      ) {
        throw new Error('Channel key configuration changed, reload and retry')
      }
      setKeys((current) =>
        current.map((key) =>
          key.id === saved.key_entry_id
            ? {
                ...key,
                rev: saved.rev,
                max_concurrent_requests: saved.max_concurrent_requests,
              }
            : key
        )
      )
      setRevision(saved.revision)
      setConcurrencyEditor(null)
      toast.success(getServerMessage(response) || t('Operation successful'))
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.lists(),
      })
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.multiKeyStatus(target.channelId),
      })
      void loadKeyStatus()
    } catch (error: unknown) {
      if (session !== editorSession.current) return
      if (isQuotaConflict(error)) await reloadAfterConflict()
      else handleServerError(error, t('Operation failed'))
    } finally {
      if (session === editorSession.current) {
        concurrencyWrite.current = false
        setIsSavingConcurrency(false)
      }
    }
  }

  const saveName = async () => {
    if (!nameEditor || !canEditSensitive || !nameValid || nameWrite.current) {
      return
    }
    const target = nameEditor
    if (!target.keyStatus.id || !target.keyStatus.rev) return
    const session = editorSession.current
    nameWrite.current = true
    setIsSavingName(true)
    try {
      const response = requireServerSuccess(
        await setMultiKeyName({
          channelId: target.channelId,
          keyEntryId: target.keyStatus.id,
          expectedRev: target.keyStatus.rev,
          name: target.value,
        })
      )
      if (session !== editorSession.current) return
      const saved = response.data
      if (
        !saved ||
        saved.key_entry_id !== target.keyStatus.id ||
        typeof saved.name !== 'string' ||
        !Number.isSafeInteger(saved.rev) ||
        saved.rev <= target.keyStatus.rev
      ) {
        throw new Error('Channel key configuration changed, reload and retry')
      }
      setKeys((current) =>
        current.map((key) =>
          key.id === saved.key_entry_id
            ? { ...key, rev: saved.rev, name: saved.name }
            : key
        )
      )
      setRevision(saved.revision)
      setNameEditor(null)
      toast.success(getServerMessage(response) || t('Operation successful'))
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.lists(),
      })
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.multiKeyStatus(target.channelId),
      })
      void loadKeyStatus()
    } catch (error: unknown) {
      if (session !== editorSession.current) return
      if (isQuotaConflict(error)) await reloadAfterConflict()
      else handleServerError(error, t('Operation failed'))
    } finally {
      if (session === editorSession.current) {
        nameWrite.current = false
        setIsSavingName(false)
      }
    }
  }

  const saveRemark = async () => {
    if (
      !remarkEditor ||
      !canEditSensitive ||
      !remarkValid ||
      !reasonValid ||
      remarkWrite.current
    ) {
      return
    }
    const target = remarkEditor
    if (!target.keyStatus.id || !target.keyStatus.rev) return
    const session = editorSession.current
    remarkWrite.current = true
    setIsSavingRemark(true)
    try {
      const response = requireServerSuccess(
        await setMultiKeyRemark({
          channelId: target.channelId,
          keyEntryId: target.keyStatus.id,
          expectedRev: target.keyStatus.rev,
          remark: target.value,
          reason: target.reason,
        })
      )
      if (session !== editorSession.current) return
      const saved = response.data
      if (
        !saved ||
        saved.key_entry_id !== target.keyStatus.id ||
        typeof saved.remark !== 'string' ||
        typeof saved.reason !== 'string' ||
        !Number.isSafeInteger(saved.rev) ||
        saved.rev <= target.keyStatus.rev
      ) {
        throw new Error('Channel key configuration changed, reload and retry')
      }
      setKeys((current) =>
        current.map((key) =>
          key.id === saved.key_entry_id
            ? {
                ...key,
                rev: saved.rev,
                remark: saved.remark,
                reason: saved.reason,
              }
            : key
        )
      )
      setRevision(saved.revision)
      setRemarkEditor(null)
      toast.success(getServerMessage(response) || t('Operation successful'))
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.lists(),
      })
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.multiKeyStatus(target.channelId),
      })
      void loadKeyStatus()
    } catch (error: unknown) {
      if (session !== editorSession.current) return
      if (isQuotaConflict(error)) await reloadAfterConflict()
      else handleServerError(error, t('Operation failed'))
    } finally {
      if (session === editorSession.current) {
        remarkWrite.current = false
        setIsSavingRemark(false)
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

  const protocolOptions = [
    { value: 'inherit', label: t('Inherit existing routing') },
    { value: 'messages', label: t('Anthropic Messages (/v1/messages)') },
    { value: 'chat', label: t('Chat Completions only') },
    { value: 'responses', label: t('Responses only') },
  ]
  const renderProtocolSelect = (key: KeyStatus) => (
    <Select
      items={protocolOptions}
      value={key.upstream_protocol || 'inherit'}
      disabled={
        !canEditSensitive ||
        mutationInProgress ||
        isLoading ||
        !!statusError ||
        !key.id ||
        !/^[1-9]\d*$/.test(key.id) ||
        !Number.isSafeInteger(key.rev) ||
        (key.rev ?? 0) < 1
      }
      onValueChange={(value) => {
        if (
          value === 'inherit' ||
          value === 'messages' ||
          value === 'chat' ||
          value === 'responses'
        ) {
          void saveProtocol(key, value)
        }
      }}
    >
      <SelectTrigger
        aria-label={t('Upstream protocol for Key {{id}}', {
          id: key.id ?? '-',
        })}
      >
        <SelectValue />
      </SelectTrigger>
      <SelectContent alignItemWithTrigger={false}>
        <SelectGroup>
          {protocolOptions.map((option) => (
            <SelectItem key={option.value} value={option.value}>
              {option.label}
            </SelectItem>
          ))}
        </SelectGroup>
      </SelectContent>
    </Select>
  )

  const nameEditorDialog = (
    <Dialog
      open={
        open &&
        canEditSensitive &&
        nameEditor !== null &&
        nameEditor.channelId === currentRow.id
      }
      onOpenChange={(next) => {
        if (!next && !isSavingName) setNameEditor(null)
      }}
      onOpenChangeComplete={(next) => {
        if (!next && open) bodyRef.current?.focus()
      }}
      title={t('Name')}
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            disabled={isSavingName}
            onClick={() =>
              setNameEditor((current) =>
                current ? { ...current, value: '' } : current
              )
            }
          >
            {t('Clear')}
          </Button>
          <Button
            type='button'
            variant='outline'
            disabled={isSavingName}
            onClick={() => setNameEditor(null)}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='button'
            disabled={isSavingName || !nameValid}
            onClick={saveName}
          >
            {isSavingName && (
              <Loader2 className='mr-2 h-4 w-4 animate-spin' aria-hidden />
            )}
            {t('Save')}
          </Button>
        </>
      }
    >
      {nameEditor && (
        <div className='space-y-2'>
          <Label htmlFor='allocation-name'>{t('Name')}</Label>
          <Input
            id='allocation-name'
            value={nameEditor.value}
            disabled={isSavingName}
            aria-invalid={!nameValid}
            aria-describedby='allocation-name-length'
            onChange={(event) =>
              setNameEditor((current) =>
                current ? { ...current, value: event.target.value } : current
              )
            }
          />
          <p
            id='allocation-name-length'
            className='text-muted-foreground text-xs'
          >
            {[...nameEditor.value].length} / 255
          </p>
          {!nameValid && (
            <p role='alert' className='text-destructive text-sm'>
              {t('Invalid parameters')}
            </p>
          )}
        </div>
      )}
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
          <ChannelConcurrencyRefreshButton />
        </div>
        <div className='grid gap-1'>
          <Label>{t('Key ID')}</Label>
          <span className='font-mono text-sm'>{singleKeyStatus.id || '-'}</span>
        </div>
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
                setConcurrencyEditor(null)
                setNameEditor({
                  channelId: currentRow.id,
                  keyStatus: singleKeyStatus,
                  value: singleKeyStatus.name ?? '',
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
        {supportsChannelUpstreamPool(currentRow.type) && (
          <div className='grid gap-2'>
            <Label>{t('Upstream protocol')}</Label>
            {renderProtocolSelect(singleKeyStatus)}
          </div>
        )}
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
                  setConcurrencyEditor(null)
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
                  setNameEditor(null)
                  setConcurrencyEditor({
                    channelId: currentRow.id,
                    keyStatus: singleKeyStatus,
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
        {nameEditorDialog}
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
        <Dialog
          open={
            open &&
            canEditSensitive &&
            concurrencyEditor !== null &&
            concurrencyEditor.channelId === currentRow.id
          }
          onOpenChange={(next) => {
            if (!next && !isSavingConcurrency) setConcurrencyEditor(null)
          }}
          onOpenChangeComplete={(next) => {
            if (!next && open) bodyRef.current?.focus()
          }}
          title={t('Key concurrency limit')}
          description={`${t('Key ID')}: ${singleKeyStatus.id || '-'}`}
        >
          <MultiKeyConcurrencyEditor
            key={`${currentRow.id}:${singleKeyStatus.id}:${singleKeyStatus.rev}`}
            keyStatus={singleKeyStatus}
            isSaving={isSavingConcurrency}
            onCancel={() => setConcurrencyEditor(null)}
            onSave={(limit) => void saveConcurrency(limit)}
          />
        </Dialog>
      </>
    )
  }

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
            if (modelsEditor) setShowModelMapping(false)
            else setMappingEditor(null)
          }}
          onSave={(value, mode, models, preserveModels) =>
            void saveMapping(value, mode, models, preserveModels)
          }
        />
      </>
    )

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

            <div className='flex flex-wrap items-center gap-2'>
              <ChannelConcurrencyRefreshButton />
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
              <Button
                variant='outline'
                size='sm'
                onClick={() => loadKeyStatus()}
                disabled={isLoading || mutationInProgress}
                aria-label={t('Refresh')}
              >
                <RefreshCw className='h-4 w-4' />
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
            contentClassName='h-[min(80dvh,var(--dialog-available-height))] min-h-0 overflow-hidden [&>div.overscroll-contain]:flex-1 [&>div.overscroll-contain]:overflow-hidden'
            bodyClassName='flex h-full min-h-0 flex-col'
          >
            <div
              ref={modelsPaneRef}
              tabIndex={-1}
              hidden={showModelMapping}
              className={
                showModelMapping
                  ? 'hidden'
                  : 'flex h-full min-h-0 flex-col outline-none'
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
                  onSave={saveModels}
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
            {!modelsEditor && mappingEditorContent}
          </Dialog>

          {nameEditorDialog}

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

          <Dialog
            open={
              open &&
              canEditSensitive &&
              concurrencyEditor !== null &&
              concurrencyEditor.channelId === currentRow.id
            }
            onOpenChange={(next) => {
              if (!next && !isSavingConcurrency) setConcurrencyEditor(null)
            }}
            onOpenChangeComplete={(next) => {
              if (!next && open) bodyRef.current?.focus()
            }}
            title={t('Key concurrency limit')}
          >
            {concurrencyEditor && (
              <MultiKeyConcurrencyEditor
                key={`${concurrencyEditor.channelId}:${concurrencyEditor.keyStatus.id}:${concurrencyEditor.keyStatus.rev}`}
                keyStatus={concurrencyEditor.keyStatus}
                isSaving={isSavingConcurrency}
                onCancel={() => setConcurrencyEditor(null)}
                onSave={(limit) => void saveConcurrency(limit)}
              />
            )}
          </Dialog>
          <Dialog
            open={
              open &&
              canEditSensitive &&
              remarkEditor !== null &&
              remarkEditor.channelId === currentRow.id
            }
            onOpenChange={(next) => {
              if (!next && !isSavingRemark) setRemarkEditor(null)
            }}
            onOpenChangeComplete={(next) => {
              if (!next && open) bodyRef.current?.focus()
            }}
            title={t('Remark')}
            footer={
              <>
                <Button
                  type='button'
                  variant='outline'
                  disabled={isSavingRemark}
                  onClick={() =>
                    setRemarkEditor((current) =>
                      current ? { ...current, value: '' } : current
                    )
                  }
                >
                  {t('Clear')}
                </Button>
                <Button
                  type='button'
                  variant='outline'
                  disabled={isSavingRemark}
                  onClick={() => setRemarkEditor(null)}
                >
                  {t('Cancel')}
                </Button>
                <Button
                  type='button'
                  disabled={isSavingRemark || !remarkValid || !reasonValid}
                  onClick={() => void saveRemark()}
                >
                  {isSavingRemark && (
                    <Loader2
                      className='mr-2 h-4 w-4 animate-spin'
                      aria-hidden
                    />
                  )}
                  {t('Save')}
                </Button>
              </>
            }
          >
            {remarkEditor && (
              <div className='space-y-2'>
                <Label htmlFor='allocation-remark'>{t('Remark')}</Label>
                <Textarea
                  id='allocation-remark'
                  value={remarkEditor.value}
                  disabled={isSavingRemark}
                  aria-invalid={!remarkValid}
                  aria-describedby='allocation-remark-length'
                  onChange={(event) =>
                    setRemarkEditor((current) =>
                      current
                        ? { ...current, value: event.target.value }
                        : current
                    )
                  }
                />
                <p
                  id='allocation-remark-length'
                  className='text-muted-foreground text-xs'
                >
                  {[...remarkEditor.value].length} / 255
                </p>
                <Label htmlFor='key-disabled-reason'>
                  {t('Disabled Reason')}
                </Label>
                <Textarea
                  id='key-disabled-reason'
                  value={remarkEditor.reason}
                  disabled={
                    isSavingRemark || remarkEditor.keyStatus.status === 1
                  }
                  aria-invalid={!reasonValid}
                  aria-describedby={
                    remarkEditor.keyStatus.status === 1
                      ? 'key-disabled-reason-help'
                      : undefined
                  }
                  onChange={(event) =>
                    setRemarkEditor((current) =>
                      current
                        ? { ...current, reason: event.target.value }
                        : current
                    )
                  }
                />
                {remarkEditor.keyStatus.status === 1 && (
                  <p
                    id='key-disabled-reason-help'
                    className='text-muted-foreground text-xs'
                  >
                    {t('Disable this key before editing its disabled reason.')}
                  </p>
                )}
                {(!remarkValid || !reasonValid) && (
                  <p role='alert' className='text-destructive text-sm'>
                    {t('Invalid parameters')}
                  </p>
                )}
              </div>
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
                tableClassName='min-w-[1040px]'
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
                  ...(supportsChannelUpstreamPool(currentRow.type)
                    ? [
                        {
                          id: 'upstream-protocol',
                          header: t('Upstream protocol'),
                          className: `${stickyHeadClassName} min-w-[180px]`,
                          cell: renderProtocolSelect,
                        },
                      ]
                    : []),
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
                        onEditMapping={(keyStatus) => {
                          setConcurrencyEditor(null)
                          mappingRequest.current += 1
                          setShowModelMapping(false)
                          setDiscoveredModels([])
                          setNameEditor(null)
                          setRemarkEditor(null)
                          setModelsEditor(null)
                          setUserEditor(null)
                          setQuotaEditor(null)
                          setMappingEditor({
                            channelId: currentRow.id,
                            keyStatus,
                          })
                        }}
                        onEditModels={(keyStatus) => {
                          setConcurrencyEditor(null)
                          setShowModelMapping(false)
                          setDiscoveredModels([])
                          setNameEditor(null)
                          setRemarkEditor(null)
                          setMappingEditor(null)
                          setUserEditor(null)
                          setQuotaEditor(null)
                          setModelsEditor({
                            keyStatus,
                            models: keyStatus.models ?? [],
                          })
                        }}
                        onEditRouting={(keyStatus) => {
                          setConcurrencyEditor(null)
                          setNameEditor(null)
                          setMappingEditor(null)
                          setShowModelMapping(false)
                          setModelsEditor(null)
                          setRemarkEditor(null)
                          setUserEditor(null)
                          setQuotaEditor(null)
                          setRoutingEditor({
                            channelId: currentRow.id,
                            keyStatus,
                          })
                        }}
                        onEditConcurrency={(keyStatus) => {
                          setRoutingEditor(null)
                          setNameEditor(null)
                          setMappingEditor(null)
                          setShowModelMapping(false)
                          setModelsEditor(null)
                          setRemarkEditor(null)
                          setUserEditor(null)
                          setQuotaEditor(null)
                          setConcurrencyEditor({
                            channelId: currentRow.id,
                            keyStatus,
                          })
                        }}
                        onEditRemark={(keyStatus) => {
                          setConcurrencyEditor(null)
                          setMappingEditor(null)
                          setModelsEditor(null)
                          setNameEditor(null)
                          setUserEditor(null)
                          setQuotaEditor(null)
                          setRemarkEditor({
                            channelId: currentRow.id,
                            keyStatus,
                            value: keyStatus.remark ?? '',
                            reason: keyStatus.reason ?? '',
                          })
                        }}
                        onEditName={(keyStatus) => {
                          setConcurrencyEditor(null)
                          setMappingEditor(null)
                          setModelsEditor(null)
                          setRemarkEditor(null)
                          setUserEditor(null)
                          setQuotaEditor(null)
                          setNameEditor({
                            channelId: currentRow.id,
                            keyStatus,
                            value: keyStatus.name ?? '',
                          })
                        }}
                        onEditUser={(keyStatus) => {
                          setConcurrencyEditor(null)
                          setNameEditor(null)
                          setRemarkEditor(null)
                          setModelsEditor(null)
                          setQuotaEditor(null)
                          setUserEditor({
                            keyStatus,
                            userId: String(keyStatus.user_id ?? ''),
                          })
                        }}
                        onUnbind={setUnbindTarget}
                        onEditQuota={(keyStatus) => {
                          setConcurrencyEditor(null)
                          setNameEditor(null)
                          setRemarkEditor(null)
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
