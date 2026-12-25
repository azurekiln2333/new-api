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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import type {
  ColumnDef,
  RowSelectionState,
  Table as TanStackTable,
} from '@tanstack/react-table'
import {
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  Copy,
  Gauge,
  Loader2,
  Settings,
  Trash2,
} from 'lucide-react'
import {
  type ChangeEvent,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import {
  DataTableBulkActions as BulkActionsToolbar,
  DataTablePagination,
  DataTableView,
  useDataTable,
} from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import {
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { useIsMobile } from '@/hooks/use-mobile'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { updateChannel, getMultiKeyStatus, setMultiKeyModels } from '../../api'
import { CHANNEL_TYPE_TASK_PLUGIN } from '../../constants'
import { useTaskPluginOption } from '../../hooks/use-task-plugin-option'
import {
  channelsQueryKeys,
  formatResponseTime,
  formatTestKeyFailureSummary,
  formatTestKeyLabel,
  handleTestChannel,
  parseChannelSettings,
  supportsChannelDiagnosticEndpoint,
  supportsChannelUpstreamPool,
} from '../../lib'
import type {
  Channel,
  ChannelTestKeyFailureReason,
  ChannelTestUpstreamError,
  GetChannelsResponse,
  KeyStatus,
  SearchChannelsResponse,
} from '../../types'
import { useChannels } from '../channels-provider'

type ChannelTestDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
}

type ChannelTestDialogContentProps = ChannelTestDialogProps & {
  currentRow: Channel
}

type ModelRow = {
  model: string
}

type TestStatus = 'idle' | 'testing' | 'success' | 'error'

type TestResult = {
  identity?: string
  status: TestStatus
  responseTime?: number
  completedAt?: number
  error?: string
  errorCode?: string
  upstreamStatus?: number | null
  responseBody?: string
  responseBodyTruncated?: boolean
  /** R64 top-level `upstream_error` evidence, read as-is from the server. */
  upstreamError?: ChannelTestUpstreamError | null
  /** The key that served a manual test, named by number and operator name. */
  keyIndex?: number | null
  keyName?: string | null
  /** Structured reasons when no key could be tested, translated by the UI. */
  keyFailureReasons?: ChannelTestKeyFailureReason[]
  keyEntryId?: string
  keyRevision?: number
  outOfScope?: boolean
}

type BatchProgress = {
  total: number
  completed: number
  success: number
  failed: number
}

type ChannelTestCachePatch = {
  responseTime: number
  testTime: number
}

type LatestChannelTestCachePatch = {
  patch: ChannelTestCachePatch
  completedAt: number
}

type ChannelListCache = GetChannelsResponse | SearchChannelsResponse

function createChannelTestCachePatch(
  responseTime?: number,
  completedAt = Date.now()
): ChannelTestCachePatch | undefined {
  if (typeof responseTime !== 'number' || !Number.isFinite(responseTime)) {
    return undefined
  }

  return {
    responseTime,
    testTime: Math.floor(completedAt / 1000),
  }
}

function getLatestChannelTestCachePatch(
  results: TestResult[]
): ChannelTestCachePatch | undefined {
  const latest = results.reduce<LatestChannelTestCachePatch | undefined>(
    (latestPatch, result) => {
      const completedAt = result.completedAt ?? 0
      const patch = createChannelTestCachePatch(
        result.responseTime,
        completedAt
      )
      if (!patch) return latestPatch
      if (!latestPatch || completedAt >= latestPatch.completedAt) {
        return { patch, completedAt }
      }
      return latestPatch
    },
    undefined
  )

  return latest?.patch
}

// Capabilities come from the shared channel/Key intersection helper.
// Streaming is not a separate endpoint: supported HTTP conversions also use SSE.
const endpointTypeOptions: Array<{
  value: string
  label: string
  path?: string
}> = [
  { value: 'auto', label: 'Auto detect (default)' },
  {
    value: 'openai',
    label: 'OpenAI (/v1/chat/completions)',
    path: '/v1/chat/completions',
  },
  {
    // Responses is converted to Messages for a Messages-only upstream, including
    // the SSE variant. Responses WebSocket is a different path and is not offered
    // here.
    value: 'openai-response',
    label: 'OpenAI Responses (/v1/responses)',
    path: '/v1/responses',
  },
  {
    // Compaction has no Anthropic Messages equivalent and is refused before
    // dispatch, so it still needs a declared Responses upstream.
    value: 'openai-response-compact',
    label: 'OpenAI Response Compaction (/v1/responses/compact)',
    path: '/v1/responses/compact',
  },
  {
    value: 'anthropic',
    label: 'Anthropic (/v1/messages)',
    path: '/v1/messages',
  },
  {
    value: 'gemini',
    label: 'Gemini (/v1beta/models/{model}:generateContent)',
    path: '/v1beta/models/{model}:generateContent',
  },
  {
    value: 'jina-rerank',
    label: 'Jina Rerank (/v1/rerank)',
    path: '/v1/rerank',
  },
  {
    value: 'image-generation',
    label: 'Image Generation (/v1/images/generations)',
    path: '/v1/images/generations',
  },
  {
    value: 'embeddings',
    label: 'Embeddings (/v1/embeddings)',
    path: '/v1/embeddings',
  },
]

const STREAM_INCOMPATIBLE_ENDPOINTS = new Set([
  'embeddings',
  'image-generation',
  'jina-rerank',
  'openai-response-compact',
])

const MODEL_PRICE_ERROR_CODE = 'model_price_error'
const FAILURE_SUMMARY_MAX_LENGTH = 96
// The management endpoint accepts at most 100 allocations per page.
const KEY_PAGE_SIZE = 100
const BATCH_TEST_CONCURRENCY = 5
const BATCH_TEST_DELAY_MS = 100
const AUTO_TEST_KEY = 'auto'
const KEY_CONFIGURATION_CHANGED =
  'Channel key configuration changed, reload and retry'

// Saved names always bound the visible and tested scope, even if an older
// response calls it all or projects a broader testable list. Only an explicit
// all mode without saved names can use the channel's testable catalog.
function keyServesModel(key: KeyStatus, model: string) {
  const models = key.models ?? []
  if (models.length > 0) return models.includes(model)
  if (key.scope_mode !== 'all') return false
  return (
    !Array.isArray(key.testable_models) || key.testable_models.includes(model)
  )
}

function getKeyDisabledReason(key: KeyStatus) {
  return key.status === 1 ? undefined : key.reason
}

// Keeps the key option identifiable without revealing the key. An operator
// name or note identifies the allocation better than the masked preview, so it
// wins when present; the position and status stay visible either way.
function keyMenuLabel(
  key: KeyStatus,
  t: (key: string, options?: Record<string, unknown>) => string
) {
  const status = key.status === 1 ? t('Enabled') : t('Disabled')
  const identity =
    key.name?.trim() || key.remark?.trim() || key.key_preview || '-'
  return `${key.index + 1} · ${identity} · ${status}`
}

type TestDetailsState = {
  model: string
  result: TestResult
}

function sleep(ms: number) {
  return new Promise<void>((resolve) => window.setTimeout(resolve, ms))
}

function normalizeInlineError(errorText: string) {
  return errorText.replaceAll(/\s+/g, ' ').trim()
}

function getFirstErrorLine(errorText: string) {
  return errorText
    .split(/\r?\n/)
    .map((line) => line.trim())
    .find(Boolean)
}

function truncateFailureSummary(summary: string) {
  if (summary.length <= FAILURE_SUMMARY_MAX_LENGTH) {
    return summary
  }

  return `${summary.slice(0, FAILURE_SUMMARY_MAX_LENGTH).trimEnd()}...`
}

function getFailureStatusDisplay({
  errorText,
  fallbackSummary,
  isModelPriceError,
  modelPriceSummary,
}: {
  errorText?: string
  fallbackSummary: string
  isModelPriceError: boolean
  modelPriceSummary: string
}): string {
  const error = errorText?.trim()

  if (!error) return fallbackSummary
  if (isModelPriceError) return modelPriceSummary

  const firstLine = getFirstErrorLine(error) ?? error
  return truncateFailureSummary(normalizeInlineError(firstLine))
}

function getTestTableColumnClass(columnId: string) {
  switch (columnId) {
    case 'select':
      return 'w-10 min-w-10'
    case 'model':
      return 'w-auto min-w-48 whitespace-nowrap'
    case 'status':
      return 'w-28 min-w-28 whitespace-nowrap'
    case 'result':
      return 'w-80 min-w-80 max-w-80 whitespace-nowrap'
    case 'actions':
      return 'w-px whitespace-nowrap'
    default:
      return undefined
  }
}

export function ChannelTestDialog({
  open,
  onOpenChange,
}: ChannelTestDialogProps) {
  const { currentRow } = useChannels()
  const currentUser = useAuthStore((state) => state.auth.user)
  const canTestChannel = hasPermission(
    currentUser,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.OPERATE
  )

  if (!currentRow || !open || !canTestChannel) {
    return null
  }

  return (
    <ChannelTestDialogContent
      key={`${currentUser?.id}:${currentUser?.role}:${currentRow.id}:${currentRow.channel_info.key_entry_revision ?? 0}`}
      open={open}
      onOpenChange={onOpenChange}
      currentRow={currentRow}
    />
  )
}

function ChannelTestDialogContent({
  open,
  onOpenChange,
  currentRow,
}: ChannelTestDialogContentProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const currentChannelId = currentRow.id
  const batchStopRequestedRef = useRef(false)
  const diagnosticGenerationRef = useRef(0)
  const batchProgressToastIdRef = useRef<ReturnType<
    typeof toast.loading
  > | null>(null)
  // An identity change cancels all concurrent probes, not the preceding model.
  const testAbortRefs = useRef(new Set<AbortController>())
  // Bounded multi-Key paging: one page of allocations at a time, never the whole
  // list.
  const [keyPage, setKeyPage] = useState(1)
  const [selectedKeyPage, setSelectedKeyPage] = useState(1)
  // Off hides disabled allocations from the picker, so a whole page of
  // disabled keys cannot crowd out the testable ones. The dialog only opens for
  // operators, who cannot test a disabled Key anyway.
  const [showDisabledKeys, setShowDisabledKeys] = useState(true)
  const [loadedKeyPages, setLoadedKeyPages] = useState<
    Record<number, KeyStatus[]>
  >({})
  const [endpointType, setEndpointType] = useState('auto')
  const [isStreamTest, setIsStreamTest] = useState(true)
  const [selectedTestKey, setSelectedTestKey] = useState<KeyStatus | null>(null)
  const [testAllChannelModels, setTestAllChannelModels] = useState(false)
  const currentUser = useAuthStore((state) => state.auth.user)
  const canAddKeyModels =
    hasPermission(
      currentUser,
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.OPERATE
    ) &&
    hasPermission(
      currentUser,
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
    )
  const [searchTerm, setSearchTerm] = useState('')
  const [storedTestResults, setTestResults] = useState<
    Record<string, TestResult>
  >({})
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const [testingModels, setTestingModels] = useState<Set<string>>(
    () => new Set()
  )
  const [isBatchTesting, setIsBatchTesting] = useState(false)
  const [isBatchStopRequested, setIsBatchStopRequested] = useState(false)
  const [batchProgress, setBatchProgress] = useState<BatchProgress | null>(null)
  const [removedModels, setRemovedModels] = useState<Set<string>>(
    () => new Set()
  )
  const [isDeleteFailedDialogOpen, setIsDeleteFailedDialogOpen] =
    useState(false)
  const [isDeletingFailed, setIsDeletingFailed] = useState(false)
  const [testDetails, setTestDetails] = useState<TestDetailsState | null>(null)
  const [pagination, setPagination] = useState({
    pageIndex: 0,
    pageSize: 30,
  })
  const settings = useMemo(
    () => parseChannelSettings(currentRow.setting),
    [currentRow.setting]
  )
  const plugin = useTaskPluginOption(
    currentRow.type === CHANNEL_TYPE_TASK_PLUGIN
      ? settings?.task_plugin_key
      : undefined
  )
  const relayPaths = plugin?.relayPaths
  // The existing management endpoint also exposes the stable single-Key
  // allocation so diagnostics can honor its upstream restriction.
  const isMultiKeyChannel =
    currentRow.channel_info.is_multi_key &&
    currentRow.channel_info.multi_key_size > 0
  const requiresSingleKeyStatus =
    !isMultiKeyChannel && supportsChannelUpstreamPool(currentRow.type)
  const keyStatusQuery = useQuery({
    // The page is part of the key, so moving between pages never serves one
    // page's allocations for another.
    queryKey: isMultiKeyChannel
      ? channelsQueryKeys.multiKeyStatusPage(
          currentChannelId,
          keyPage,
          KEY_PAGE_SIZE,
          showDisabledKeys
        )
      : channelsQueryKeys.multiKeyStatus(currentChannelId),
    queryFn: async ({ signal }) =>
      requireServerSuccess(
        await getMultiKeyStatus(
          currentChannelId,
          isMultiKeyChannel ? keyPage : 1,
          isMultiKeyChannel
            ? KEY_PAGE_SIZE
            : Math.max(1, currentRow.channel_info.multi_key_size),
          isMultiKeyChannel && !showDisabledKeys ? 1 : undefined,
          signal
        )
      ),
    enabled:
      open &&
      (isMultiKeyChannel || supportsChannelUpstreamPool(currentRow.type)),
    staleTime: 30_000,
  })
  const channelKeys = useMemo(() => {
    const keys = keyStatusQuery.data?.data?.keys ?? []
    if (showDisabledKeys) return keys
    return keys.filter((key) => key.status === 1)
  }, [keyStatusQuery.data, showDisabledKeys])
  useEffect(() => {
    if (!isMultiKeyChannel || !keyStatusQuery.data?.data) return
    setLoadedKeyPages((previous) => ({ ...previous, [keyPage]: channelKeys }))
  }, [isMultiKeyChannel, keyPage, keyStatusQuery.data?.data, channelKeys])
  const keyTotalCount =
    keyStatusQuery.data?.data?.total ?? currentRow.channel_info.multi_key_size
  const keyTotalPages = isMultiKeyChannel
    ? Math.max(
        keyPage,
        keyStatusQuery.data?.data?.total_pages ??
          Math.ceil(keyTotalCount / KEY_PAGE_SIZE)
      )
    : 1
  // Only the displayed page and its retained selection enter the dropdown.
  const selectedKeyValue = selectedTestKey
    ? `${selectedTestKey.id}:${selectedTestKey.rev}:${selectedTestKey.index}`
    : AUTO_TEST_KEY
  // Keep the allocation snapshot, not its mutable position in the key list.
  // A reordered/revised/deleted allocation requires an explicit new selection;
  // being absent from another loaded page is not a deletion.
  const selectedPageKeys =
    keyPage === selectedKeyPage && keyStatusQuery.isSuccess
      ? channelKeys
      : loadedKeyPages[selectedKeyPage]
  const retainedSelectedKey =
    channelKeys.find((key) => key.id === selectedTestKey?.id) ??
    selectedPageKeys?.find((key) => key.id === selectedTestKey?.id)
  const selectedKey =
    retainedSelectedKey &&
    retainedSelectedKey.rev === selectedTestKey?.rev &&
    retainedSelectedKey.index === selectedTestKey?.index
      ? retainedSelectedKey
      : (selectedTestKey ?? undefined)
  const selectedKeyStale =
    selectedTestKey !== null &&
    (!selectedTestKey.id ||
      (selectedPageKeys !== undefined && !retainedSelectedKey) ||
      (retainedSelectedKey !== undefined &&
        (retainedSelectedKey.rev !== selectedTestKey.rev ||
          retainedSelectedKey.index !== selectedTestKey.index)))
  const selectedKeyUnavailable = selectedKeyStale
  const visibleKeys = useMemo(() => {
    if (
      selectedTestKey &&
      !selectedKeyStale &&
      !channelKeys.some((key) => key.id === selectedTestKey.id)
    ) {
      return [...channelKeys, selectedTestKey]
    }
    return channelKeys
  }, [channelKeys, selectedKeyStale, selectedTestKey])
  const singleKeyUnavailable =
    requiresSingleKeyStatus &&
    (!keyStatusQuery.isSuccess || channelKeys.length !== 1)
  const keySelectItems = useMemo(
    () => [
      { value: AUTO_TEST_KEY, label: t('Auto (by tested model)') },
      ...(selectedKeyUnavailable
        ? [
            {
              value: selectedKeyValue,
              label: t(KEY_CONFIGURATION_CHANGED),
              disabled: true,
            },
          ]
        : []),
      ...visibleKeys.map((key) => ({
        value: `${key.id}:${key.rev}:${key.index}`,
        label: keyMenuLabel(key, t),
        disabled:
          !key.id || !/^[1-9]\d*$/.test(key.id) || !key.rev || key.rev < 1,
      })),
    ],
    [selectedKeyUnavailable, selectedKeyValue, t, visibleKeys]
  )

  const addKeyModel = useMutation({
    mutationFn: async (selection: { key: KeyStatus; model: string }) => {
      if (!canAddKeyModels || !selection.key.id || !selection.key.rev) {
        throw new Error(KEY_CONFIGURATION_CHANGED)
      }
      return requireServerSuccess(
        await setMultiKeyModels(
          currentChannelId,
          selection.key.index,
          [selection.model],
          selection.key.id,
          selection.key.rev,
          undefined,
          { addModels: true }
        )
      )
    },
    onSuccess: () => {
      toast.success(t('Key models saved'))
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.multiKeyStatus(currentChannelId),
      })
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.lists(),
      })
    },
    onError: (error) => {
      handleServerError(error, t('Operation failed'))
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.multiKeyStatus(currentChannelId),
      })
    },
  })
  const diagnosticKey = isMultiKeyChannel ? selectedKey : channelKeys[0]
  const selectedProtocol = diagnosticKey?.upstream_protocol || 'inherit'
  const endpointSelectItems = useMemo(
    () =>
      endpointTypeOptions
        .filter((option) => {
          if (relayPaths && option.path && !relayPaths.includes(option.path)) {
            return false
          }
          return supportsChannelDiagnosticEndpoint(
            currentRow.type,
            settings,
            selectedProtocol,
            option.value
          )
        })
        .map((option) => ({ value: option.value, label: t(option.label) })),
    [currentRow.type, settings, selectedProtocol, relayPaths, t]
  )
  const effectiveEndpointType = endpointSelectItems.some(
    (option) => option.value === endpointType
  )
    ? endpointType
    : (endpointSelectItems[0]?.value ?? 'auto')

  const dismissBatchProgressToast = useCallback(() => {
    if (batchProgressToastIdRef.current === null) return

    toast.dismiss(batchProgressToastIdRef.current)
    batchProgressToastIdRef.current = null
  }, [])

  useEffect(() => {
    if (!batchProgress) {
      dismissBatchProgressToast()
      return
    }

    const title = isBatchStopRequested
      ? t('Stopping batch test...')
      : t('Batch testing models...')
    const completedText = t('{{completed}}/{{total}} completed', {
      completed: batchProgress.completed,
      total: batchProgress.total,
    })
    const resultText = t('{{success}} succeeded, {{failed}} failed', {
      success: batchProgress.success,
      failed: batchProgress.failed,
    })

    batchProgressToastIdRef.current = toast.loading(title, {
      id: batchProgressToastIdRef.current ?? undefined,
      description: `${completedText} · ${resultText}`,
    })
  }, [batchProgress, dismissBatchProgressToast, isBatchStopRequested, t])

  useEffect(() => dismissBatchProgressToast, [dismissBatchProgressToast])

  const resetState = useCallback(() => {
    diagnosticGenerationRef.current += 1
    for (const controller of testAbortRefs.current) controller.abort()
    testAbortRefs.current.clear()
    batchStopRequestedRef.current = true
    setEndpointType('auto')
    setIsStreamTest(true)
    setSelectedTestKey(null)
    setSelectedKeyPage(1)
    setLoadedKeyPages({})
    setKeyPage(1)
    setTestAllChannelModels(false)
    setSearchTerm('')
    setTestResults({})
    setRowSelection({})
    setTestingModels(() => new Set())
    setIsBatchTesting(false)
    setIsBatchStopRequested(false)
    setBatchProgress(null)
    setRemovedModels(() => new Set())
    setIsDeleteFailedDialogOpen(false)
    setIsDeletingFailed(false)
    setTestDetails(null)
    setPagination({ pageIndex: 0, pageSize: 30 })
  }, [])

  const streamDisabled = STREAM_INCOMPATIBLE_ENDPOINTS.has(
    effectiveEndpointType
  )
  const effectiveStreamTest = !streamDisabled && isStreamTest
  const diagnosticIdentity = useMemo(
    () =>
      JSON.stringify([
        currentChannelId,
        currentUser?.id,
        currentUser?.role,
        canAddKeyModels,
        currentRow.channel_info.key_entry_revision,
        currentRow.models,
        currentRow.model_mapping,
        currentRow.setting,
        channelKeys.map((key) => [key.id, key.rev, key.index]),
        keyPage,
        keyStatusQuery.data?.data?.revision ?? null,
        selectedKeyValue,
        selectedKeyStale,
        effectiveEndpointType,
        effectiveStreamTest,
        testAllChannelModels,
      ]),
    [
      currentChannelId,
      currentUser?.id,
      currentUser?.role,
      canAddKeyModels,
      currentRow.channel_info.key_entry_revision,
      currentRow.models,
      currentRow.model_mapping,
      currentRow.setting,
      channelKeys,
      keyPage,
      keyStatusQuery.data?.data?.revision,
      selectedKeyValue,
      selectedKeyStale,
      effectiveEndpointType,
      effectiveStreamTest,
      testAllChannelModels,
    ]
  )
  const diagnosticIdentityRef = useRef(diagnosticIdentity)
  diagnosticIdentityRef.current = diagnosticIdentity
  const testResults = useMemo(
    () =>
      Object.fromEntries(
        Object.entries(storedTestResults).filter(
          ([, result]) => result.identity === diagnosticIdentity
        )
      ),
    [storedTestResults, diagnosticIdentity]
  )
  const visibleTestDetails =
    testDetails && testResults[testDetails.model] === testDetails.result
      ? testDetails
      : null

  useEffect(() => {
    const generation = ++diagnosticGenerationRef.current
    for (const controller of testAbortRefs.current) controller.abort()
    testAbortRefs.current.clear()
    setTestResults({})
    setTestDetails(null)
    setIsDeleteFailedDialogOpen(false)
    setTestingModels(() => new Set())
    setIsBatchTesting(false)
    setIsBatchStopRequested(false)
    setBatchProgress(null)
    batchStopRequestedRef.current = true
    return () => {
      if (diagnosticGenerationRef.current !== generation) return
      diagnosticGenerationRef.current += 1
      batchStopRequestedRef.current = true
    }
  }, [diagnosticIdentity])

  useEffect(() => {
    const controllers = testAbortRefs.current
    return () => {
      for (const controller of controllers) controller.abort()
      controllers.clear()
    }
  }, [])

  const handleEndpointTypeChange = useCallback((value: string | null) => {
    if (value === null) return

    diagnosticGenerationRef.current += 1
    setEndpointType(value)
    if (STREAM_INCOMPATIBLE_ENDPOINTS.has(value)) {
      setIsStreamTest(false)
    }
  }, [])

  // Retain the source page for the pre-test fence while browsing other Keys.
  const selectKey = useCallback(
    (selected: KeyStatus | null) => {
      setSelectedTestKey(selected ? { ...selected } : null)
      if (selected && channelKeys.some((key) => key.id === selected.id)) {
        setSelectedKeyPage(keyPage)
      }
    },
    [channelKeys, keyPage]
  )

  const handleKeyChange = useCallback(
    (value: string | null) => {
      if (value === null) return
      // Keep the current selection available beside the displayed page; an
      // unknown value is refused instead of guessed.
      const key = visibleKeys.find(
        (item) => `${item.id}:${item.rev}:${item.index}` === value
      )
      let selected: KeyStatus | null = null
      if (value !== AUTO_TEST_KEY) {
        if (!key?.id || !/^[1-9]\d*$/.test(key.id) || !key.rev || key.rev < 1) {
          return
        }
        selected = key
      }
      diagnosticGenerationRef.current += 1
      // One Key's all-models override never carries over to another identity.
      setTestAllChannelModels(false)
      selectKey(selected)
      setTestResults({})
      setTestDetails(null)
      setIsDeleteFailedDialogOpen(false)
      setRowSelection({})
      setPagination((prev) =>
        prev.pageIndex === 0 ? prev : { ...prev, pageIndex: 0 }
      )
    },
    [selectKey, visibleKeys]
  )

  const handleKeyPageChange = useCallback(
    (nextPage: number) => {
      if (nextPage < 1 || nextPage > keyTotalPages || nextPage === keyPage) {
        return
      }
      // Another page is another list of candidates, not another identity of the
      // selected one; results are cleared and the selection is retained.
      diagnosticGenerationRef.current += 1
      setLoadedKeyPages({})
      setKeyPage(nextPage)
      setTestResults({})
      setTestDetails(null)
      setIsDeleteFailedDialogOpen(false)
    },
    [keyPage, keyTotalPages]
  )

  const handleShowDisabledKeysChange = useCallback((checked: boolean) => {
    setShowDisabledKeys(checked)
    // Another filtered list starts at its first page; keeping a page number
    // from the unfiltered list can point past its end.
    setLoadedKeyPages({})
    setKeyPage(1)
    setSelectedKeyPage(1)
    setSelectedTestKey((current) =>
      !checked && current && current.status !== 1 ? null : current
    )
  }, [])

  const handleSearchTermChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      setSearchTerm(event.target.value)
      setPagination((prev) =>
        prev.pageIndex === 0 ? prev : { ...prev, pageIndex: 0 }
      )
    },
    []
  )

  const modelsValue = currentRow.models
  const defaultTestModel = currentRow.test_model?.trim()

  const baseModels = useMemo(() => {
    if (!modelsValue) return []
    return modelsValue
      .split(',')
      .map((model) => model.trim())
      .filter(Boolean)
  }, [modelsValue])

  const models = useMemo(
    () => baseModels.filter((model) => !removedModels.has(model)),
    [baseModels, removedModels]
  )

  const availableModels = useMemo(() => {
    if (singleKeyUnavailable || endpointSelectItems.length === 0) return []
    if (selectedTestKey === null) return models
    if (!selectedKey) return []
    if (selectedKeyStale) return []
    // The administrator's scope override still requires an admitted Key and a
    // compatible endpoint before including every configured channel model.
    if (testAllChannelModels) return models
    const keyModels = selectedKey.models?.length ? selectedKey.models : models
    return keyModels.filter(
      (model) => !removedModels.has(model) && keyServesModel(selectedKey, model)
    )
  }, [
    models,
    removedModels,
    selectedKey,
    selectedKeyStale,
    selectedTestKey,
    testAllChannelModels,
    singleKeyUnavailable,
    endpointSelectItems.length,
  ])

  const successModels = useMemo(
    () =>
      availableModels.filter(
        (model) => testResults[model]?.status === 'success'
      ),
    [availableModels, testResults]
  )

  const failedModels = useMemo(
    () =>
      availableModels.filter((model) => testResults[model]?.status === 'error'),
    [availableModels, testResults]
  )

  const filteredModels = useMemo(() => {
    if (!searchTerm) return availableModels
    const keyword = searchTerm.toLowerCase()
    return availableModels.filter((model) =>
      model.toLowerCase().includes(keyword)
    )
  }, [availableModels, searchTerm])

  const tableData = useMemo<ModelRow[]>(
    () => filteredModels.map((model) => ({ model })),
    [filteredModels]
  )

  const markModelTesting = useCallback((key: string, isTesting: boolean) => {
    setTestingModels((prev) => {
      const next = new Set(prev)
      if (isTesting) {
        next.add(key)
      } else {
        next.delete(key)
      }
      return next
    })
  }, [])

  const updateTestResult = useCallback(
    (key: string, result: TestResult, generation: number) => {
      if (
        generation !== diagnosticGenerationRef.current ||
        diagnosticIdentityRef.current !== diagnosticIdentity
      ) {
        return
      }
      setTestResults((prev) => ({
        ...prev,
        [key]: { ...result, identity: diagnosticIdentity },
      }))
    },
    [diagnosticIdentity]
  )

  const updateChannelTestCache = useCallback(
    (patch?: ChannelTestCachePatch) => {
      if (!patch) return

      queryClient.setQueriesData<ChannelListCache>(
        { queryKey: channelsQueryKeys.lists() },
        (oldData) => {
          const data = oldData?.data
          if (!oldData || !data?.items.length) return oldData

          let changed = false
          const nextItems = data.items.map((channel) => {
            if (channel.id !== currentChannelId) return channel

            changed = true
            return {
              ...channel,
              response_time: patch.responseTime,
              test_time: patch.testTime,
            }
          })

          if (!changed) return oldData

          return {
            ...oldData,
            data: {
              ...data,
              items: nextItems,
            },
          }
        }
      )
    },
    [currentChannelId, queryClient]
  )

  const refreshChannelLists = useCallback(
    (patch?: ChannelTestCachePatch) => {
      updateChannelTestCache(patch)
      void queryClient
        .invalidateQueries({ queryKey: channelsQueryKeys.lists() })
        .then(() => updateChannelTestCache(patch))
        .catch(() => undefined)
    },
    [queryClient, updateChannelTestCache]
  )

  const testSingleModel = useCallback(
    async (
      model: string,
      silent = false,
      refreshList = true,
      generation = diagnosticGenerationRef.current
    ): Promise<TestResult | undefined> => {
      if (
        !currentRow ||
        generation !== diagnosticGenerationRef.current ||
        diagnosticIdentityRef.current !== diagnosticIdentity ||
        singleKeyUnavailable ||
        endpointSelectItems.length === 0
      ) {
        return
      }
      if (
        selectedTestKey !== null &&
        (selectedKeyStale ||
          !selectedKey ||
          (!testAllChannelModels && !keyServesModel(selectedKey, model)))
      ) {
        return
      }

      const controller = new AbortController()
      testAbortRefs.current.add(controller)
      markModelTesting(model, true)
      updateTestResult(model, { status: 'testing' }, generation)
      let finalResult: TestResult | undefined
      // The selected allocation owns its page. Re-read only that page before the
      // request so a Key changed elsewhere cannot be tested under a stale
      // revision; nothing about its scope is inferred from another page.
      const fencePage = selectedKeyPage
      const testedKey = selectedTestKey

      try {
        if (testedKey?.id) {
          const cached = loadedKeyPages[fencePage]
          if (!cached) {
            const refreshed = requireServerSuccess(
              await getMultiKeyStatus(
                currentChannelId,
                fencePage,
                KEY_PAGE_SIZE,
                undefined,
                controller.signal
              )
            )
            if (
              controller.signal.aborted ||
              generation !== diagnosticGenerationRef.current ||
              diagnosticIdentityRef.current !== diagnosticIdentity
            ) {
              return
            }
            const keys = refreshed.data?.keys ?? []
            setLoadedKeyPages((previous) => ({
              ...previous,
              [fencePage]: keys,
            }))
            const freshKey = keys.find((key) => key.id === testedKey.id)
            if (
              !freshKey ||
              freshKey.rev !== testedKey.rev ||
              freshKey.index !== testedKey.index
            ) {
              return
            }
          }
        }
        if (
          controller.signal.aborted ||
          generation !== diagnosticGenerationRef.current ||
          diagnosticIdentityRef.current !== diagnosticIdentity
        ) {
          return
        }
        await handleTestChannel(
          currentRow.id,
          {
            channelName: currentRow.name,
            testModel: model,
            endpointType:
              effectiveEndpointType === 'auto'
                ? undefined
                : effectiveEndpointType,
            stream: effectiveStreamTest || undefined,
            keyIndex: testedKey?.index,
            keyEntryId: testedKey?.id,
            expectedRev: testedKey?.rev,
            modelScope: testedKey && testAllChannelModels ? 'all' : undefined,
            silent,
            signal: controller.signal,
          },
          (success, responseTime, error, errorCode, diagnostic) => {
            if (
              generation !== diagnosticGenerationRef.current ||
              diagnosticIdentityRef.current !== diagnosticIdentity
            ) {
              return
            }
            const completedAt = Date.now()
            finalResult = {
              status: success ? 'success' : 'error',
              responseTime,
              completedAt,
              error,
              errorCode,
              ...diagnostic,
              keyEntryId: testedKey?.id,
              keyRevision: testedKey?.rev,
              outOfScope:
                !!selectedKey &&
                testAllChannelModels &&
                !keyServesModel(selectedKey, model),
            }
            updateTestResult(model, finalResult, generation)
          }
        )
      } catch {
        if (
          generation === diagnosticGenerationRef.current &&
          diagnosticIdentityRef.current === diagnosticIdentity
        ) {
          finalResult = {
            status: 'error',
            completedAt: Date.now(),
            error: t('Test failed'),
          }
          updateTestResult(model, finalResult, generation)
        }
      } finally {
        testAbortRefs.current.delete(controller)
        if (
          generation === diagnosticGenerationRef.current &&
          diagnosticIdentityRef.current === diagnosticIdentity
        ) {
          markModelTesting(model, false)
          if (refreshList) {
            refreshChannelLists(
              createChannelTestCachePatch(
                finalResult?.responseTime,
                finalResult?.completedAt
              )
            )
          }
        }
      }
      return finalResult
    },
    [
      currentRow,
      currentChannelId,
      selectedKeyPage,
      loadedKeyPages,
      selectedKey,
      selectedKeyStale,
      selectedTestKey,
      testAllChannelModels,
      singleKeyUnavailable,
      endpointSelectItems.length,
      effectiveEndpointType,
      effectiveStreamTest,
      markModelTesting,
      refreshChannelLists,
      t,
      updateTestResult,
      diagnosticIdentity,
    ]
  )

  const handleStopBatchTest = useCallback(() => {
    if (!isBatchTesting || isBatchStopRequested) return

    batchStopRequestedRef.current = true
    setIsBatchStopRequested(true)
  }, [isBatchStopRequested, isBatchTesting])

  const batchCandidateModels = filteredModels

  const handleBatchTest = useCallback(
    async (modelsToTest: string[]) => {
      const uniqueModels = [
        ...new Set(
          modelsToTest
            .map((model) => model.trim())
            .filter((model) => batchCandidateModels.includes(model))
        ),
      ]
      if (
        !uniqueModels.length ||
        diagnosticIdentityRef.current !== diagnosticIdentity
      ) {
        return
      }

      const generation = diagnosticGenerationRef.current
      batchStopRequestedRef.current = false
      setIsBatchTesting(true)
      setIsBatchStopRequested(false)
      setBatchProgress({
        total: uniqueModels.length,
        completed: 0,
        success: 0,
        failed: 0,
      })

      let resultPatch: ChannelTestCachePatch | undefined
      const results: TestResult[] = []
      let completedCount = 0
      let successCount = 0
      let failedCount = 0

      try {
        const recordBatchResult = (result: TestResult) => {
          results.push(result)
          completedCount += 1
          if (result.status === 'success') {
            successCount += 1
          }
          failedCount = completedCount - successCount

          setBatchProgress({
            total: uniqueModels.length,
            completed: completedCount,
            success: successCount,
            failed: failedCount,
          })
        }

        for (
          let startIndex = 0;
          startIndex < uniqueModels.length;
          startIndex += BATCH_TEST_CONCURRENCY
        ) {
          if (
            batchStopRequestedRef.current ||
            generation !== diagnosticGenerationRef.current ||
            diagnosticIdentityRef.current !== diagnosticIdentity
          ) {
            break
          }

          const batch = uniqueModels.slice(
            startIndex,
            startIndex + BATCH_TEST_CONCURRENCY
          )
          const batchPromises = batch.map(async (modelName) => {
            const result = await testSingleModel(
              modelName,
              true,
              false,
              generation
            )
            if (
              !result ||
              generation !== diagnosticGenerationRef.current ||
              diagnosticIdentityRef.current !== diagnosticIdentity
            ) {
              return
            }
            recordBatchResult(result)
            return result
          })

          await Promise.allSettled(batchPromises)

          if (
            batchStopRequestedRef.current ||
            generation !== diagnosticGenerationRef.current ||
            diagnosticIdentityRef.current !== diagnosticIdentity ||
            startIndex + BATCH_TEST_CONCURRENCY >= uniqueModels.length
          ) {
            break
          }

          await sleep(BATCH_TEST_DELAY_MS)
        }

        if (
          generation !== diagnosticGenerationRef.current ||
          diagnosticIdentityRef.current !== diagnosticIdentity
        ) {
          return
        }
        resultPatch = getLatestChannelTestCachePatch(results)
        const stopped =
          batchStopRequestedRef.current && completedCount < uniqueModels.length

        dismissBatchProgressToast()
        if (stopped) {
          toast.info(
            t(
              'Batch test stopped: {{completed}}/{{total}} completed, {{success}} succeeded, {{failed}} failed',
              {
                completed: completedCount,
                total: uniqueModels.length,
                success: successCount,
                failed: failedCount,
              }
            )
          )
        } else if (failedCount > 0) {
          toast.error(
            t(
              'Batch test completed: {{success}} succeeded, {{failed}} failed',
              {
                success: successCount,
                failed: failedCount,
              }
            )
          )
        } else {
          toast.success(
            t('Batch test completed: {{count}} succeeded', {
              count: successCount,
            })
          )
        }
      } finally {
        const currentGeneration =
          generation === diagnosticGenerationRef.current &&
          diagnosticIdentityRef.current === diagnosticIdentity
        if (currentGeneration) {
          batchStopRequestedRef.current = false
          setIsBatchTesting(false)
          setIsBatchStopRequested(false)
          setBatchProgress(null)
          setRowSelection({})
          refreshChannelLists(resultPatch)
        }
      }
    },
    [
      batchCandidateModels,
      dismissBatchProgressToast,
      refreshChannelLists,
      t,
      testSingleModel,
      diagnosticIdentity,
    ]
  )

  const handleSelectSuccessfulModels = useCallback(() => {
    setRowSelection(() => {
      const next: RowSelectionState = {}
      for (const model of successModels) {
        next[model] = true
      }
      return next
    })
  }, [successModels])

  const handleDeleteFailedModels = useCallback(async () => {
    const failed = failedModels
    if (!failed.length) {
      setIsDeleteFailedDialogOpen(false)
      return
    }

    const failedSet = new Set(failed)
    const remaining = models.filter((model) => !failedSet.has(model))

    setIsDeletingFailed(true)
    try {
      const response = await updateChannel(currentRow.id, {
        models: remaining.join(','),
      })
      if (response.success) {
        setRemovedModels((prev) => {
          const next = new Set(prev)
          for (const model of failed) next.add(model)
          return next
        })
        setTestResults((prev) => {
          const next = { ...prev }
          for (const model of failed) delete next[model]
          return next
        })
        setRowSelection((prev) => {
          const next = { ...prev }
          for (const model of failed) delete next[model]
          return next
        })
        toast.success(
          t('Deleted {{count}} failed models', { count: failed.length })
        )
        refreshChannelLists()
        setIsDeleteFailedDialogOpen(false)
      } else {
        handleServerError(response, t('Failed to delete failed models'))
      }
    } catch (error: unknown) {
      handleServerError(error, t('Failed to delete failed models'))
    } finally {
      setIsDeletingFailed(false)
    }
  }, [currentRow.id, failedModels, models, refreshChannelLists, t])

  const handleClose = useCallback(() => {
    resetState()
    onOpenChange(false)
  }, [onOpenChange, resetState])

  const handleDialogOpenChange = useCallback(
    (nextOpen: boolean) => {
      if (!nextOpen) {
        handleClose()
      }
    },
    [handleClose]
  )

  const isAnyTesting =
    testingModels.size > 0 || isBatchTesting || addKeyModel.isPending
  const isFilteringModels = searchTerm.trim().length > 0
  const testedModelCount = batchCandidateModels.length
  const testAllButtonLabel = isFilteringModels
    ? t('Test {{count}} matching models', { count: testedModelCount })
    : t('Test all {{count}} models', { count: testedModelCount })

  const columns = useMemo<ColumnDef<ModelRow>[]>(
    () => [
      {
        id: 'select',
        header: ({ table }) => (
          <Checkbox
            checked={table.getIsAllRowsSelected()}
            indeterminate={
              table.getIsSomeRowsSelected() && !table.getIsAllRowsSelected()
            }
            onCheckedChange={(value) => table.toggleAllRowsSelected(!!value)}
            aria-label={t('Select all models')}
          />
        ),
        cell: ({ row }) => (
          <Checkbox
            checked={row.getIsSelected()}
            onCheckedChange={(value) => row.toggleSelected(!!value)}
            aria-label={t('Select model {{model}}', {
              model: row.original.model,
            })}
          />
        ),
        enableSorting: false,
        enableHiding: false,
        size: 40,
      },
      {
        accessorKey: 'model',
        header: t('Model'),
        cell: ({ row }) => {
          const model = row.original.model
          const isDefault = defaultTestModel === model

          return (
            <div className='flex w-max items-center gap-2 whitespace-nowrap'>
              <span className='font-medium whitespace-nowrap' title={model}>
                {model}
              </span>
              {isDefault && (
                <StatusBadge
                  label={t('Default')}
                  variant='info'
                  size='sm'
                  copyable={false}
                />
              )}
            </div>
          )
        },
      },
      {
        id: 'status',
        header: t('Status'),
        cell: ({ row }) => {
          const model = row.original.model
          const result = testResults[model]
          return <TestStatusCell result={result} />
        },
        enableSorting: false,
        size: 112,
      },
      {
        id: 'result',
        header: t('Result'),
        cell: ({ row }) => {
          const model = row.original.model
          const result = testResults[model]
          return (
            <TestResultCell
              result={result}
              model={model}
              onOpenDetails={setTestDetails}
            />
          )
        },
        enableSorting: false,
        size: 320,
      },
      {
        id: 'actions',
        header: t('Actions'),
        cell: ({ row }) => {
          const model = row.original.model
          const isTestingModel = testingModels.has(model)

          return (
            <div className='flex items-center gap-1'>
              {canAddKeyModels &&
                selectedKey &&
                testResults[model]?.status === 'success' &&
                testResults[model]?.outOfScope &&
                testResults[model]?.keyEntryId === selectedKey.id &&
                testResults[model]?.keyRevision === selectedKey.rev &&
                !keyServesModel(selectedKey, model) && (
                  <Button
                    variant='outline'
                    size='sm'
                    disabled={isAnyTesting}
                    onClick={() =>
                      addKeyModel.mutate({ key: { ...selectedKey }, model })
                    }
                  >
                    {t('Add to key')}
                  </Button>
                )}
              <Tooltip>
                <TooltipTrigger
                  render={
                    <Button
                      variant='ghost'
                      size='icon-sm'
                      onClick={() => testSingleModel(model)}
                      disabled={
                        isTestingModel ||
                        isBatchTesting ||
                        addKeyModel.isPending
                      }
                      aria-label={t('Test Connection')}
                    />
                  }
                >
                  {isTestingModel ? (
                    <Loader2 className='size-4 animate-spin' />
                  ) : (
                    <Gauge className='size-4' />
                  )}
                </TooltipTrigger>
                <TooltipContent>{t('Test Connection')}</TooltipContent>
              </Tooltip>
            </div>
          )
        },
        enableSorting: false,
      },
    ],
    [
      defaultTestModel,
      isBatchTesting,
      isAnyTesting,
      addKeyModel,
      canAddKeyModels,
      selectedKey,
      t,
      testResults,
      testingModels,
      testSingleModel,
    ]
  )

  const { table } = useDataTable({
    data: tableData,
    columns,
    rowSelection,
    pagination,
    enableRowSelection: true,
    getRowId: (row) => row.model,
    onRowSelectionChange: setRowSelection,
    onPaginationChange: setPagination,
    withFilteredRowModel: false,
    withSortedRowModel: false,
    withFacetedRowModel: false,
  })

  return (
    <>
      <Dialog
        open={open}
        onOpenChange={handleDialogOpenChange}
        title={
          <span className='inline-flex max-w-full min-w-0 items-center gap-1.5'>
            <span className='shrink-0'>{t('Test Channel Connection')}:</span>
            <span className='min-w-0 truncate'>{currentRow.name}</span>
          </span>
        }
        contentClassName='h-[min(90dvh,var(--dialog-available-height))] min-h-0 gap-2 overflow-hidden sm:max-w-4xl [@media(max-height:600px)]:gap-1 [@media(max-height:600px)]:p-2 [&>div.overscroll-contain]:flex-1 [&>div.overscroll-contain]:overflow-hidden'
        bodyClassName='flex h-full min-h-0 flex-col overflow-hidden'
        footerClassName='py-2 sm:py-2'
        footer={
          <Button variant='outline' onClick={handleClose}>
            {t('Close')}
          </Button>
        }
      >
        <div className='flex min-h-0 flex-1 flex-col gap-2'>
          {selectedTestKey && (
            <div className='flex shrink-0 items-center gap-2'>
              <Switch
                id='test-all-channel-models'
                checked={testAllChannelModels}
                disabled={isAnyTesting || selectedKeyUnavailable}
                onCheckedChange={(checked) => {
                  diagnosticGenerationRef.current += 1
                  setTestAllChannelModels(checked)
                  setTestResults({})
                  setRowSelection({})
                  setTestDetails(null)
                  setIsDeleteFailedDialogOpen(false)
                  setPagination((previous) => ({ ...previous, pageIndex: 0 }))
                }}
              />
              <Label htmlFor='test-all-channel-models'>
                {t('All channel models')}
              </Label>
            </div>
          )}
          {requiresSingleKeyStatus && keyStatusQuery.isPending && (
            <LoadingState inline size='sm' message={t('Loading...')} />
          )}
          {requiresSingleKeyStatus &&
            !keyStatusQuery.isPending &&
            singleKeyUnavailable && (
              <ErrorState
                className='min-h-0 py-3'
                title={t('Failed to load key status')}
                onRetry={() => void keyStatusQuery.refetch()}
              />
            )}
          {!singleKeyUnavailable && endpointSelectItems.length === 0 && (
            <p role='status'>
              {t(
                'This channel does not support a compatible upstream endpoint for this request'
              )}
            </p>
          )}
          <div className='flex shrink-0 flex-wrap items-center gap-2'>
            {isMultiKeyChannel && (
              <div className='min-w-0 flex-1'>
                <Label htmlFor='test-key' className='sr-only'>
                  {t('Tested key')}
                </Label>
                <Combobox
                  options={keySelectItems}
                  value={selectedKeyValue}
                  onValueChange={handleKeyChange}
                  disabled={isAnyTesting}
                  id='test-key'
                  className='w-full min-w-0'
                  placeholder={t('Auto (by tested model)')}
                />
                <div className='mt-1 flex items-center gap-2'>
                  <Switch
                    id='show-disabled-keys'
                    checked={showDisabledKeys}
                    disabled={isAnyTesting}
                    onCheckedChange={handleShowDisabledKeysChange}
                  />
                  <Label htmlFor='show-disabled-keys' className='text-xs'>
                    {t('Show disabled keys')}
                  </Label>
                </div>
                {keyTotalPages > 1 && (
                  <nav
                    aria-label={t('Page')}
                    className='text-muted-foreground mt-1 flex items-center justify-between gap-2 text-xs'
                  >
                    <Button
                      variant='outline'
                      size='icon-sm'
                      aria-label={t('Go to previous page')}
                      onClick={() => handleKeyPageChange(keyPage - 1)}
                      disabled={isAnyTesting || keyPage <= 1}
                    >
                      <ChevronLeft aria-hidden='true' />
                    </Button>
                    <span className='tabular-nums' aria-live='polite'>
                      {t('Page {{page}} of {{total}}', {
                        page: keyPage,
                        total: keyTotalPages,
                      })}
                    </span>
                    <Button
                      variant='outline'
                      size='icon-sm'
                      aria-label={t('Go to next page')}
                      onClick={() => handleKeyPageChange(keyPage + 1)}
                      disabled={isAnyTesting || keyPage >= keyTotalPages}
                    >
                      <ChevronRight aria-hidden='true' />
                    </Button>
                  </nav>
                )}
              </div>
            )}
            <Input
              placeholder={t('Filter models...')}
              value={searchTerm}
              onChange={handleSearchTermChange}
              className='min-w-0 flex-1'
            />
            <Popover>
              <PopoverTrigger
                render={
                  <Button
                    variant='outline'
                    size='icon-sm'
                    aria-label={t('Settings')}
                  />
                }
              >
                <Settings />
              </PopoverTrigger>
              <PopoverContent
                align='end'
                className='w-80 max-w-[calc(100vw-2rem)] gap-3'
              >
                <div className='grid gap-2'>
                  <Label htmlFor='endpoint-type'>{t('Endpoint Type')}</Label>
                  <Combobox
                    options={endpointSelectItems}
                    value={effectiveEndpointType}
                    disabled={isAnyTesting}
                    onValueChange={handleEndpointTypeChange}
                    id='endpoint-type'
                    className='w-full min-w-0'
                    placeholder={t('Auto detect (default)')}
                  />
                </div>
                <div className='flex items-center justify-between gap-2'>
                  <Label htmlFor='stream-toggle'>{t('Stream Mode')}</Label>
                  <Switch
                    id='stream-toggle'
                    checked={effectiveStreamTest}
                    onCheckedChange={setIsStreamTest}
                    disabled={streamDisabled || isAnyTesting}
                  />
                </div>
                {keyTotalPages > 1 && (
                  <p className='text-muted-foreground text-xs'>
                    {t('{{count}} keys on this page', {
                      count: channelKeys.length,
                      total: keyTotalCount,
                    })}
                  </p>
                )}
                {selectedKey && getKeyDisabledReason(selectedKey) && (
                  <p className='text-muted-foreground text-xs wrap-break-word'>
                    {t('Disabled Reason')}: {getKeyDisabledReason(selectedKey)}
                  </p>
                )}
              </PopoverContent>
            </Popover>
          </div>

          <div className='flex min-h-0 flex-1 flex-col gap-2'>
            <div className='flex shrink-0 flex-wrap items-center gap-2'>
              {isBatchTesting ? (
                <Button
                  variant='outline'
                  size='sm'
                  onClick={handleStopBatchTest}
                  disabled={isBatchStopRequested}
                >
                  {isBatchStopRequested ? t('Stopping...') : t('Stop testing')}
                </Button>
              ) : (
                <>
                  <Button
                    size='sm'
                    onClick={() => handleBatchTest(batchCandidateModels)}
                    disabled={isAnyTesting || batchCandidateModels.length === 0}
                  >
                    {testAllButtonLabel}
                  </Button>
                  {successModels.length > 0 && (
                    <Button
                      variant='outline'
                      size='icon-sm'
                      onClick={handleSelectSuccessfulModels}
                      aria-label={t('Select successful models ({{count}})', {
                        count: successModels.length,
                      })}
                    >
                      <CheckCircle2 />
                    </Button>
                  )}
                  {failedModels.length > 0 && (
                    <Button
                      variant='outline'
                      size='icon-sm'
                      onClick={() => setIsDeleteFailedDialogOpen(true)}
                      aria-label={t('Delete failed models ({{count}})', {
                        count: failedModels.length,
                      })}
                    >
                      <Trash2 />
                    </Button>
                  )}
                </>
              )}
            </div>

            <div className='flex min-h-0 flex-1 flex-col gap-2'>
              <DataTableView
                table={table}
                containerClassName='min-h-0 flex-1 rounded-md'
                containerProps={{
                  role: 'region',
                  'aria-label': t('Channel models'),
                }}
                tableContainerClassName='h-full min-h-0'
                tableHeaderClassName='[--table-header-bg:var(--popover)] [--table-header-hover:var(--popover)]'
                splitHeader
                splitHeaderScrollClassName='h-full'
                bodyContainerClassName='[scrollbar-gutter:stable]'
                tableClassName='w-max min-w-full table-auto'
                pinnedColumns={[
                  {
                    columnId: 'actions',
                    side: 'right',
                    cellClassName: 'bg-popover',
                  },
                ]}
                colgroup={
                  <colgroup>
                    <col className='w-10 min-w-10' />
                    <col className='w-auto' />
                    <col className='w-28' />
                    <col className='w-80' />
                    <col className='w-px' />
                  </colgroup>
                }
                getColumnClassName={(columnId) =>
                  getTestTableColumnClass(columnId)
                }
                emptyContent={
                  models.length
                    ? t('No models matched your search.')
                    : t('This channel has no configured models.')
                }
                emptyCellClassName='text-muted-foreground h-16 text-center text-sm'
              />

              <div className='shrink-0'>
                <DataTablePagination table={table} />
              </div>
            </div>

            <TestModelsBulkActions table={table} />
          </div>
        </div>
      </Dialog>
      <ConfirmDialog
        open={isDeleteFailedDialogOpen}
        onOpenChange={setIsDeleteFailedDialogOpen}
        title={t('Delete failed models')}
        desc={t(
          'This removes {{count}} failed models from this channel. This action cannot be undone.',
          { count: failedModels.length }
        )}
        destructive
        isLoading={isDeletingFailed}
        confirmText={t('Delete')}
        handleConfirm={handleDeleteFailedModels}
      />
      <TestDetailsSheet
        details={visibleTestDetails}
        onOpenChange={(sheetOpen) => {
          if (!sheetOpen) {
            setTestDetails(null)
          }
        }}
      />
    </>
  )
}

function TestStatusCell({ result }: { result?: TestResult }) {
  const { t } = useTranslation()

  if (!result || result.status === 'idle') {
    return (
      <StatusBadge label={t('Not tested')} variant='neutral' copyable={false} />
    )
  }

  if (result.status === 'testing') {
    return (
      <StatusBadge variant='info' copyable={false}>
        <Loader2 className='size-3.5 shrink-0 animate-spin' />
        <span className='min-w-0 truncate leading-normal'>
          {t('Testing...')}
        </span>
      </StatusBadge>
    )
  }

  if (result.status === 'success') {
    return (
      <StatusBadge label={t('Success')} variant='success' copyable={false} />
    )
  }

  return <StatusBadge label={t('Failed')} variant='danger' copyable={false} />
}

function getFirstLine(text: string) {
  return (
    text
      .split(/\r?\n/)
      .map((line) => line.trim())
      .find(Boolean) ?? ''
  )
}

/**
 * The provider's own failure text as it appears in the captured body. The
 * capture is already sanitised and bounded by the server; this only picks the
 * human-readable field out of the conventional OpenAI-style error envelope,
 * retaining the sanitised JSON when it has no message field.
 */
function getUpstreamBodyMessage(body: string) {
  const text = body.trim()
  if (!text.startsWith('{')) return getFirstLine(text)
  try {
    const parsed: unknown = JSON.parse(text)
    if (typeof parsed !== 'object' || parsed === null) return ''
    const record = parsed as Record<string, unknown>
    const error = record.error
    const candidates =
      typeof error === 'object' && error !== null
        ? [(error as Record<string, unknown>).message, record.message]
        : [record.message, record.error]
    for (const candidate of candidates) {
      if (typeof candidate === 'string' && candidate.trim()) {
        return getFirstLine(candidate)
      }
    }
    return normalizeInlineError(text)
  } catch {
    return getFirstLine(text)
  }
}

/**
 * One line of the response for the result column. Success shows the sanitised
 * response text; a failure shows the upstream's own error (the top-level R64
 * `upstream_error`) before the gateway's local explanation, because that is the
 * message an administrator needs to diagnose the channel.
 */
function getResponseSummaryLine(
  result: TestResult,
  failureSummary: string
): string {
  if (result.status !== 'error') {
    return normalizeInlineError(result.responseBody ?? '')
  }

  const upstream = result.upstreamError
  const upstreamText = upstream
    ? getFirstLine(upstream.message) ||
      getUpstreamBodyMessage(upstream.body) ||
      getUpstreamBodyMessage(result.responseBody ?? '')
    : getUpstreamBodyMessage(result.responseBody ?? '')
  return normalizeInlineError(upstreamText || failureSummary)
}

function TestResultCell({
  result,
  model,
  onOpenDetails,
}: {
  result?: TestResult
  model: string
  onOpenDetails: (details: TestDetailsState) => void
}) {
  const { t } = useTranslation()

  if (!result || result.status === 'idle') {
    return <span className='text-muted-foreground text-sm'>-</span>
  }

  if (result.status === 'testing') {
    return (
      <div className='text-muted-foreground flex min-w-0 items-center gap-2 text-sm'>
        <Loader2 className='size-4 shrink-0 animate-spin' />
        <span className='truncate'>{t('Testing...')}</span>
      </div>
    )
  }

  const isModelPriceError = result.errorCode === MODEL_PRICE_ERROR_CODE
  const keyFailureSummary = formatTestKeyFailureSummary(
    result.keyFailureReasons,
    t
  )
  const failureSummary = getFailureStatusDisplay({
    errorText: result.error,
    fallbackSummary: t('Test failed'),
    isModelPriceError,
    modelPriceSummary: t(
      'Model price is not configured. Please complete model pricing in settings.'
    ),
  })
  const summary = getResponseSummaryLine(
    result,
    keyFailureSummary || failureSummary
  )
  const responseTime =
    typeof result.responseTime === 'number'
      ? formatResponseTime(result.responseTime, t)
      : ''
  // R64 keeps the legacy `upstream_status`, but a response that only carries
  // `upstream_error.status` must still show the real HTTP code, never a
  // fabricated one.
  const displayStatus = hasUpstreamStatus(result.upstreamStatus)
    ? result.upstreamStatus
    : (result.upstreamError?.status ?? null)
  const keyLabel = formatTestKeyLabel(result, t)

  // The whole cell opens the existing details sheet: an overlay button covers
  // the cell interior so the pointer target is larger than the text, while the
  // contents stay non-interactive and the recovery action keeps its own clicks.
  return (
    <div className='relative flex min-w-0 items-center gap-2'>
      <Button
        variant='ghost'
        aria-haspopup='dialog'
        aria-label={`${t('Response details')}: ${model}`}
        title={summary}
        className='absolute inset-0 size-auto cursor-pointer rounded-none p-0 hover:bg-transparent dark:hover:bg-transparent'
        onClick={() => onOpenDetails({ model, result })}
      />
      <div className='pointer-events-none flex min-w-0 flex-1 items-center gap-2 text-xs'>
        {(hasUpstreamStatus(displayStatus) || result.status === 'error') && (
          <span className='shrink-0'>
            <UpstreamResponseStatus status={displayStatus} />
          </span>
        )}
        {responseTime && (
          <span className='text-muted-foreground shrink-0 tabular-nums'>
            {responseTime}
          </span>
        )}
        {keyLabel && (
          <span
            className='text-muted-foreground shrink-0'
            data-testid={`channel-test-key-${model}`}
          >
            {keyLabel}
          </span>
        )}
        <span
          className={cn(
            'min-w-0 flex-1 truncate',
            (result.status === 'error' || !summary) && 'text-muted-foreground'
          )}
          data-testid={`channel-test-result-${model}`}
        >
          {summary || '-'}
        </span>
      </div>
      {isModelPriceError && (
        <Button
          variant='outline'
          size='sm'
          className='relative h-6 shrink-0 px-1.5 text-xs'
          onClick={() =>
            window.open('/system-settings/billing/model-pricing', '_blank')
          }
        >
          <Settings className='mr-1 h-3 w-3 shrink-0' aria-hidden='true' />
          {t('Go to Settings')}
        </Button>
      )}
    </div>
  )
}

function hasUpstreamStatus(status?: number | null): status is number {
  return (
    typeof status === 'number' &&
    Number.isInteger(status) &&
    status >= 100 &&
    status <= 599
  )
}

function UpstreamResponseStatus(props: { status?: number | null }) {
  const { t } = useTranslation()
  const status = props.status
  if (!hasUpstreamStatus(status)) {
    return (
      <span className='text-muted-foreground text-xs'>
        {t('No upstream response')}
      </span>
    )
  }

  return (
    <StatusBadge
      label={`HTTP ${status}`}
      aria-label={`${t('Upstream HTTP status')}: ${status}`}
      variant={status >= 400 ? 'warning' : 'info'}
      copyable={false}
    />
  )
}

function TestDetailsSheet(props: {
  details: TestDetailsState | null
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const isMobile = useIsMobile()
  const result = props.details?.result
  // Only the server-sanitized diagnostic body belongs here, never an Axios
  // response, request headers, or raw provider error object.
  const upstreamError = result?.upstreamError
  // R64 stores a bounded, redacted excerpt of the upstream error body. Its
  // sanitizer is not the capture's (it keeps provider JSON values the capture
  // masks by key) and its bound is 4 KiB against the capture's 16 KiB, so the
  // two can both be present and differ for the same failure. Neither may be
  // dropped: the capture stays the primary body and the excerpt is shown
  // separately only when it is different text, never twice.
  const capturedBody = result?.responseBody ?? ''
  const upstreamErrorBody = upstreamError?.body ?? ''
  const showsDistinctUpstreamErrorBody =
    capturedBody !== '' &&
    upstreamErrorBody !== '' &&
    upstreamErrorBody !== capturedBody
  const responseBody = capturedBody || upstreamErrorBody
  const truncated = result?.responseBodyTruncated
  const keyFailureSummary = formatTestKeyFailureSummary(
    result?.keyFailureReasons,
    t
  )
  const failureSummary = getFailureStatusDisplay({
    errorText: result?.error,
    fallbackSummary: t('Test failed'),
    isModelPriceError: result?.errorCode === MODEL_PRICE_ERROR_CODE,
    modelPriceSummary: t(
      'Model price is not configured. Please complete model pricing in settings.'
    ),
  })
  // The legacy field wins; R64's `upstream_error.status` is the fallback so a
  // response that only carries the new evidence still shows its real code.
  const displayStatus = hasUpstreamStatus(result?.upstreamStatus)
    ? result.upstreamStatus
    : (result?.upstreamError?.status ?? null)

  return (
    <Sheet open={Boolean(props.details)} onOpenChange={props.onOpenChange}>
      <SheetContent
        side={isMobile ? 'bottom' : 'right'}
        className={
          isMobile
            ? sideDrawerContentClassName('h-auto max-h-[85dvh] rounded-t-xl')
            : sideDrawerContentClassName('sm:max-w-lg')
        }
      >
        {props.details && result && (
          <>
            <SheetHeader className={sideDrawerHeaderClassName('sm:px-5')}>
              <SheetTitle className='pr-10'>{t('Response details')}</SheetTitle>
              <SheetDescription className='pr-10 wrap-break-word'>
                {props.details.model}
              </SheetDescription>
            </SheetHeader>
            <div className={sideDrawerFormClassName('gap-4 sm:px-5')}>
              <section className='space-y-1'>
                <div className='text-muted-foreground text-xs font-medium'>
                  {t('Model')}
                </div>
                <p className='text-sm font-medium break-all'>
                  {props.details.model}
                </p>
              </section>
              {formatTestKeyLabel(result, t) && (
                <section className='space-y-1'>
                  <div className='text-muted-foreground text-xs font-medium'>
                    {t('Tested key')}
                  </div>
                  <p className='text-sm font-medium break-all'>
                    {formatTestKeyLabel(result, t)}
                  </p>
                </section>
              )}
              <section className='space-y-1'>
                <div className='text-muted-foreground text-xs font-medium'>
                  {t('Upstream HTTP status')}
                </div>
                {hasUpstreamStatus(displayStatus) ||
                result.status === 'error' ? (
                  <UpstreamResponseStatus status={displayStatus} />
                ) : (
                  <span className='text-muted-foreground text-sm'>-</span>
                )}
              </section>
              <section className='space-y-1'>
                <div className='text-muted-foreground text-xs font-medium'>
                  {t('Result')}
                </div>
                <TestStatusCell result={result} />
                {result.status === 'error' && (
                  <p className='text-muted-foreground text-sm leading-relaxed wrap-break-word'>
                    {keyFailureSummary ||
                      result.error?.trim() ||
                      failureSummary}
                  </p>
                )}
              </section>
              {upstreamError &&
                (upstreamError.code ||
                  upstreamError.type ||
                  upstreamError.message) && (
                  <section className='space-y-2'>
                    <div className='text-muted-foreground text-xs font-medium'>
                      {t('Upstream error')}
                    </div>
                    {upstreamError.code && (
                      <div className='space-y-0.5'>
                        <div className='text-muted-foreground text-xs'>
                          {t('Error code')}
                        </div>
                        <p className='text-sm break-all'>
                          {upstreamError.code}
                        </p>
                      </div>
                    )}
                    {upstreamError.type && (
                      <div className='space-y-0.5'>
                        <div className='text-muted-foreground text-xs'>
                          {t('Type')}
                        </div>
                        <p className='text-sm break-all'>
                          {upstreamError.type}
                        </p>
                      </div>
                    )}
                    {upstreamError.message && (
                      <div className='space-y-0.5'>
                        <div className='text-muted-foreground text-xs'>
                          {t('Error Message')}
                        </div>
                        <p className='text-sm leading-relaxed wrap-break-word whitespace-pre-wrap'>
                          {upstreamError.message}
                        </p>
                      </div>
                    )}
                  </section>
                )}
              <section className='space-y-2'>
                <div className='text-muted-foreground text-xs font-medium'>
                  {t('Sanitized response body')}
                </div>
                {responseBody ? (
                  <pre
                    className='bg-muted/30 text-muted-foreground m-0 max-h-96 max-w-full overflow-auto rounded-md border p-3 text-xs leading-relaxed wrap-break-word whitespace-pre-wrap'
                    data-testid='channel-test-response-body'
                  >
                    <code>{responseBody}</code>
                  </pre>
                ) : (
                  <p className='text-muted-foreground text-sm'>
                    {t('Response body is empty')}
                  </p>
                )}
                {truncated && (
                  <p className='text-muted-foreground text-xs' role='status'>
                    {t('Response details were truncated')}
                  </p>
                )}
              </section>
              {showsDistinctUpstreamErrorBody && (
                <section className='space-y-2'>
                  <div className='text-muted-foreground text-xs font-medium'>
                    {t('Upstream error body')}
                  </div>
                  <pre
                    className='bg-muted/30 text-muted-foreground m-0 max-h-96 max-w-full overflow-auto rounded-md border p-3 text-xs leading-relaxed wrap-break-word whitespace-pre-wrap'
                    data-testid='channel-test-upstream-error-body'
                  >
                    <code>{upstreamErrorBody}</code>
                  </pre>
                  <div className='flex justify-end'>
                    <CopyButton
                      key={upstreamErrorBody}
                      value={upstreamErrorBody}
                      variant='outline'
                      size='sm'
                      aria-label={t('Copy upstream error body')}
                    >
                      {t('Copy')}
                    </CopyButton>
                  </div>
                </section>
              )}
            </div>
            {responseBody && (
              <SheetFooter className={sideDrawerFooterClassName('sm:px-5')}>
                <CopyButton
                  key={responseBody}
                  value={responseBody}
                  variant='outline'
                  size='default'
                  className='w-full sm:w-auto'
                  aria-label={t('Copy')}
                >
                  {t('Copy')}
                </CopyButton>
              </SheetFooter>
            )}
          </>
        )}
      </SheetContent>
    </Sheet>
  )
}

function TestModelsBulkActions({ table }: { table: TanStackTable<ModelRow> }) {
  const { t } = useTranslation()
  const { copyToClipboard } = useCopyToClipboard()
  const selectedRows = table.getFilteredSelectedRowModel().rows
  const selectedModels = selectedRows.map((row) => row.original.model)

  const handleCopySelected = useCallback(() => {
    if (selectedModels.length === 0) return
    void copyToClipboard(selectedModels.join(','))
  }, [copyToClipboard, selectedModels])

  return (
    <BulkActionsToolbar table={table} entityName='model' placement='inline'>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              size='sm'
              onClick={handleCopySelected}
              disabled={selectedModels.length === 0}
            />
          }
        >
          <Copy data-icon='inline-start' />
          {t('Copy selected models')}
        </TooltipTrigger>
        <TooltipContent>
          <p>{t('Copy selected models separated by commas (e.g. a,b)')}</p>
        </TooltipContent>
      </Tooltip>
    </BulkActionsToolbar>
  )
}
