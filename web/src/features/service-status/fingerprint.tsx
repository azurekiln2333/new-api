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
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { Loader2, Play, RefreshCw, X } from 'lucide-react'
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { ModelSelector } from '@/components/model-group-selector'
import { StatusBadge, type StatusVariant } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import {
  Combobox,
  ComboboxCollection,
  ComboboxContent,
  ComboboxEmpty,
  ComboboxGroup,
  ComboboxInput,
  ComboboxItem,
  ComboboxList,
  useComboboxAnchor,
} from '@/components/ui/combobox'
import { Label } from '@/components/ui/label'
import { Progress } from '@/components/ui/progress'
import { Textarea } from '@/components/ui/textarea'
import { getChannelOptions } from '@/features/channels/api'
import type { ChannelOption, KeyStatus } from '@/features/channels/types'
import { useDebounce } from '@/hooks/use-debounce'
import { toIntlLocale } from '@/i18n/languages'
import { hasPermission } from '@/lib/admin-permissions'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { getLobeIcon } from '@/lib/lobe-icon'
import { resolveModelProvider } from '@/lib/model-provider'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  FINGERPRINT_BANK_QUERY_KEY,
  fingerprintBankBuiltAt,
  getFingerprintBankStatus,
  isFingerprintBankOutdated,
} from './fingerprint-bank-api'
import { FingerprintBankUpdate } from './fingerprint-bank-panel'
import {
  cancelChannelFingerprint,
  getChannelFingerprint,
  getChannelFingerprintPreview,
  getFingerprintChannel,
  getFingerprintKeys,
  previewChannelFingerprint,
  retryChannelFingerprintProbe,
  startChannelFingerprint,
  submitChannelFingerprintReply,
  type FingerprintContext,
  type FingerprintReplyPayload,
  type FingerprintJob,
  type FingerprintPreview,
  type FingerprintProbe,
  type RetryFingerprintPayload,
  type StartFingerprintPayload,
} from './fingerprint-api'

const MAX_CHALLENGES = 3
const POLL_INTERVAL_MS = 1500
const RECOVERY_STORAGE_KEY = 'new-api:fingerprint:v1'
const recoverySchema = z.object({
  identity: z.string(),
  channelId: z.string().regex(/^[1-9]\d*$/),
  model: z.string().min(1),
  previewId: z.string().min(1).max(96),
  previewAttempt: z.number().int().nonnegative(),
  selection: z
    .object({
      id: z.string().regex(/^[1-9]\d*$/),
      rev: z.number().int().positive(),
      index: z.number().int().nonnegative(),
    })
    .nullable(),
})

type FingerprintRecovery = z.infer<typeof recoverySchema>

function readFingerprintRecovery(identity: string): FingerprintRecovery | null {
  try {
    const parsed = recoverySchema.safeParse(
      JSON.parse(window.sessionStorage.getItem(RECOVERY_STORAGE_KEY) ?? 'null')
    )
    return parsed.success && parsed.data.identity === identity
      ? parsed.data
      : null
  } catch {
    return null
  }
}

// Translate only fixed gateway/SDK messages. Unknown provider/scoring text
// stays literal, without interpreting it as a translation key or template.
const FIXED_FINGERPRINT_MESSAGES = [
  'No challenge produced a reply.',
  'The check ran out of time before any challenge produced a reply.',
  'The replies could not be scored.',
  'Cancelled during the request.',
  'Cancelled before dispatch.',
  'fingerprint request no longer matches the previewed prompt',
  'fingerprint request could not be completed',
  'fingerprint reference data is not available',
  'the reply contained no text to score',
  'fingerprint preview is unavailable or expired',
  'Fingerprint preview is unavailable. Change prompts and try again.',
  'fingerprint check was not found or has expired',
  'fingerprint check already finished',
  'too many fingerprint checks are running; wait for one to finish',
  'too many fingerprint previews; wait for one to expire',
  'fingerprint sample cannot be retried',
  'fingerprint retry budget is exhausted',
  'fingerprint evidence changed, reload and retry',
  'fingerprint checks require a supported protocol with an enforceable output token limit',
  'fingerprint endpoint type is not supported',
  'the selected model is not available on this channel',
  'the selected key is unavailable for this model',
  'invalid fingerprint key selection',
  'authenticated fingerprint owner is unavailable',
  'a fingerprint preview is required',
  'a model is required',
  'invalid channel id',
  'the challenge count must be between 1 and 3',
] as const

const KNOWN_REPLY_REASON =
  'Consecutive numbers change differently from the language-model replies in the reference bank. Program-generated, sorted or shuffled numbers often do this. No ranking was produced.'

const STATE_TONES: Record<string, StatusVariant> = {
  complete: 'success',
  completed: 'success',
  running: 'info',
  inconclusive: 'warning',
  failed: 'danger',
  cancelled: 'neutral',
}

// Human-readable labels keep the locale keys descriptive; the job and probe
// states themselves stay machine values.
const STATE_LABELS: Record<string, string> = {
  running: 'Running',
  completed: 'Completed',
  inconclusive: 'Inconclusive',
  failed: 'Failed',
  cancelled: 'Cancelled',
  queued: 'Queued',
  complete: 'Complete',
}

// Both retained probe errors and failed API operations use the same safe
// message contract; translate at render time so language changes update them.
function translateRunMessage(
  message: string,
  t: (key: string, options?: Record<string, unknown>) => string
) {
  if ((FIXED_FINGERPRINT_MESSAGES as readonly string[]).includes(message)) {
    return t(message, { skipInterpolation: true })
  }
  if (message === 'context deadline exceeded') return t('Timed out')
  if (message === 'context canceled') return t('Cancelled during the request.')
  const httpFailure = /^fingerprint request failed \(HTTP ([1-5]\d{2})\)$/.exec(
    message
  )
  if (httpFailure && httpFailure[0] === message) {
    return t('fingerprint request failed (HTTP {{status}})', {
      status: httpFailure[1],
    })
  }
  if (message === KNOWN_REPLY_REASON) {
    return t(KNOWN_REPLY_REASON)
  }
  const budgetStop =
    /^Stopped before reaching the (\d+) token budget; the remaining budget cannot cover another request\.$/.exec(
      message
    )
  if (budgetStop) {
    return t(
      'Stopped before reaching the {{budget}} token budget; the remaining budget cannot cover another request.',
      { budget: budgetStop[1] }
    )
  }
  const received =
    /^Received (\d+)\/3 valid samples\. Three valid samples are required\.$/.exec(
      message
    )
  if (received) {
    return t(
      'Received {{used}}/3 valid samples. Three valid samples are required.',
      { used: received[1] }
    )
  }
  const ranked =
    /^Ranked (\d+) valid samples?\. Confidence requires three valid samples\.$/.exec(
      message
    )
  if (ranked) {
    return t(
      'Ranked {{used}} valid samples. Confidence requires three valid samples.',
      { used: ranked[1] }
    )
  }
  const STATIC_REASONS = [
    'Confidence is a closed-set probability within the reference bank.',
    'The confidence calibration does not match this detector. Confidence is unavailable.',
    'No valid samples. This round cannot be scored.',
  ]
  if (STATIC_REASONS.includes(message)) {
    return t(message)
  }
  const strict =
    /^Strict mode requires 3\/3 successful samples; received (\d+)\/3\.$/.exec(
      message
    )
  if (strict) {
    return t(
      'Strict mode requires 3/3 successful samples; received {{used}}/3.',
      { used: strict[1] }
    )
  }
  return message
}

const PROBE_SLOTS = ['sample-one', 'sample-two', 'sample-three'] as const

function FingerprintSampleCard(props: {
  index: number
  probe?: FingerprintProbe
  previewProbe?: { id: string; prompt: string; expected_count: number }
  onRetry?: () => void
  retryPending?: boolean
  retryDisabled?: boolean
  retryReason?: string
  onPasteReply?: () => void
  pasteDisabled?: boolean
  statusUnavailable?: boolean
  detailsHidden?: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [expanded, setExpanded] = useState(false)
  const promptId = useId()
  const titleId = useId()
  const probe = props.probe
  const [now, setNow] = useState(() => Date.now())
  const startedAt = probe?.started_at
  const isRunning = probe?.state === 'running' && !props.statusUnavailable
  useEffect(() => {
    if (!isRunning || !startedAt) return
    setNow(Date.now())
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [isRunning, startedAt])
  const elapsed = startedAt
    ? Math.max(0, Math.floor((now - startedAt) / 1000))
    : 0
  const prompt = probe?.prompt ?? props.previewProbe?.prompt
  let stateLabel = t('Not run')
  if (props.previewProbe) stateLabel = t('Ready')
  if (probe) stateLabel = t(STATE_LABELS[probe.state] ?? 'Unknown')
  if (
    props.statusUnavailable &&
    (probe?.state === 'running' || probe?.state === 'queued')
  ) {
    stateLabel = t('Status unavailable')
  }

  return (
    <Card
      role='region'
      aria-labelledby={titleId}
      data-probe-slot={probe ? 'probe' : 'unused'}
      id={`fingerprint-sample-${props.index}`}
      className={props.detailsHidden ? 'hidden' : undefined}
    >
      <CardHeader className='border-b'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <CardTitle id={titleId}>
            {t('Challenge {{index}}', { index: props.index + 1 })}
          </CardTitle>
          <StatusBadge
            label={stateLabel}
            variant={
              probe ? (STATE_TONES[probe.state] ?? 'neutral') : 'neutral'
            }
            copyable={false}
          />
        </div>
      </CardHeader>
      <CardContent className='flex min-w-0 flex-col gap-4'>
        <div className='flex min-w-0 flex-col gap-2'>
          <div className='flex items-center justify-between gap-2'>
            <span className='text-muted-foreground text-xs font-medium'>
              {t('Prompt')}
            </span>
            {prompt && <CopyButton value={prompt} size='sm' />}
          </div>
          <p
            id={promptId}
            className={cn(
              'min-h-20 text-sm leading-5 [overflow-wrap:anywhere] whitespace-pre-wrap',
              !expanded && 'line-clamp-4'
            )}
          >
            {prompt || '-'}
          </p>
          {prompt && (
            <Button
              variant='ghost'
              size='sm'
              className='self-start'
              aria-expanded={expanded}
              aria-controls={promptId}
              onClick={() => setExpanded((value) => !value)}
            >
              {t(expanded ? 'Collapse' : 'Expand')}
            </Button>
          )}
          {prompt && (
            <p className='text-muted-foreground text-xs'>
              {t(
                'Each prompt independently uses Chinese, English, Japanese, Korean, or French.'
              )}
            </p>
          )}
          {probe?.prompt_truncated && (
            <span className='text-muted-foreground text-xs'>
              {t('Truncated')}
            </span>
          )}
        </div>
        <div className='flex min-w-0 flex-col gap-2 border-t pt-4'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <span className='text-muted-foreground text-xs font-medium'>
              {t('Output')}
            </span>
            {probe?.source === 'manual' && (
              <StatusBadge
                copyable={false}
                label={t('Manually entered')}
                variant='info'
              />
            )}
            {props.onPasteReply && (
              <Button
                variant='outline'
                size='sm'
                onClick={props.onPasteReply}
                disabled={props.pasteDisabled}
              >
                {t('Paste reply')}
              </Button>
            )}
          </div>
          {isRunning && startedAt && (
            <p
              role='status'
              className='text-muted-foreground flex items-center gap-2 text-xs'
            >
              <Loader2 className='size-3 animate-spin' aria-hidden='true' />
              {t(
                'Waiting for reply: {{seconds}}s elapsed; request timeout {{timeout}}s.',
                {
                  seconds: formatNumber(elapsed, locale),
                  timeout: formatNumber(probe?.timeout_seconds ?? 0, locale),
                }
              )}
            </p>
          )}
          <p className='bg-muted/30 h-48 min-h-48 overflow-y-auto rounded-lg p-3 text-sm leading-6 [overflow-wrap:anywhere] whitespace-pre-wrap'>
            {probe?.output || '-'}
          </p>
          {probe?.output_truncated && (
            <span className='text-muted-foreground text-xs'>
              {t('Truncated')}
            </span>
          )}
          <span
            className='text-muted-foreground text-xs tabular-nums'
            aria-live='polite'
          >
            {t('Parsed numbers: {{count}}', {
              replace: {
                count: formatNumber(probe?.parsed_count ?? 0, locale),
              },
            })}
          </span>
          {probe?.error && (
            <p role='alert' className='text-destructive text-xs'>
              {translateRunMessage(probe.error, t)}
            </p>
          )}
          {props.onRetry && (
            <div className='space-y-2'>
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Retries only this failed sample using the same prompt. This sends one additional paid request within the remaining run budget.'
                )}
              </p>
              {props.retryReason && (
                <p className='text-destructive text-xs'>
                  {translateRunMessage(props.retryReason, t)}
                </p>
              )}
              <Button
                variant='outline'
                size='sm'
                onClick={props.onRetry}
                disabled={props.retryPending || props.retryDisabled}
              >
                <RefreshCw aria-hidden='true' />
                {t('Retry sample')}
              </Button>
            </div>
          )}
        </div>
      </CardContent>
    </Card>
  )
}

// A fingerprint check needs channel operate rights. Reading the live identity
// here means a demotion, a permission edit or an account switch never keeps an
// earlier admin's channel names, models or running job on screen, because the
// console below is keyed by exactly those facts and is unmounted when they
// change.
function fingerprintAccessKey(
  user: ReturnType<typeof useAuthStore.getState>['auth']['user'],
  sessionID?: string
) {
  if (!user) return null
  if (!hasPermission(user, 'channel', 'operate')) return null
  const channelGrants = JSON.stringify(
    user.permissions?.admin_permissions?.channel ?? null
  )
  return `${user.id}:${user.role}:${channelGrants}:${sessionID ?? ''}`
}

export function ChannelFingerprint() {
  const user = useAuthStore((state) => state.auth.user)
  const sessionID = useAuthStore((state) => state.auth.session?.sid)
  const accessKey = fingerprintAccessKey(user, sessionID)
  const createdAt = useAuthStore((state) => state.auth.session?.created_at)
  useEffect(
    () =>
      useAuthStore.subscribe((state, previous) => {
        if (
          fingerprintAccessKey(state.auth.user, state.auth.session?.sid) ===
          fingerprintAccessKey(previous.auth.user, previous.auth.session?.sid)
        ) {
          return
        }
        try {
          window.sessionStorage.removeItem(RECOVERY_STORAGE_KEY)
        } catch {
          // Storage is optional for an in-memory run.
        }
      }),
    []
  )
  if (!accessKey) return null
  const recoveryIdentity = JSON.stringify([
    user?.id,
    user?.role,
    user?.permissions?.admin_permissions?.channel,
    createdAt ?? 0,
  ])
  return (
    <FingerprintConsole
      key={accessKey}
      identity={accessKey}
      recoveryIdentity={recoveryIdentity}
    />
  )
}

function FingerprintConsole({
  identity,
  recoveryIdentity,
}: {
  identity: string
  recoveryIdentity: string
}) {
  const { t, i18n } = useTranslation()
  const queryClient = useQueryClient()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const user = useAuthStore((state) => state.auth.user)
  const canReadBank = hasPermission(user, 'system_setting', 'read')
  // The active bank identity lets a displayed result show when it was scored
  // against another bank; the bank controls live in the page actions.
  const bankQuery = useQuery({
    queryKey: FINGERPRINT_BANK_QUERY_KEY,
    queryFn: ({ signal }) => getFingerprintBankStatus(signal),
    enabled: canReadBank,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const activeBankSHA256 = bankQuery.data?.bank_sha256 || null
  const [recovery, setRecovery] = useState(() =>
    readFingerprintRecovery(recoveryIdentity)
  )
  const [channelId, setChannelId] = useState(recovery?.channelId ?? '')
  const [model, setModel] = useState(recovery?.model ?? '')
  const count = MAX_CHALLENGES
  const [run, setRun] = useState<{
    context: string
    job: FingerprintJob
  } | null>(null)
  const [selectedTestKey, setSelectedTestKey] = useState<KeyStatus | null>(
    () => (recovery?.selection ? { ...recovery.selection, status: 0 } : null)
  )
  const [previewAttempt, setPreviewAttempt] = useState(
    recovery?.previewAttempt ?? 0
  )
  // A Start retry must use the submitted opaque handle and exact selection,
  // not mutable query data that a cache refresh can replace after acceptance.
  const [submittedPreview, setSubmittedPreview] = useState<{
    context: string
    preview: FingerprintPreview
  } | null>(null)
  const currentContext = useRef<string | null>(null)
  const startController = useRef<AbortController | null>(null)
  const cancelController = useRef<AbortController | null>(null)
  const retryController = useRef<AbortController | null>(null)
  const manualController = useRef<AbortController | null>(null)
  const manualRecoveryController = useRef<AbortController | null>(null)
  const [retryError, setRetryError] = useState<{
    context: string
    probeId: string
    message: string
  } | null>(null)
  const [manual, setManual] = useState<{
    context: string
    probeId: string
    prompt: string
    text: string
    revision: number
  } | null>(null)
  const [manualError, setManualError] = useState('')
  const [showAllCandidates, setShowAllCandidates] = useState(false)
  const [sampleDetails, setSampleDetails] = useState<Record<string, boolean>>(
    {}
  )
  const replyInputId = useId()
  const [startError, setStartError] = useState<{
    context: string
    message: string
  } | null>(null)
  const [pollError, setPollError] = useState('')
  // A failed read stops polling; Start only replays the saved preview/job.
  // Only an explicit Change prompts action authorizes a fresh challenge set.
  const [pollStopped, setPollStopped] = useState(false)
  const [channelOpen, setChannelOpen] = useState(false)
  const channelAnchor = useComboboxAnchor()
  const [keyword, setKeyword] = useState('')
  const debouncedKeyword = useDebounce(keyword, 300)
  const searchPending = keyword !== debouncedKeyword
  // Bumped by the retry button so a stopped poll starts again.
  const [pollAttempt, setPollAttempt] = useState(0)

  const channelsQuery = useInfiniteQuery({
    // Each search has its own page snapshot; obsolete pages cannot append to
    // another search. Selection hydration stays bounded to the chosen id.
    queryKey: ['fingerprint-channels', identity, debouncedKeyword],
    initialPageParam: 1,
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
    getNextPageParam: (lastPage) =>
      lastPage.data?.has_more ? lastPage.data.page + 1 : undefined,
    enabled: channelOpen && !searchPending,
    staleTime: 60_000,
    meta: { errorToast: false },
  })
  const channels = useMemo(() => {
    const byId = new Map<number, ChannelOption>()
    for (const page of channelsQuery.data?.pages ?? []) {
      for (const channel of page.data?.items ?? []) {
        byId.set(channel.id, channel)
      }
    }
    return [...byId.values()]
  }, [channelsQuery.data])
  const selectedChannelQuery = useQuery({
    queryKey: ['fingerprint-channel-selected', identity, channelId],
    queryFn: async ({ signal }) =>
      requireServerSuccess(
        await getChannelOptions(
          {
            p: 1,
            page_size: 1,
            ids: channelId,
            keyword: channelId,
            include_models: false,
          },
          signal
        )
      ),
    enabled: !!channelId,
    staleTime: 60_000,
    retry: false,
    meta: { errorToast: false },
  })
  const selectedChannel =
    selectedChannelQuery.isSuccess && !selectedChannelQuery.isFetching
      ? selectedChannelQuery.data?.data?.items.find(
          (channel) => String(channel.id) === channelId
        )
      : undefined
  const selectedChannelReady = !!selectedChannel
  const selectedChannelUnavailable =
    !!channelId &&
    !selectedChannelQuery.isFetching &&
    (selectedChannelQuery.isError ||
      (selectedChannelQuery.isSuccess && !selectedChannel))
  let selectedChannelLabel = `#${channelId}`
  if (selectedChannel) {
    selectedChannelLabel = `#${channelId} ${selectedChannel.name}`
  } else if (selectedChannelUnavailable) {
    selectedChannelLabel = `#${channelId} ${t('Unavailable')}`
  }
  const channelItems = useMemo(
    () =>
      (searchPending || channelsQuery.isError ? [] : channels).map(
        (channel) => ({
          value: String(channel.id),
          label: `#${channel.id} ${channel.name}`,
        })
      ),
    [channels, channelsQuery.isError, searchPending]
  )
  const channelQuery = useQuery({
    queryKey: ['fingerprint-channel', identity, channelId],
    queryFn: ({ signal }) => getFingerprintChannel(Number(channelId), signal),
    enabled: !!channelId && selectedChannelReady,
    retry: false,
    meta: { errorToast: false },
  })
  const channel =
    selectedChannelReady &&
    !channelQuery.isError &&
    channelQuery.data?.id === Number(channelId)
      ? channelQuery.data
      : undefined
  const isMultiKey = channel?.is_multi_key === true
  const keysQuery = useInfiniteQuery({
    queryKey: ['fingerprint-keys', identity, channelId],
    initialPageParam: 1,
    queryFn: ({ signal, pageParam }) =>
      getFingerprintKeys(Number(channelId), pageParam, signal),
    getNextPageParam: (lastPage) =>
      lastPage.page < lastPage.total_pages ? lastPage.page + 1 : undefined,
    enabled: isMultiKey && selectedChannelReady,
    retry: false,
    meta: { errorToast: false },
  })
  const restoredKeyPage = selectedTestKey
    ? Math.floor(selectedTestKey.index / 50) + 1
    : 1
  const needsRestoredKeyPage =
    restoredKeyPage > 1 &&
    !keysQuery.data?.pages.some((page) => page.page === restoredKeyPage)
  const restoredKeyQuery = useQuery({
    queryKey: [
      'fingerprint-restored-key',
      identity,
      channelId,
      restoredKeyPage,
    ],
    queryFn: ({ signal }) =>
      getFingerprintKeys(Number(channelId), restoredKeyPage, signal),
    enabled: isMultiKey && selectedChannelReady && needsRestoredKeyPage,
    retry: false,
    meta: { errorToast: false },
  })
  const keyPages = useMemo(() => {
    if (!selectedChannelReady) return []
    const pages = keysQuery.data?.pages ?? []
    const restoredPage = restoredKeyQuery.data
    if (
      !restoredPage ||
      pages.some((page) => page.page === restoredPage.page)
    ) {
      return pages
    }
    return [...pages, restoredPage]
  }, [keysQuery.data, restoredKeyQuery.data, selectedChannelReady])
  useEffect(() => {
    if (selectedChannelReady) return
    void queryClient.cancelQueries({
      queryKey: ['fingerprint-channel', identity, channelId],
      exact: true,
    })
    void queryClient.cancelQueries({
      queryKey: ['fingerprint-keys', identity, channelId],
      exact: true,
    })
    void queryClient.cancelQueries({
      queryKey: ['fingerprint-restored-key', identity, channelId],
      exact: false,
    })
  }, [channelId, identity, queryClient, selectedChannelReady])
  const keyRevision = keyPages[0]?.revision
  const consistentKeys =
    keyRevision !== undefined &&
    Number.isSafeInteger(keyRevision) &&
    keyRevision > 0 &&
    keyPages.every((page) => page.revision === keyRevision)
  const keys = consistentKeys ? keyPages.flatMap((page) => page.keys) : []
  const selectedKey = selectedTestKey
    ? keys.find(
        (key) =>
          key.id === selectedTestKey.id &&
          key.rev === selectedTestKey.rev &&
          key.index === selectedTestKey.index
      )
    : undefined
  const keyUnavailable =
    selectedTestKey !== null && (!isMultiKey || !selectedKey)
  const selectedKeyValue = selectedTestKey
    ? `${selectedTestKey.id}:${selectedTestKey.rev}:${selectedTestKey.index}`
    : 'auto'
  const keyItems = [
    { value: 'auto', label: t('Auto (by tested model)') },
    ...(keyUnavailable
      ? [{ value: selectedKeyValue, label: t('Unavailable'), disabled: true }]
      : []),
    ...keys.map((key) => ({
      value: `${key.id}:${key.rev}:${key.index}`,
      label: `${key.index + 1} · ${key.key_preview || '-'} · ${t(key.status === 1 ? 'Enabled' : 'Disabled')}`,
      disabled:
        !key.id ||
        !/^[1-9]\d*$/.test(key.id) ||
        !key.rev ||
        !Number.isSafeInteger(key.rev) ||
        key.rev < 1 ||
        !Number.isSafeInteger(key.index) ||
        key.index < 0,
    })),
  ]
  const channelModels = useMemo(() => {
    if (!selectedChannelReady || keyUnavailable) return []
    // For multi-Key channels the server's automatic projection is the
    // authoritative union of models currently served by eligible Keys. A
    // missing projection must fail closed instead of silently offering a model
    // that automatic routing cannot dispatch.
    let names: string[]
    if (selectedTestKey) {
      names = channel?.models ?? []
    } else if (isMultiKey) {
      names = channel?.auto_models ?? []
    } else {
      names = channel?.models ?? []
    }
    return [...new Set(names)]
      .filter((name) => {
        if (!selectedKey) return selectedTestKey === null
        if (selectedKey.scope_mode === 'all') return true
        const models = selectedKey.models ?? []
        if (selectedKey.scope_mode === 'allowlist') return models.includes(name)
        return !models.length || models.includes(name)
      })
      .map((name) => ({ label: name, value: name }))
  }, [
    channel,
    isMultiKey,
    selectedChannelReady,
    keyUnavailable,
    selectedKey,
    selectedTestKey,
  ])
  // A channel switch replaces the candidates, so a model the new channel does
  // not serve must not stay selected and be submitted against it.
  useEffect(() => {
    if (!channelId || recovery || !selectedChannelReady) return
    if (channelModels.some((option) => option.value === model)) return
    setModel(channelModels[0]?.value ?? '')
  }, [channelId, channelModels, model, recovery, selectedChannelReady])
  // The effect that repairs a stale model runs after render, so the submit path
  // must reject a model the current channel cannot serve instead of relying on
  // it having caught up.
  const modelServable =
    !!channelModels.length &&
    channelModels.some((option) => option.value === model.trim())

  const contextReady =
    !!channel &&
    !channelQuery.isError &&
    !channelQuery.isFetching &&
    selectedChannelReady &&
    !selectedChannelQuery.isFetching &&
    modelServable &&
    !keyUnavailable &&
    (!isMultiKey ||
      (keysQuery.isSuccess &&
        !keysQuery.isError &&
        !keysQuery.isFetching &&
        (!needsRestoredKeyPage ||
          (!restoredKeyQuery.isError && !restoredKeyQuery.isFetching)) &&
        consistentKeys))
  const requestContext: FingerprintContext = {
    model: model.trim(),
    count,
    ...(selectedTestKey
      ? {
          key_entry_id: selectedTestKey.id,
          expected_rev: selectedTestKey.rev,
          key_index: selectedTestKey.index,
        }
      : {}),
  }
  const contextKey = JSON.stringify([channelId, requestContext, previewAttempt])
  const recoveryQuery = useQuery({
    queryKey: [
      'fingerprint-recovery',
      identity,
      recovery?.channelId,
      recovery?.previewId,
    ],
    queryFn: async ({ signal }) => {
      if (!recovery) {
        throw new Error('fingerprint preview is unavailable or expired')
      }
      const restored = await getChannelFingerprintPreview(
        Number(recovery.channelId),
        recovery.previewId,
        signal
      )
      signal.throwIfAborted()
      const saved = restored.preview
      if (
        !saved ||
        saved.preview_id !== recovery.previewId ||
        saved.channel_id !== Number(recovery.channelId) ||
        saved.model !== recovery.model ||
        saved.count !== MAX_CHALLENGES ||
        !!saved.endpoint_type ||
        !Number.isFinite(saved.expires_at) ||
        saved.key_entry_id !== recovery.selection?.id ||
        saved.expected_rev !== recovery.selection?.rev ||
        saved.key_index !== recovery.selection?.index ||
        !Array.isArray(saved.probes) ||
        saved.probes.length !== MAX_CHALLENGES ||
        new Set(saved.probes.map((sample) => sample.id)).size !==
          MAX_CHALLENGES ||
        saved.probes.some(
          (sample) =>
            typeof sample.id !== 'string' ||
            !sample.id.trim() ||
            typeof sample.prompt !== 'string' ||
            !sample.prompt.trim()
        ) ||
        (restored.job &&
          (restored.job.channel_id !== saved.channel_id ||
            restored.job.model !== saved.model))
      ) {
        throw new Error('fingerprint preview is unavailable or expired')
      }
      return restored
    },
    enabled: !!recovery,
    // Each mount must revalidate the owner-bound handle before consuming
    // cached evidence; terminal cached jobs do not poll themselves forward.
    staleTime: 0,
    refetchOnMount: 'always',
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  currentContext.current = contextReady ? contextKey : null
  const isCurrentContext = useCallback(
    (context: string) => {
      const auth = useAuthStore.getState().auth
      return (
        currentContext.current === context &&
        fingerprintAccessKey(auth.user, auth.session?.sid) === identity
      )
    },
    [identity]
  )
  useEffect(() => {
    currentContext.current = contextReady ? contextKey : null
    if (!contextReady) {
      void queryClient.cancelQueries({
        queryKey: ['fingerprint-job', identity, contextKey],
      })
      void queryClient.cancelQueries({
        queryKey: ['fingerprint-preview', identity, contextKey],
      })
    }
    return () => {
      currentContext.current = null
      startController.current?.abort()
      cancelController.current?.abort()
      retryController.current?.abort()
      manualController.current?.abort()
      manualRecoveryController.current?.abort()
      void queryClient.cancelQueries({
        queryKey: ['fingerprint-job', identity, contextKey],
      })
      void queryClient.cancelQueries({
        queryKey: ['fingerprint-preview', identity, contextKey],
      })
    }
  }, [contextKey, contextReady, identity, queryClient])
  const job = contextReady && run?.context === contextKey ? run.job : null
  const submitted =
    submittedPreview?.context === contextKey ? submittedPreview : null
  const previewQuery = useQuery({
    queryKey: ['fingerprint-preview', identity, contextKey],
    queryFn: async ({ signal }) => {
      signal.throwIfAborted()
      if (!isCurrentContext(contextKey)) {
        throw new DOMException('Aborted', 'AbortError')
      }
      const generated = await previewChannelFingerprint(
        Number(channelId),
        requestContext,
        signal
      )
      signal.throwIfAborted()
      if (!isCurrentContext(contextKey)) {
        throw new DOMException('Aborted', 'AbortError')
      }
      return generated
    },
    enabled: contextReady && !submitted && !recovery,
    staleTime: Infinity,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    refetchOnMount: false,
    meta: { errorToast: false },
  })
  let candidatePreview = contextReady ? previewQuery.data : undefined
  if (contextReady && submitted) candidatePreview = submitted.preview
  const preview =
    !recovery &&
    candidatePreview &&
    typeof candidatePreview.preview_id === 'string' &&
    !!candidatePreview.preview_id.trim() &&
    Number.isFinite(candidatePreview.expires_at) &&
    Array.isArray(candidatePreview.probes) &&
    candidatePreview.probes.length === count &&
    new Set(candidatePreview.probes.map((probe) => probe.id)).size === count &&
    candidatePreview.probes.every(
      (probe) =>
        typeof probe.id === 'string' &&
        !!probe.id.trim() &&
        typeof probe.prompt === 'string' &&
        !!probe.prompt.trim()
    ) &&
    candidatePreview.channel_id === Number(channelId) &&
    candidatePreview.model === requestContext.model &&
    !candidatePreview.endpoint_type &&
    candidatePreview.count === requestContext.count &&
    candidatePreview.key_entry_id === requestContext.key_entry_id &&
    candidatePreview.expected_rev === requestContext.expected_rev &&
    candidatePreview.key_index === requestContext.key_index
      ? candidatePreview
      : undefined

  useEffect(() => {
    const restored = recoveryQuery.data
    if (
      !recovery ||
      !restored ||
      !recoveryQuery.isSuccess ||
      !recoveryQuery.isFetchedAfterMount ||
      recoveryQuery.isFetching ||
      !contextReady ||
      !isCurrentContext(contextKey) ||
      !selectedChannel ||
      !selectedChannelQuery.isSuccess ||
      selectedChannelQuery.isFetching
    ) {
      return
    }
    setSubmittedPreview({ context: contextKey, preview: restored.preview })
    if (restored.job) setRun({ context: contextKey, job: restored.job })
    setRecovery(null)
  }, [
    recovery,
    recoveryQuery.data,
    recoveryQuery.isSuccess,
    recoveryQuery.isFetchedAfterMount,
    recoveryQuery.isFetching,
    contextReady,
    contextKey,
    isCurrentContext,
    channelId,
    model,
    selectedTestKey,
    selectedChannel,
    selectedChannelQuery.isSuccess,
    selectedChannelQuery.isFetching,
  ])
  useEffect(() => {
    if (!submitted || !contextReady || !isCurrentContext(contextKey)) {
      return
    }
    // Persist locators only. Prompts, replies and permissions are revalidated
    // through the owner-bound read; no authentication credential is stored.
    const saved: FingerprintRecovery = {
      identity: recoveryIdentity,
      channelId,
      model,
      previewId: submitted.preview.preview_id,
      previewAttempt,
      selection:
        selectedTestKey?.id && selectedTestKey.rev
          ? {
              id: selectedTestKey.id,
              rev: selectedTestKey.rev,
              index: selectedTestKey.index,
            }
          : null,
    }
    try {
      window.sessionStorage.setItem(RECOVERY_STORAGE_KEY, JSON.stringify(saved))
    } catch {
      // Keep the current in-memory evidence available.
    }
  }, [
    submitted,
    contextReady,
    isCurrentContext,
    contextKey,
    recoveryIdentity,
    channelId,
    model,
    previewAttempt,
    selectedTestKey,
  ])

  const startMutation = useMutation({
    mutationFn: async (submission: {
      context: string
      channelId: number
      payload: StartFingerprintPayload
      signal: AbortSignal
    }) => {
      submission.signal.throwIfAborted()
      if (!isCurrentContext(submission.context)) {
        throw new DOMException('Aborted', 'AbortError')
      }
      const started = await startChannelFingerprint(
        submission.channelId,
        submission.payload,
        submission.signal
      )
      submission.signal.throwIfAborted()
      return started
    },
    retry: false,
    onSuccess: (started, submission) => {
      if (submission.signal.aborted || !isCurrentContext(submission.context)) {
        return
      }
      setStartError(null)
      setPollError('')
      setPollStopped(false)
      setRun((current) => {
        if (
          current?.context === submission.context &&
          current.job.id === started.id &&
          ((started.revision ?? 0) < (current.job.revision ?? 0) ||
            ((started.revision ?? 0) === (current.job.revision ?? 0) &&
              current.job.state !== 'running' &&
              started.state === 'running'))
        ) {
          return current
        }
        return { context: submission.context, job: started }
      })
    },
    onError: (error, submission) => {
      if (submission.signal.aborted || !isCurrentContext(submission.context)) {
        return
      }
      setStartError({
        context: submission.context,
        message: getServerErrorMessage(error),
      })
    },
  })

  const cancelMutation = useMutation({
    mutationFn: async (request: {
      context: string
      channelId: number
      jobId: string
      revision: number
      signal: AbortSignal
    }) => {
      request.signal.throwIfAborted()
      if (!isCurrentContext(request.context)) {
        throw new DOMException('Aborted', 'AbortError')
      }
      const cancelled = await cancelChannelFingerprint(
        request.channelId,
        request.jobId,
        request.signal,
        request.revision
      )
      request.signal.throwIfAborted()
      return cancelled
    },
    onSuccess: (cancelled, request) => {
      if (
        request.signal.aborted ||
        !isCurrentContext(request.context) ||
        cancelled.id !== request.jobId ||
        cancelled.channel_id !== request.channelId ||
        (cancelled.revision ?? 1) !== request.revision
      ) {
        return
      }
      // Disabling a query does not abort its GET. Cancel the old generation
      // before installing the acknowledgement; a still-running cancellation
      // may continue polling, but only with fresh reads in the next generation.
      void queryClient.cancelQueries({
        queryKey: [
          'fingerprint-job',
          identity,
          request.context,
          request.channelId,
          request.jobId,
        ],
        exact: false,
      })
      setPollAttempt((attempt) => attempt + 1)
      setPollError('')
      setPollStopped(false)
      setRun((current) =>
        current?.context === request.context &&
        current.job.id === cancelled.id &&
        current.job.channel_id === cancelled.channel_id &&
        (cancelled.revision ?? 1) === (current.job.revision ?? 1) &&
        (current.job.state === 'running' || cancelled.state !== 'running')
          ? { ...current, job: cancelled }
          : current
      )
    },
    onError: (error, request) => {
      if (request.signal.aborted || !isCurrentContext(request.context)) return
      handleServerError(error, undefined, {
        title: translateRunMessage(getServerErrorMessage(error), t),
      })
    },
  })
  const retryMutation = useMutation({
    mutationFn: async (submission: {
      context: string
      channelId: number
      jobId: string
      payload: RetryFingerprintPayload
      refresh: boolean
      signal: AbortSignal
    }) => {
      submission.signal.throwIfAborted()
      if (!isCurrentContext(submission.context)) {
        throw new DOMException('Aborted', 'AbortError')
      }
      let payload = submission.payload
      if (submission.refresh) {
        // A failed status read is not evidence that upstream work stopped.
        // Refresh the selected round before authorizing another paid request.
        const latest = await getChannelFingerprint(
          submission.channelId,
          submission.jobId,
          submission.signal
        )
        submission.signal.throwIfAborted()
        if (!isCurrentContext(submission.context)) {
          throw new DOMException('Aborted', 'AbortError')
        }
        if (
          latest.id !== submission.jobId ||
          latest.channel_id !== submission.channelId
        ) {
          throw new Error('fingerprint check was not found or has expired')
        }
        const sample = latest.probes.find(
          (probe) => probe.id === payload.probe_id
        )
        if (
          latest.state === 'running' ||
          !sample ||
          sample.state !== 'failed' ||
          !sample.retry_allowed
        ) {
          return latest
        }
        payload = { ...payload, expected_attempt: sample.attempt ?? 1 }
      }
      const retried = await retryChannelFingerprintProbe(
        submission.channelId,
        submission.jobId,
        payload,
        submission.signal
      )
      submission.signal.throwIfAborted()
      return retried
    },
    retry: false,
    onSuccess: (retried, submission) => {
      if (
        submission.signal.aborted ||
        !isCurrentContext(submission.context) ||
        retried.id !== submission.jobId ||
        retried.channel_id !== submission.channelId
      ) {
        return
      }
      void queryClient.cancelQueries({
        queryKey: ['fingerprint-job', identity, submission.context],
        exact: false,
      })
      setPollAttempt((attempt) => attempt + 1)
      setPollError('')
      setPollStopped(false)
      setStartError(null)
      setRetryError(null)
      setSampleDetails((current) => ({
        ...current,
        [submission.payload.probe_id]: true,
      }))
      setRun((current) =>
        current?.context === submission.context &&
        current.job.id === retried.id &&
        current.job.channel_id === retried.channel_id &&
        ((retried.revision ?? 0) > (current.job.revision ?? 0) ||
          ((retried.revision ?? 0) === (current.job.revision ?? 0) &&
            (current.job.state === 'running' || retried.state !== 'running')))
          ? { ...current, job: retried }
          : current
      )
    },
    onError: (error, submission) => {
      if (submission.signal.aborted || !isCurrentContext(submission.context)) {
        return
      }
      setRetryError({
        context: submission.context,
        probeId: submission.payload.probe_id,
        message: getServerErrorMessage(error),
      })
    },
  })
  const manualMutation = useMutation({
    mutationFn: async (submission: {
      context: string
      channelId: number
      payload: FingerprintReplyPayload
      preview: FingerprintPreview
      signal: AbortSignal
    }) => {
      submission.signal.throwIfAborted()
      if (!isCurrentContext(submission.context)) {
        throw new DOMException('Aborted', 'AbortError')
      }
      const scored = await submitChannelFingerprintReply(
        submission.channelId,
        submission.payload,
        submission.signal
      )
      submission.signal.throwIfAborted()
      return scored
    },
    retry: false,
    onSuccess: (scored, submission) => {
      if (
        submission.signal.aborted ||
        !isCurrentContext(submission.context) ||
        scored.channel_id !== submission.channelId ||
        scored.model !== submission.payload.model ||
        (scored.revision ?? 0) !== submission.payload.expected_revision + 1 ||
        !scored.probes.some(
          (sample) =>
            sample.id === submission.payload.probe_id &&
            sample.source === 'manual' &&
            sample.output === submission.payload.text
        )
      ) {
        return
      }
      void queryClient.cancelQueries({
        queryKey: ['fingerprint-job', identity, submission.context],
        exact: false,
      })
      setSubmittedPreview({
        context: submission.context,
        preview: submission.preview,
      })
      setSampleDetails((current) => ({
        ...current,
        [submission.payload.probe_id]: true,
      }))
      setRun((current) =>
        current?.context === submission.context &&
        (current.job.revision ?? 0) > (scored.revision ?? 0)
          ? current
          : { context: submission.context, job: scored }
      )
      setPollAttempt((attempt) => attempt + 1)
      setPollError('')
      setPollStopped(false)
      setManual(null)
      setManualError('')
      setRetryError(null)
    },
    onError: async (error, submission) => {
      if (!isCurrentContext(submission.context)) return
      if (!submission.signal.aborted) {
        setManualError(getServerErrorMessage(error))
      }
      // A failed return transport does not establish whether local scoring
      // saved. Dialog Cancel aborts only this browser request; the server can
      // already have published the manual result. Read the original owner-bound
      // preview rather than replaying a mutation or authorizing paid work.
      manualRecoveryController.current?.abort()
      const recoveryController = new AbortController()
      manualRecoveryController.current = recoveryController
      try {
        const restored = await getChannelFingerprintPreview(
          submission.channelId,
          submission.preview.preview_id,
          recoveryController.signal
        )
        recoveryController.signal.throwIfAborted()
        if (!isCurrentContext(submission.context)) return
        const saved = restored.preview
        const latest = restored.job
        const original = submission.preview
        if (
          !saved ||
          saved.preview_id !== original.preview_id ||
          saved.channel_id !== original.channel_id ||
          saved.model !== original.model ||
          saved.count !== original.count ||
          !!saved.endpoint_type ||
          saved.key_entry_id !== original.key_entry_id ||
          saved.expected_rev !== original.expected_rev ||
          saved.key_index !== original.key_index ||
          !Array.isArray(saved.probes) ||
          saved.probes.length !== original.probes.length ||
          saved.probes.some((sample, index) => {
            const expected = original.probes[index]
            return (
              sample.id !== expected.id ||
              sample.prompt !== expected.prompt ||
              sample.expected_count !== expected.expected_count
            )
          }) ||
          !latest ||
          latest.channel_id !== submission.channelId ||
          latest.model !== original.model ||
          !Number.isSafeInteger(latest.revision) ||
          (latest.revision ?? 0) <
            Math.max(1, submission.payload.expected_revision)
        ) {
          return
        }
        void queryClient.cancelQueries({
          queryKey: ['fingerprint-job', identity, submission.context],
          exact: false,
        })
        setRun((current) => {
          if (current?.context === submission.context) {
            if (
              current.job.id !== latest.id ||
              (current.job.revision ?? 0) > (latest.revision ?? 0) ||
              ((current.job.revision ?? 0) === (latest.revision ?? 0) &&
                current.job.state !== 'running' &&
                latest.state === 'running')
            ) {
              return current
            }
          }
          return { context: submission.context, job: latest }
        })
        setManual((current) =>
          current?.context === submission.context &&
          current.probeId === submission.payload.probe_id &&
          current.revision === submission.payload.expected_revision
            ? { ...current, revision: latest.revision ?? current.revision }
            : current
        )
        setPollAttempt((attempt) => attempt + 1)
        setPollError('')
        setPollStopped(false)
        if (
          latest.probes.some(
            (sample) =>
              sample.id === submission.payload.probe_id &&
              sample.source === 'manual' &&
              sample.output === submission.payload.text
          )
        ) {
          setManualError('')
          setSampleDetails((current) => ({
            ...current,
            [submission.payload.probe_id]: true,
          }))
        }
      } catch {
        // Keep the original failure and text draft when the safe read fails.
      }
    },
  })
  const scoring =
    manualMutation.isPending &&
    manualMutation.variables?.context === contextKey &&
    !manualMutation.variables.signal.aborted
  const retrying =
    retryMutation.isPending &&
    retryMutation.variables?.context === contextKey &&
    !retryMutation.variables.signal.aborted
  const starting =
    startMutation.isPending &&
    startMutation.variables?.context === contextKey &&
    !startMutation.variables.signal.aborted

  const jobId = job?.id
  const jobChannelId = job?.channel_id
  const running = job?.state === 'running'
  // One query drives the poll instead of a bare interval: it never overlaps a
  // request with the next tick, and stops as soon as the run is terminal.
  const pollQuery = useQuery({
    queryKey: [
      'fingerprint-job',
      identity,
      contextKey,
      jobChannelId,
      jobId,
      pollAttempt,
      job?.revision,
    ],
    queryFn: async ({ signal }) => {
      signal.throwIfAborted()
      if (!isCurrentContext(contextKey)) {
        throw new DOMException('Aborted', 'AbortError')
      }
      const latest = await getChannelFingerprint(
        jobChannelId as number,
        jobId as string,
        signal
      )
      signal.throwIfAborted()
      if (!isCurrentContext(contextKey)) {
        throw new DOMException('Aborted', 'AbortError')
      }
      return latest
    },
    enabled: !!running && !pollStopped && !!jobId && !!jobChannelId,
    refetchInterval: POLL_INTERVAL_MS,
    refetchIntervalInBackground: false,
    retry: false,
    meta: { errorToast: false },
  })
  useEffect(() => {
    const latest = pollQuery.data
    if (!latest || !isCurrentContext(contextKey)) return
    setPollError('')
    setPollStopped(false)
    setRun((current) =>
      current?.context === contextKey &&
      current.job.id === latest.id &&
      current.job.channel_id === latest.channel_id &&
      (latest.revision ?? 0) === (current.job.revision ?? 0) &&
      (current.job.state === 'running' || latest.state !== 'running')
        ? { ...current, job: latest }
        : current
    )
  }, [contextKey, isCurrentContext, pollQuery.data])
  useEffect(() => {
    if (!pollQuery.isError || !isCurrentContext(contextKey)) return
    setPollError(getServerErrorMessage(pollQuery.error))
    setPollStopped(true)
  }, [contextKey, isCurrentContext, pollQuery.isError, pollQuery.error])

  const retryPoll = () => {
    setPollError('')
    setPollStopped(false)
    setPollAttempt((attempt) => attempt + 1)
  }

  const processedProbes =
    job?.probes.filter((probe) =>
      ['complete', 'failed', 'cancelled'].includes(probe.state)
    ).length ?? 0
  const progress = job?.probes.length
    ? Math.round((processedProbes / job.probes.length) * 100)
    : 0
  const progressLabel = t('{{done}} of {{total}} challenges processed', {
    done: formatNumber(processedProbes, locale),
    total: formatNumber(job?.probes.length ?? 0, locale),
  })
  const canStart =
    contextReady &&
    !recovery &&
    !!preview &&
    !starting &&
    !retrying &&
    !scoring &&
    (!job || pollStopped)
  const resetFingerprintRun = () => {
    setRun(null)
    setStartError(null)
    setPollError('')
    setPollStopped(false)
    setSubmittedPreview(null)
    setRecovery(null)
    setManual(null)
    setManualError('')
    setRetryError(null)
    setShowAllCandidates(false)
    setSampleDetails({})
    try {
      window.sessionStorage.removeItem(RECOVERY_STORAGE_KEY)
    } catch {
      // The next run remains independent in memory.
    }
    setPreviewAttempt((attempt) => attempt + 1)
  }
  const startCheck = () => {
    if (!canStart || !preview) return
    if (!submitted && preview.expires_at <= Date.now()) {
      setStartError({
        context: contextKey,
        message:
          'Fingerprint preview is unavailable. Change prompts and try again.',
      })
      return
    }
    const payload = Object.freeze({
      preview_id: preview.preview_id,
      model: preview.model,
      count: preview.count,
      ...(preview.key_entry_id
        ? {
            key_entry_id: preview.key_entry_id,
            expected_rev: preview.expected_rev,
            key_index: preview.key_index,
          }
        : {}),
    })
    if (!submitted) {
      setSubmittedPreview({
        context: contextKey,
        preview: Object.freeze({
          ...payload,
          channel_id: preview.channel_id,
          expires_at: preview.expires_at,
          probes: preview.probes.map((probe) => Object.freeze({ ...probe })),
        }),
      })
    }
    startController.current?.abort()
    const controller = new AbortController()
    startController.current = controller
    startMutation.mutate({
      context: contextKey,
      channelId: preview.channel_id,
      payload,
      signal: controller.signal,
    })
  }
  // Editing is allowed while a stopped run is still shown, so the operator can
  // pick another channel or model and start a fresh check.
  const controlsDisabled =
    (running && !pollStopped) || starting || retrying || scoring
  const channelInput = channelOpen ? keyword : selectedChannelLabel
  const analysis = job?.analysis
  const closestCandidate = analysis?.Results?.[0]
  const sampleVisibility = job?.probes.map(
    (sample) =>
      ['failed', 'cancelled'].includes(sample.state) ||
      (sampleDetails[sample.id] ??
        (running || !analysis || analysis.UsedOutputs < 3))
  )
  const detectedModel = closestCandidate
    ? analysis?.Prediction.trim() || closestCandidate.Model
    : ''
  const detectedName =
    analysis?.PredictionName || closestCandidate?.DisplayName || detectedModel
  const detectedProvider =
    resolveModelProvider(detectedModel) ?? resolveModelProvider(detectedName)
  const scored = analysis?.Decision === 'scored' && analysis.UsedOutputs >= 3
  const modelMatched = detectedModel === job?.model.trim()
  let matchLabel = 'Inconclusive'
  let matchTone: StatusVariant = 'warning'
  if (scored) {
    matchLabel = modelMatched ? 'Matched' : 'Not matched'
    matchTone = modelMatched ? 'success' : 'danger'
  }

  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>
        {t('Channel fingerprint')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <FingerprintBankUpdate />
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='flex min-w-0 flex-col gap-4'>
          <Card>
            <CardHeader>
              <CardTitle>{t('Run a check')}</CardTitle>
            </CardHeader>
            <CardContent className='space-y-4'>
              <div className='grid gap-4 sm:grid-cols-2'>
                <div className='space-y-2'>
                  <Label htmlFor='fingerprint-channel'>{t('Channel')}</Label>
                  <Combobox
                    items={channelItems}
                    value={
                      channelId
                        ? { value: channelId, label: selectedChannelLabel }
                        : null
                    }
                    inputValue={channelId || channelOpen ? channelInput : ''}
                    open={channelOpen && !controlsDisabled}
                    filter={null}
                    isItemEqualToValue={(item, value) =>
                      item.value === value.value
                    }
                    onOpenChange={(open) => {
                      setChannelOpen(open)
                      if (!open) {
                        setKeyword('')
                        void queryClient.cancelQueries({
                          queryKey: ['fingerprint-channels', identity],
                        })
                      }
                    }}
                    onInputValueChange={(value, details) => {
                      if (details.reason !== 'input-change') return
                      setKeyword(value)
                      void queryClient.cancelQueries({
                        queryKey: ['fingerprint-channels', identity],
                      })
                    }}
                    onValueChange={(item) => {
                      if (!item || item.value === channelId) return
                      setChannelId(item.value)
                      setModel('')
                      setSelectedTestKey(null)
                      resetFingerprintRun()
                    }}
                    disabled={controlsDisabled}
                  >
                    <div ref={channelAnchor} className='min-w-0'>
                      <ComboboxInput
                        id='fingerprint-channel'
                        placeholder={t('Search channels')}
                        disabled={controlsDisabled}
                        title={channelId ? selectedChannelLabel : undefined}
                        className='w-full'
                      />
                    </div>
                    <ComboboxContent
                      anchor={channelAnchor}
                      className='max-w-[calc(100vw-2rem)]'
                    >
                      {channelsQuery.isError && (
                        <ErrorState
                          className='min-h-0 p-3'
                          description={translateRunMessage(
                            getServerErrorMessage(channelsQuery.error),
                            t
                          )}
                          onRetry={() => void channelsQuery.refetch()}
                        />
                      )}
                      {!channelsQuery.isError && (
                        <>
                          <ComboboxEmpty>
                            {t(
                              searchPending || channelsQuery.isFetching
                                ? 'Loading'
                                : 'No results found'
                            )}
                          </ComboboxEmpty>
                          <ComboboxList>
                            <ComboboxGroup>
                              <ComboboxCollection>
                                {(item: { value: string; label: string }) => (
                                  <ComboboxItem key={item.value} value={item}>
                                    <span className='min-w-0 [overflow-wrap:anywhere] whitespace-normal'>
                                      {item.label}
                                    </span>
                                  </ComboboxItem>
                                )}
                              </ComboboxCollection>
                            </ComboboxGroup>
                          </ComboboxList>
                        </>
                      )}
                      {channelsQuery.hasNextPage && !channelsQuery.isError && (
                        <div className='border-t p-2'>
                          <Button
                            variant='outline'
                            size='sm'
                            className='w-full'
                            onClick={() => {
                              if (!searchPending && !channelsQuery.isFetching) {
                                void channelsQuery.fetchNextPage()
                              }
                            }}
                            disabled={
                              controlsDisabled ||
                              searchPending ||
                              channelsQuery.isFetching
                            }
                          >
                            {channelsQuery.isFetchingNextPage && (
                              <Loader2
                                className='animate-spin'
                                aria-hidden='true'
                              />
                            )}
                            {t('Load more')}
                          </Button>
                        </div>
                      )}
                    </ComboboxContent>
                  </Combobox>
                  {selectedChannelUnavailable && (
                    <p role='status' className='text-destructive text-xs'>
                      {t('Unavailable')}
                    </p>
                  )}
                </div>
                <div className='space-y-2'>
                  <Label htmlFor='fingerprint-model'>{t('Model')}</Label>
                  <ModelSelector
                    triggerId='fingerprint-model'
                    className='w-full justify-start'
                    selectedModel={model}
                    models={channelModels}
                    onModelChange={(value) => {
                      if (value === model) return
                      setModel(value)
                      resetFingerprintRun()
                    }}
                    disabled={
                      controlsDisabled || !channelId || !selectedChannelReady
                    }
                  />
                  {!channelId && (
                    <p className='text-muted-foreground text-xs'>
                      {t('Choose a channel to list its models')}
                    </p>
                  )}
                  {!!channelId &&
                    selectedChannelReady &&
                    channelQuery.isSuccess &&
                    !channelModels.length && (
                      <p className='text-muted-foreground text-xs'>
                        {t('This channel declares no models')}
                      </p>
                    )}
                </div>
                {(isMultiKey || selectedTestKey) && (
                  <div className='space-y-2'>
                    <Label htmlFor='fingerprint-key'>{t('Tested key')}</Label>
                    <Combobox
                      id='fingerprint-key'
                      options={keyItems}
                      value={selectedKeyValue}
                      onValueChange={(value) => {
                        if (!value || value === selectedKeyValue) return
                        const selected = keys.find(
                          (key) => `${key.id}:${key.rev}:${key.index}` === value
                        )
                        if (
                          value !== 'auto' &&
                          (!selected?.id ||
                            !/^[1-9]\d*$/.test(selected.id) ||
                            !selected.rev ||
                            !Number.isSafeInteger(selected.rev) ||
                            selected.rev < 1 ||
                            !Number.isSafeInteger(selected.index) ||
                            selected.index < 0)
                        ) {
                          return
                        }
                        setSelectedTestKey(selected ? { ...selected } : null)
                        setModel('')
                        resetFingerprintRun()
                      }}
                      disabled={controlsDisabled || keysQuery.isPending}
                      className='w-full'
                    />
                    {(keyUnavailable ||
                      (keysQuery.isSuccess && !consistentKeys)) && (
                      <div className='space-y-2'>
                        <p role='status' className='text-destructive text-xs'>
                          {t(
                            'Channel key configuration changed, reload and retry'
                          )}
                        </p>
                        <Button
                          variant='outline'
                          size='sm'
                          onClick={() => {
                            void keysQuery.refetch()
                            if (needsRestoredKeyPage) {
                              void restoredKeyQuery.refetch()
                            }
                          }}
                          disabled={
                            controlsDisabled ||
                            keysQuery.isFetching ||
                            (needsRestoredKeyPage &&
                              restoredKeyQuery.isFetching)
                          }
                        >
                          {t('Retry')}
                        </Button>
                      </div>
                    )}
                    {keysQuery.hasNextPage && (
                      <Button
                        variant='outline'
                        size='sm'
                        onClick={() => void keysQuery.fetchNextPage()}
                        disabled={controlsDisabled || keysQuery.isFetching}
                      >
                        {t('Load more')}
                      </Button>
                    )}
                  </div>
                )}
              </div>
            </CardContent>
          </Card>

          {job && (
            <div
              role='group'
              aria-label={t('Samples')}
              className='grid grid-cols-3 gap-2'
            >
              {job.probes.map((sample, index) => (
                <Button
                  key={sample.id}
                  variant='outline'
                  className='h-11 min-w-0 px-2'
                  aria-expanded={sampleVisibility?.[index]}
                  aria-controls={`fingerprint-sample-${index}`}
                  onClick={() => {
                    const open =
                      ['failed', 'cancelled'].includes(sample.state) ||
                      !sampleVisibility?.[index]
                    setSampleDetails((current) => {
                      if (analysis && analysis.UsedOutputs >= 3 && !running) {
                        return Object.fromEntries(
                          job.probes.map((entry) => [
                            entry.id,
                            entry.id === sample.id && open,
                          ])
                        )
                      }
                      return { ...current, [sample.id]: open }
                    })
                    if (open) {
                      window.requestAnimationFrame(() =>
                        document
                          .querySelector(`#fingerprint-sample-${index}`)
                          ?.scrollIntoView({ block: 'start' })
                      )
                    }
                  }}
                >
                  <span className='min-w-0 truncate'>
                    {t('Challenge {{index}}', { index: index + 1 })}
                  </span>
                </Button>
              ))}
            </div>
          )}
          {job && (
            <section
              role='region'
              aria-label={t('Result')}
              className='flex min-w-0 flex-col gap-6'
            >
              <h2 className='text-base font-semibold'>{t('Result')}</h2>
              <Card className='min-w-0'>
                <CardHeader className='gap-4'>
                  {detectedModel && (
                    <div
                      role='group'
                      aria-label={t('Top match')}
                      className='grid min-w-0 grid-cols-[minmax(0,1fr)_minmax(8rem,1fr)] items-center gap-4 sm:grid-cols-[minmax(0,1fr)_auto] sm:gap-6'
                    >
                      <div className='flex min-w-0 flex-col-reverse items-start gap-2 sm:flex-row sm:items-center sm:gap-4'>
                        <div className='flex min-w-0 flex-col gap-1'>
                          <p className='text-muted-foreground text-xs'>
                            {t('Top match')}
                          </p>
                          <h2 className='text-2xl font-bold [overflow-wrap:anywhere] sm:text-3xl'>
                            {detectedName}
                          </h2>
                          {analysis?.FamilyName && (
                            <p className='text-muted-foreground text-sm'>
                              {analysis.FamilyName}
                            </p>
                          )}
                        </div>
                        <span
                          role='img'
                          aria-label={detectedName}
                          className='flex size-12 shrink-0 items-center justify-center sm:size-18 [&_svg]:size-full [&>span]:size-full'
                        >
                          <span aria-hidden='true'>
                            {getLobeIcon(detectedProvider?.icon, 48)}
                          </span>
                        </span>
                      </div>
                      <div className='flex min-w-0 flex-col items-end gap-1 text-right'>
                        {typeof analysis?.Probability === 'number' ? (
                          <span className='text-4xl font-semibold tabular-nums'>
                            {(analysis.Probability * 100).toFixed(1)}%
                          </span>
                        ) : (
                          <span className='text-muted-foreground text-sm'>
                            {t('Confidence unavailable')}
                          </span>
                        )}
                        <span className='text-muted-foreground text-xs'>
                          {t('Confidence')}
                        </span>
                        <dl className='mt-2 min-w-0 text-sm'>
                          <dt className='text-muted-foreground text-xs'>
                            {t('Request Model')}
                          </dt>
                          <dd className='font-medium [overflow-wrap:anywhere]'>
                            {job.model}
                          </dd>
                        </dl>
                        <StatusBadge
                          copyable={false}
                          variant={matchTone}
                          label={t(matchLabel)}
                        />
                      </div>
                    </div>
                  )}
                  {!detectedModel && (
                    <h3 className='text-2xl font-bold'>
                      {t(STATE_LABELS[job.state] ?? 'Inconclusive')}
                    </h3>
                  )}
                </CardHeader>
              </Card>
              <div className='flex min-w-0 flex-col gap-4'>
                {job.error && (
                  <p role='alert' className='text-warning text-sm'>
                    {translateRunMessage(job.error, t)}
                  </p>
                )}
                {job.analysis?.Reason && (
                  <p className='text-muted-foreground text-xs'>
                    {translateRunMessage(job.analysis.Reason, t)}
                  </p>
                )}
                {job.analysis && !!job.analysis.Results?.length && (
                  <div className='flex min-w-0 flex-col gap-2'>
                    <h3 className='text-sm font-medium'>
                      {t('Closest matches')}
                    </h3>
                    <ol
                      aria-label={t('Closest matches')}
                      className='divide-border divide-y rounded-lg border px-4'
                    >
                      {job.analysis.Results.slice(
                        0,
                        showAllCandidates ? undefined : 8
                      ).map((candidate, index) => (
                        <li
                          key={candidate.Model}
                          className='grid min-h-12 min-w-0 grid-cols-[20px_minmax(0,1fr)_64px] items-center gap-x-4 gap-y-2 py-2 text-sm md:grid-cols-[24px_minmax(0,1fr)_120px_minmax(100px,240px)_64px]'
                        >
                          <span className='text-muted-foreground'>
                            {formatNumber(index + 1, locale)}
                          </span>
                          <span className='min-w-0 font-medium [overflow-wrap:anywhere]'>
                            {candidate.DisplayName || candidate.Model}
                          </span>
                          <span className='text-muted-foreground hidden min-w-0 truncate md:block'>
                            {candidate.FamilyName}
                          </span>
                          <div className='col-span-2 col-start-2 row-start-2 min-w-0 md:col-span-1 md:col-start-auto md:row-start-auto'>
                            {typeof candidate.Probability === 'number' ? (
                              <Progress
                                aria-label={`${candidate.DisplayName || candidate.Model} · ${t('Confidence')}`}
                                value={candidate.Probability * 100}
                              />
                            ) : (
                              <div className='text-muted-foreground flex min-w-0 flex-wrap items-center justify-between gap-2 text-xs'>
                                {candidate.FamilyName && (
                                  <span className='min-w-0 [overflow-wrap:anywhere] md:hidden'>
                                    {candidate.FamilyName}
                                  </span>
                                )}
                                <span>
                                  {t('score {{score}} (uncalibrated)', {
                                    score: candidate.Score.toFixed(3),
                                  })}
                                </span>
                              </div>
                            )}
                          </div>
                          <span className='text-muted-foreground col-start-3 row-start-1 text-right text-xs tabular-nums md:col-start-auto md:row-start-auto'>
                            {typeof candidate.Probability === 'number'
                              ? `${(candidate.Probability * 100).toFixed(1)}%`
                              : '—'}
                          </span>
                        </li>
                      ))}
                    </ol>
                    {job.analysis.Results.length > 8 && (
                      <Button
                        variant='ghost'
                        size='sm'
                        className='self-start'
                        aria-expanded={showAllCandidates}
                        onClick={() => setShowAllCandidates((all) => !all)}
                      >
                        {showAllCandidates
                          ? t('Show fewer matches')
                          : t('Show all {{count}} matches', {
                              count: formatNumber(
                                job.analysis.Results.length,
                                locale
                              ),
                            })}
                      </Button>
                    )}
                  </div>
                )}
                <div className='text-muted-foreground flex flex-col gap-1 text-xs'>
                  <p>
                    {t(
                      job.limitation ||
                        'A match is a ranking relative to the reference bank. It does not prove model identity, quality, or authenticity, and a model outside the bank still receives a closest candidate.'
                    )}
                  </p>
                  <p>
                    {t(
                      job.attribution ||
                        'Fingerprint scoring uses the MIT-licensed lm-detector reference bank and detector (Copyright (c) 2026 xqy2006, github.com/Ikaleio/lm-detector).'
                    )}
                  </p>
                </div>
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <CardTitle className='min-w-0 break-words'>{`#${job.channel_id} ${job.channel_name} · ${job.model}`}</CardTitle>
                  <StatusBadge
                    copyable={false}
                    variant={STATE_TONES[job.state] ?? 'neutral'}
                    label={t(
                      pollStopped
                        ? 'Status unavailable'
                        : (STATE_LABELS[job.state] ?? 'Unknown')
                    )}
                  />
                </div>
                <div className='flex flex-col gap-1'>
                  <Progress value={progress} aria-label={progressLabel} />
                  <p
                    className='text-muted-foreground text-xs'
                    aria-live='polite'
                  >
                    {progressLabel}
                  </p>
                </div>
                {pollError && (
                  <div
                    role='alert'
                    className='flex flex-wrap items-center gap-2'
                  >
                    <p className='text-destructive text-sm'>
                      {translateRunMessage(pollError, t)}
                    </p>
                    <Button variant='outline' size='sm' onClick={retryPoll}>
                      {t('Retry')}
                    </Button>
                  </div>
                )}
                <dl className='text-muted-foreground grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs'>
                  <dt>{t('Reference bank built')}</dt>
                  <dd className='break-words'>
                    {job.analysis?.BankVersion ||
                      job.detector_version ||
                      t('Unknown')}
                  </dd>
                  {job.bank_sha256 && (
                    <>
                      <dt>{t('Bank checksum')}</dt>
                      <dd className='font-mono break-all'>{job.bank_sha256}</dd>
                      {isFingerprintBankOutdated(
                        job.bank_sha256,
                        activeBankSHA256
                      ) && (
                        <>
                          <dt>{t('Result bank')}</dt>
                          <dd className='break-words'>
                            <StatusBadge
                              copyable={false}
                              size='sm'
                              variant='warning'
                              label={t('Older bank')}
                            />{' '}
                            {fingerprintBankBuiltAt(
                              job.analysis?.BankVersion ||
                                job.detector_version,
                              t
                            )}
                          </dd>
                        </>
                      )}
                    </>
                  )}
                  {job.detector_sha256 && (
                    <>
                      <dt>{t('Detector checksum')}</dt>
                      <dd className='font-mono break-all'>
                        {job.detector_sha256}
                      </dd>
                    </>
                  )}
                  <dt>{t('Started')}</dt>
                  <dd className='break-words'>
                    {new Date(job.started_at).toLocaleString(locale)}
                  </dd>
                </dl>
              </div>
            </section>
          )}
          <div
            className={cn(
              'grid min-w-0 items-start gap-4',
              (!job || running || !analysis || analysis.UsedOutputs < 3) &&
                'md:grid-cols-3'
            )}
          >
            {PROBE_SLOTS.map((slot, index) => {
              const probe = job?.probes[index]
              const previewProbe = preview?.probes[index]
              let retryReason: string | undefined
              if (
                retryError?.context === contextKey &&
                retryError.probeId === probe?.id
              ) {
                retryReason = retryError.message
              } else if (probe?.retry_reason) {
                retryReason = probe.retry_reason
              } else if (
                !running &&
                !pollStopped &&
                probe &&
                ['failed', 'cancelled'].includes(probe.state) &&
                !probe.retry_allowed
              ) {
                retryReason = 'fingerprint sample cannot be retried'
              }
              return (
                <FingerprintSampleCard
                  key={`${contextKey}:${slot}`}
                  index={index}
                  probe={probe}
                  detailsHidden={sampleVisibility?.[index] === false}
                  previewProbe={job ? undefined : previewProbe}
                  onPasteReply={
                    preview
                      ? () => {
                          setManual({
                            context: contextKey,
                            probeId: probe?.id ?? previewProbe?.id ?? '',
                            prompt: probe?.prompt ?? previewProbe?.prompt ?? '',
                            text: probe?.output ?? '',
                            revision: job?.revision ?? 0,
                          })
                          setManualError('')
                        }
                      : undefined
                  }
                  pasteDisabled={
                    starting ||
                    retrying ||
                    scoring ||
                    !contextReady ||
                    !!(
                      running &&
                      probe &&
                      ['running', 'queued'].includes(probe.state)
                    )
                  }
                  retryReason={retryReason}
                  retryPending={retrying}
                  retryDisabled={
                    starting ||
                    (cancelMutation.isPending &&
                      cancelMutation.variables?.context === contextKey &&
                      !cancelMutation.variables.signal.aborted) ||
                    scoring ||
                    (!running && !pollStopped && !probe?.retry_allowed)
                  }
                  statusUnavailable={pollStopped}
                  onRetry={
                    job &&
                    preview &&
                    probe &&
                    (probe.state === 'failed' ||
                      (pollStopped &&
                        ['running', 'queued'].includes(probe.state)))
                      ? () => {
                          retryController.current?.abort()
                          const controller = new AbortController()
                          retryController.current = controller
                          retryMutation.mutate({
                            context: contextKey,
                            channelId: job.channel_id,
                            jobId: job.id,
                            refresh: pollStopped,
                            payload: {
                              preview_id: preview.preview_id,
                              model: preview.model,
                              count: preview.count,
                              ...(preview.key_entry_id
                                ? {
                                    key_entry_id: preview.key_entry_id,
                                    expected_rev: preview.expected_rev,
                                    key_index: preview.key_index,
                                  }
                                : {}),
                              probe_id: probe.id,
                              expected_attempt: probe.attempt ?? 1,
                            },
                            signal: controller.signal,
                          })
                        }
                      : undefined
                  }
                />
              )
            })}
          </div>
          {startError?.context === contextKey && contextReady && (
            <p role='alert' className='text-destructive text-sm'>
              {translateRunMessage(startError.message, t)}
            </p>
          )}
          {contextReady && previewQuery.isSuccess && !preview && (
            <p role='alert' className='text-destructive text-sm'>
              {t(
                'Fingerprint preview is unavailable. Change prompts and try again.'
              )}
            </p>
          )}
          {contextReady && !submitted && previewQuery.isError && (
            <ErrorState
              description={translateRunMessage(
                getServerErrorMessage(previewQuery.error),
                t
              )}
              onRetry={() => void previewQuery.refetch()}
            />
          )}
          {recovery && recoveryQuery.isError && (
            <ErrorState
              description={translateRunMessage(
                getServerErrorMessage(recoveryQuery.error),
                t
              )}
              onRetry={() => void recoveryQuery.refetch()}
            />
          )}
          <div className='flex flex-wrap justify-end gap-2'>
            <Button
              variant='outline'
              onClick={resetFingerprintRun}
              disabled={
                !contextReady || controlsDisabled || previewQuery.isFetching
              }
            >
              <RefreshCw aria-hidden='true' />
              {t('Change prompts')}
            </Button>
            <Button onClick={startCheck} disabled={!canStart}>
              {starting ? (
                <Loader2 className='animate-spin' aria-hidden='true' />
              ) : (
                <Play aria-hidden='true' />
              )}
              {t('Start check')}
            </Button>
            {running && job && (
              <Button
                variant='outline'
                onClick={() => {
                  cancelController.current?.abort()
                  const controller = new AbortController()
                  cancelController.current = controller
                  cancelMutation.mutate({
                    context: contextKey,
                    channelId: job.channel_id,
                    jobId: job.id,
                    revision: job.revision ?? 1,
                    signal: controller.signal,
                  })
                }}
                disabled={
                  cancelMutation.isPending &&
                  cancelMutation.variables?.context === contextKey &&
                  !cancelMutation.variables.signal.aborted
                }
              >
                <X aria-hidden='true' />
                {t('Cancel')}
              </Button>
            )}
          </div>

          <Dialog
            open={!!manual && manual.context === contextKey && contextReady}
            onOpenChange={(open) => {
              if (!open) {
                manualController.current?.abort()
                setManual(null)
                setManualError('')
              }
            }}
            title={t('Paste reply')}
            description={t(
              'Score this reply locally without sending a paid request.'
            )}
            footer={
              <>
                <Button
                  variant='outline'
                  onClick={() => {
                    manualController.current?.abort()
                    setManual(null)
                    setManualError('')
                  }}
                >
                  {t('Cancel')}
                </Button>
                <Button
                  disabled={
                    !manual ||
                    !manual.text.trim() ||
                    [...manual.text].length > 4096 ||
                    manual.text.includes('\0') ||
                    scoring ||
                    starting ||
                    retrying
                  }
                  onClick={() => {
                    if (
                      !manual ||
                      !preview ||
                      !isCurrentContext(manual.context) ||
                      !manual.text.trim() ||
                      [...manual.text].length > 4096 ||
                      manual.text.includes('\0')
                    ) {
                      return
                    }
                    setSubmittedPreview({ context: contextKey, preview })
                    manualController.current?.abort()
                    const controller = new AbortController()
                    manualController.current = controller
                    manualMutation.mutate({
                      context: contextKey,
                      channelId: preview.channel_id,
                      preview,
                      signal: controller.signal,
                      payload: {
                        preview_id: preview.preview_id,
                        model: preview.model,
                        count: preview.count,
                        ...(preview.key_entry_id
                          ? {
                              key_entry_id: preview.key_entry_id,
                              expected_rev: preview.expected_rev,
                              key_index: preview.key_index,
                            }
                          : {}),
                        probe_id: manual.probeId,
                        text: manual.text,
                        expected_revision: manual.revision,
                      },
                    })
                  }}
                >
                  {scoring && (
                    <Loader2 className='animate-spin' aria-hidden='true' />
                  )}
                  {t('Score reply')}
                </Button>
              </>
            }
          >
            <div className='flex min-w-0 flex-col gap-4'>
              <p className='text-sm [overflow-wrap:anywhere] whitespace-pre-wrap'>
                {manual?.prompt}
              </p>
              <Label htmlFor={replyInputId}>{t('Reply')}</Label>
              <Textarea
                id={replyInputId}
                value={manual?.text ?? ''}
                disabled={scoring}
                onChange={(event) => {
                  const text = event.target.value
                  setManual((current) =>
                    current ? { ...current, text } : current
                  )
                }}
                className='min-h-48 [overflow-wrap:anywhere]'
              />
              {manualError && (
                <p role='alert' className='text-destructive text-sm'>
                  {translateRunMessage(manualError, t)}
                </p>
              )}
            </div>
          </Dialog>
          {channelQuery.isError && (
            <ErrorState
              description={translateRunMessage(
                getServerErrorMessage(channelQuery.error),
                t
              )}
              onRetry={() => void channelQuery.refetch()}
            />
          )}
          {isMultiKey && keysQuery.isError && (
            <ErrorState
              description={translateRunMessage(
                getServerErrorMessage(keysQuery.error),
                t
              )}
              onRetry={() => void keysQuery.refetch()}
            />
          )}
          {isMultiKey && needsRestoredKeyPage && restoredKeyQuery.isError && (
            <ErrorState
              description={translateRunMessage(
                getServerErrorMessage(restoredKeyQuery.error),
                t
              )}
              onRetry={() => void restoredKeyQuery.refetch()}
            />
          )}
          {selectedChannelQuery.isError && (
            <ErrorState
              description={translateRunMessage(
                getServerErrorMessage(selectedChannelQuery.error),
                t
              )}
              onRetry={() => void selectedChannelQuery.refetch()}
            />
          )}
        </div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
