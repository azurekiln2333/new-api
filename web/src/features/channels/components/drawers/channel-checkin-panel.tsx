/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge, type StatusVariant } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { AccountsImportDialog } from '@/features/accounts/components/accounts-import-dialog'
import { AccountsMutateDrawer } from '@/features/accounts/components/accounts-mutate-drawer'
import { accountsMatchingSite } from '@/features/accounts/lib/site-url'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { toIntlLocale } from '@/i18n/languages'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { formatCurrencyFromUSD } from '@/lib/currency'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { AuthOperationError } from '@/lib/secure-verification'
import {
  getServerErrorMessage,
  getServerErrorStatus,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  getChannelCheckinAccounts,
  getChannelCheckinSummary,
  requestChannelCheckin,
} from '../../api'
import { channelsQueryKeys } from '../../lib/query-keys'
import type { Channel, ChannelCheckinSummary } from '../../types'

type ChannelCheckinPanelProps = {
  channel: Channel
  open: boolean
}

export type CheckinSiteType = 'sub2api' | 'newapi'
type CheckinAction = 'status' | 'submit'

export type BindableAccount = {
  id: number
  name: string
  site_url?: string
  credentials_masked?: Record<string, unknown>
}

export const ACCOUNT_PAGE_SIZE = 100

// `pending_action` is the server's durable queue marker. The backend stores
// `result = 'pending'` for a finished-but-unconfirmed submit; that shares the
// same word but is NOT a queued action, so only `pending_action` locks the
// panel.

/** Remount the entire request lifetime when the actor or site binding changes. */
export function ChannelCheckinPanel(props: ChannelCheckinPanelProps) {
  const user = useAuthStore((state) => state.auth.user)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  const canRead = hasPermission(
    user,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.READ
  )
  const canOperate = hasPermission(
    user,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.OPERATE
  )
  if (
    !props.open ||
    !canRead ||
    (props.channel.site_type !== 'sub2api' &&
      props.channel.site_type !== 'newapi')
  ) {
    return null
  }
  // The account directory is root-only on the server; other administrators
  // see the read summary without the binding control.
  const canBind = canRead && canOperate && user?.role === ROLE.SUPER_ADMIN
  const scope = JSON.stringify([
    props.channel.id,
    props.channel.site_type,
    props.channel.base_url ?? '',
    user?.id,
    user?.role,
    sessionId ?? '',
    canRead,
    canOperate,
  ])
  return (
    <ChannelCheckinContent
      key={scope}
      channelId={props.channel.id}
      siteType={props.channel.site_type}
      siteUrl={props.channel.base_url ?? ''}
      scope={scope}
      canOperate={canOperate}
      canBind={canBind}
    />
  )
}

function ChannelCheckinAccounts(props: {
  siteType: CheckinSiteType
  selected: string
  onSelect: (value: string) => void
  onBind: (accountId: number) => void
  onListed?: (rows: BindableAccount[]) => void
  disabled: boolean
  bindLabel: string
  emptyAction?: React.ReactNode
}) {
  const user = useAuthStore((state) => state.auth.user)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  const scope = JSON.stringify([
    props.siteType,
    user?.id,
    user?.role,
    sessionId ?? '',
  ])
  return (
    <ChannelCheckinAccountList
      key={scope}
      siteType={props.siteType}
      scope={scope}
      selected={props.selected}
      onSelect={props.onSelect}
      onBind={props.onBind}
      onListed={props.onListed}
      disabled={props.disabled}
      bindLabel={props.bindLabel}
      emptyAction={props.emptyAction}
    />
  )
}

function ChannelCheckinAccountList(props: {
  siteType: CheckinSiteType
  scope: string
  selected: string
  onSelect: (value: string) => void
  onBind: (accountId: number) => void
  onListed?: (rows: BindableAccount[]) => void
  disabled: boolean
  bindLabel: string
  emptyAction?: React.ReactNode
}) {
  const { t } = useTranslation()
  const [keywordInput, setKeywordInput] = useState('')
  const [keyword, setKeyword] = useState('')
  const [page, setPage] = useState(1)
  useEffect(() => {
    const trimmed = keywordInput.trim()
    if (trimmed === keyword) return
    const handle = setTimeout(() => {
      setKeyword(trimmed)
      setPage(1)
    }, 250)
    return () => clearTimeout(handle)
  }, [keyword, keywordInput])
  const accountsQuery = useQuery({
    queryKey: [
      'channel-checkin',
      'accounts',
      props.siteType,
      props.scope,
      keyword,
      page,
    ] as const,
    queryFn: async ({ signal }) => {
      // Root-only account listing; the server bounds page_size and filters by
      // keyword on the account name.
      const response = await getChannelCheckinAccounts(
        props.siteType,
        {
          p: page,
          page_size: ACCOUNT_PAGE_SIZE,
          platform: props.siteType,
          status: 'active',
          keyword,
        },
        signal
      )
      const rows: BindableAccount[] = []
      for (const account of response.items) {
        if (
          account.status !== 'active' ||
          account.platform !== props.siteType
        ) {
          continue
        }
        rows.push({
          id: account.id,
          name: account.name,
          site_url: account.site_url,
          credentials_masked: account.credentials_masked,
        })
      }
      return { rows, total: response.total }
    },
    staleTime: 0,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  if (accountsQuery.isSuccess && props.onListed) {
    props.onListed(accountsQuery.data.rows)
  }
  if (accountsQuery.isPending) {
    return <LoadingState size='sm' inline />
  }
  if (accountsQuery.isError) {
    return (
      <div className='space-y-2'>
        <p role='alert' className='text-destructive text-xs wrap-anywhere'>
          {t(
            'Accounts could not be loaded. Retry after checking the account store.'
          )}
        </p>
        <Button
          type='button'
          variant='outline'
          size='sm'
          onClick={() => void accountsQuery.refetch()}
        >
          {t('Retry')}
        </Button>
      </div>
    )
  }
  const accounts = accountsQuery.data.rows
  const total = accountsQuery.data.total
  const pageCount = Math.max(1, Math.ceil(total / ACCOUNT_PAGE_SIZE))
  const chosen = accounts.find(
    (account) => String(account.id) === props.selected
  )
  const selectItems = accounts.map((account) => ({
    value: String(account.id),
    label: account.name || `#${account.id}`,
  }))
  return (
    <div className='space-y-2'>
      <Input
        type='search'
        value={keywordInput}
        onChange={(event) => {
          props.onSelect('')
          setKeywordInput(event.target.value)
        }}
        placeholder={t('Search accounts')}
        aria-label={t('Search accounts')}
        disabled={props.disabled}
      />
      {accounts.length === 0 ? (
        <div className='space-y-2'>
          <p role='status' className='text-muted-foreground text-xs'>
            {keyword
              ? t('No matching accounts')
              : t('No active account is available for this site type.')}
          </p>
          {props.emptyAction}
        </div>
      ) : (
        <Select
          items={selectItems}
          value={props.selected}
          onValueChange={(value) => props.onSelect(value ?? '')}
          disabled={props.disabled}
        >
          <SelectTrigger
            className='w-full min-w-0'
            aria-label={t('Select an account')}
          >
            <SelectValue placeholder={t('Select an account')}>
              {chosen ? chosen.name || `#${chosen.id}` : undefined}
            </SelectValue>
          </SelectTrigger>
          <SelectContent alignItemWithTrigger={false}>
            <SelectGroup>
              {accounts.map((account) => (
                <SelectItem key={account.id} value={String(account.id)}>
                  {account.name || `#${account.id}`}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
      )}
      {pageCount > 1 ? (
        <div className='flex items-center justify-between gap-2'>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={props.disabled || page <= 1}
            onClick={() => setPage((current) => Math.max(1, current - 1))}
          >
            {t('Previous page')}
          </Button>
          <span className='text-muted-foreground text-xs'>
            {page} / {pageCount}
          </span>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={props.disabled || page >= pageCount}
            onClick={() =>
              setPage((current) => Math.min(pageCount, current + 1))
            }
          >
            {t('Next page')}
          </Button>
        </div>
      ) : null}
      {accounts.length > 0 ? (
        <Button
          type='button'
          size='sm'
          disabled={props.disabled || !chosen}
          onClick={() => chosen && props.onBind(chosen.id)}
        >
          {props.bindLabel}
        </Button>
      ) : null}
    </div>
  )
}

function CheckinSummary(props: { summary: ChannelCheckinSummary }) {
  const { t, i18n } = useTranslation()
  const { summary } = props
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language || '')
  const pending = Boolean(summary.pending_action)
  const result = pending ? '' : summary.result
  const hasBalance = summary.balance != null
  const isUSD = summary.balance_unit === '' || summary.balance_unit === 'USD'

  let label = ''
  let variant: StatusVariant = 'neutral'
  if (pending) {
    label = t('Check-in pending')
    variant = 'info'
  } else if (result === 'checked_in') {
    label = t('Already checked in')
    variant = 'success'
  } else if (result === 'eligible') {
    label = t('Ready to check in')
    variant = 'success'
  } else if (result === 'pending') {
    label = t('Check-in result unconfirmed')
    variant = 'warning'
  } else if (result === 'requires_human') {
    label = t('Requires human verification')
    variant = 'warning'
  } else if (result === 'unavailable') {
    label = t('Check-in unavailable')
    variant = 'danger'
  } else if (result === 'unsupported') {
    label = t('Site does not support check-in')
    variant = 'danger'
  } else {
    label = t('Check-in status unknown')
    variant = 'neutral'
  }

  const lastChecked = summary.last_checked_at
    ? formatTimestampToDate(summary.last_checked_at)
    : t('Not checked')

  return (
    <div className='space-y-2'>
      <div className='flex flex-wrap items-center gap-2'>
        {label ? (
          <StatusBadge label={label} variant={variant} copyable={false} />
        ) : null}
      </div>
      <dl className='grid min-w-0 grid-cols-1 gap-x-3 gap-y-1 text-xs sm:grid-cols-2'>
        <div className='min-w-0 space-y-0.5'>
          <dt className='text-muted-foreground'>{t('Last check time')}</dt>
          <dd className='wrap-anywhere'>{lastChecked}</dd>
        </div>
        <div className='min-w-0 space-y-0.5'>
          <dt className='text-muted-foreground'>{t('Last confirmed')}</dt>
          <dd className='wrap-anywhere'>
            {summary.last_confirmed_at
              ? formatTimestampToDate(summary.last_confirmed_at)
              : '-'}
          </dd>
        </div>
        <div className='min-w-0 space-y-0.5'>
          <dt className='text-muted-foreground'>{t('Next scheduled run')}</dt>
          <dd className='wrap-anywhere'>
            {summary.next_run_at
              ? formatTimestampToDate(summary.next_run_at)
              : t('Not scheduled')}
          </dd>
        </div>
        <div className='min-w-0 space-y-0.5'>
          <dt className='text-muted-foreground'>{t('Request ID')}</dt>
          <dd className='wrap-anywhere'>{summary.request_id || '-'}</dd>
        </div>
      </dl>
      {hasBalance ? (
        <div className='flex min-w-0 flex-wrap items-baseline gap-2 text-xs'>
          <span className='text-muted-foreground'>
            {isUSD ? t('Site balance') : t('Site quota')}
          </span>
          <span className='font-medium wrap-anywhere'>
            {isUSD
              ? formatCurrencyFromUSD(summary.balance as number)
              : `${formatNumber(summary.balance, locale)} ${summary.balance_unit}`}
          </span>
        </div>
      ) : null}
    </div>
  )
}

// The check-in panel lives in the channel details drawer, which can open
// while the accounts page is not mounted. The two setup actions therefore
// open their dialogs inside the panel itself instead of broadcasting events
// that only the accounts page listens for.
function ChannelCheckinContent(props: {
  channelId: number
  siteType: CheckinSiteType
  siteUrl?: string
  scope: string
  canOperate: boolean
  canBind: boolean
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const verification = useSecureVerification()
  const cancelVerification = verification.cancel
  const requestVerification = verification.requestVerification
  const alive = useRef(true)
  const operation = useRef<AbortController | null>(null)
  const autoBindRef = useRef(false)
  const canBindRef = useRef(props.canBind)
  canBindRef.current = props.canBind
  // Set when a submit (or a status POST that may have dispatched a submit)
  // leaves the period unconfirmed; cleared only by an explicit Check status.
  const [needsStatusCheck, setNeedsStatusCheck] = useState(false)
  // Rerender after an operation settles so button availability re-evaluates.
  const [, setOperationSettled] = useState(0)
  // Mirrors `operation.current` for rendering: refs must not be read during
  // render, and the binder must not accept a second account mid-flight.
  const [operating, setOperating] = useState(false)
  const [selectedAccount, setSelectedAccount] = useState('')
  const [createSiteAccount, setCreateSiteAccount] = useState(false)
  const [importFromTool, setImportFromTool] = useState(false)
  const { channelId, scope } = props
  const queryKey = useMemo(
    () => [...channelsQueryKeys.detail(channelId), 'checkin', scope] as const,
    [channelId, scope]
  )
  useEffect(() => {
    alive.current = true
    return () => {
      alive.current = false
      operation.current?.abort()
      operation.current = null
      cancelVerification()
    }
  }, [cancelVerification])

  const summaryQuery = useQuery({
    queryKey,
    queryFn: async ({ signal }) => {
      try {
        return await getChannelCheckinSummary(props.channelId, signal)
      } catch (error) {
        const status = getServerErrorStatus(error) ?? 0
        // Only 409 means the channel has no usable binding. Replacing the
        // cached summary with null also erases a previously cached eligible
        // result. 403/404 stay errors so the unavailable state shows instead
        // of the binding prompt.
        if (status === 409) return null
        throw error
      }
    },
    staleTime: 0,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    refetchInterval: (query) =>
      !query.state.error && query.state.data?.pending_action ? 5_000 : false,
    meta: { errorToast: false },
  })

  const request = useMutation({
    mutationFn: (input: {
      action: CheckinAction
      controller: AbortController
      accountId?: number
      proof?: string
    }) =>
      requestChannelCheckin(props.channelId, input.action, {
        signal: input.controller.signal,
        accountId: input.accountId,
        proof: input.proof,
      }),
    retry: false,
    meta: { errorToast: false },
    onMutate: () => client.cancelQueries({ queryKey, exact: true }),
    onSuccess: (result, input) => {
      if (
        !alive.current ||
        operation.current !== input.controller ||
        input.controller.signal.aborted
      ) {
        return
      }
      // A status POST is also the first binding: it queues a read-only check.
      // The POST receipt is authoritative only for its own immediate result;
      // queued work is read back through the GET poll.
      const terminal = !result.pending && !result.summary.pending_action
      if (input.action === 'submit') {
        if (terminal && result.summary.result === 'checked_in') {
          // The server already returned the settled outcome of this submit.
          setNeedsStatusCheck(false)
        } else {
          // Queued, unconfirmed (`result='pending'`), unavailable or an
          // unexpected outcome: only an explicit status read re-opens submit.
          setNeedsStatusCheck(true)
        }
      } else if (input.accountId === undefined) {
        // Only an explicit Check status settles the submit lock: a terminal
        // `eligible` re-opens submit, `checked_in` removes it, and any queued
        // or non-eligible answer leaves submit locked until the next explicit
        // status.
        if (terminal && result.summary.result === 'eligible') {
          setNeedsStatusCheck(false)
        } else if (!(terminal && result.summary.result === 'checked_in')) {
          setNeedsStatusCheck(true)
        }
      }
      client.setQueryData(queryKey, result.summary)
      if (terminal) {
        void client.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
        void client.invalidateQueries({
          queryKey: channelsQueryKeys.detail(props.channelId),
          exact: true,
        })
      }
    },
    onError: (error, input) => {
      if (!alive.current || operation.current !== input.controller) return
      if (input.controller.signal.aborted) return
      if (input.action === 'submit') setNeedsStatusCheck(true)
      const status = getServerErrorStatus(error) ?? 0
      if (status === 409) {
        // Same-scope 409 erases the stale binding and shows the setup prompt.
        client.setQueryData(queryKey, null)
        void client.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
        void client.invalidateQueries({
          queryKey: channelsQueryKeys.detail(props.channelId),
          exact: true,
        })
        return
      }
      if (status === 403 || status === 404) {
        // NotFound/forbidden is not a binding problem: drop every cached
        // action for this scope, then re-read so the GET error shows the
        // unavailable state without opening the binding prompt.
        void client.cancelQueries({ queryKey, exact: true })
        void client.resetQueries({
          queryKey,
          exact: true,
          predicate: () => true,
        })
        void summaryQuery.refetch()
        return
      }
      // A timed-out POST is not replayed. Only the GET reads the durable
      // queue; a later explicit status request can reconcile the submit.
      void summaryQuery.refetch()
    },
    onSettled: (_data, _error, input) => {
      if (operation.current !== input.controller) return
      operation.current = null
      setOperating(false)
      if (!alive.current) return
      setOperationSettled((value) => value + 1)
    },
  })

  const summary = summaryQuery.data
  const pending = Boolean(summary?.pending_action)
  const hasSummary = Boolean(summary) && !summaryQuery.isError
  const canSubmit =
    summary?.result === 'eligible' && !pending && !needsStatusCheck
  // The account directory is root-only on the server; only request it when
  // the bound summary is missing and the operator may bind.
  // Only the bindable unconfigured state (409 -> null) may load accounts; a
  // 403/404 failure renders the unavailable state and never opens binding.
  const showBinder =
    props.canBind &&
    summary === null &&
    !summaryQuery.isError &&
    !summaryQuery.isPending

  // When exactly one active account matches the channel site address, bind
  // it automatically once; several matches leave the choice to the operator.
  const handleAccountList = (rows: BindableAccount[]): void => {
    if (!showBinder || autoBindRef.current) return
    const matches = accountsMatchingSite(rows, props.siteUrl)
    if (matches.length !== 1) return
    autoBindRef.current = true
    window.setTimeout(() => {
      if (!alive.current || !canBindRef.current) return
      void bindAccount(matches[0].id)
    }, 0)
  }

  // When a queued read settles (pending_action clears), refresh the channel
  // list and details so channel balance, derived from a check, is re-read.
  // Submit never unlocks here unless the worker itself reports checked_in;
  // only an explicit status read re-opens submit.
  const settledPendingRef = useRef(false)
  useEffect(() => {
    if (!summary || summaryQuery.isError) return
    if (pending) {
      settledPendingRef.current = true
      return
    }
    if (!settledPendingRef.current) return
    settledPendingRef.current = false
    void client.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
    void client.invalidateQueries({
      queryKey: channelsQueryKeys.detail(props.channelId),
      exact: true,
    })
  }, [
    client,
    pending,
    props.channelId,
    queryKey,
    summary,
    summaryQuery.isError,
  ])

  function start(
    action: CheckinAction,
    accountId?: number,
    proof?: string
  ): void {
    if (
      !props.canOperate ||
      operation.current ||
      request.isPending ||
      pending ||
      (action === 'submit' && (!hasSummary || !canSubmit))
    ) {
      return
    }
    const controller = new AbortController()
    operation.current = controller
    setOperating(true)
    request.mutate({ action, controller, accountId, proof })
  }

  // Binding an account to a channel is a sensitive channel change: the
  // server requires a fresh step-up proof for the exact account. Ask for it
  // before the status request, and only send the request once it is issued.
  // Selecting an account or auto-binding a unique site match binds directly:
  // the console no longer asks for a second verification dialog.
  async function bindAccount(accountId: number): Promise<void> {
    if (
      !props.canOperate ||
      operation.current ||
      request.isPending ||
      pending
    ) {
      return
    }
    try {
      const proof = await requestVerification({
        scope: 'admin.account.manage',
        context: { action: 'update', ids: [accountId] },
        title: t('Verify to bind the site account'),
        description: t(
          'Use Passkey or 2FA to confirm your identity before binding this account to the channel.'
        ),
      })
      if (!proof || !alive.current || operation.current) return
      start('status', accountId, proof.proof_token)
    } catch (error) {
      handleServerError(AuthOperationError.from(error))
    }
  }

  let body = null
  if (summaryQuery.isPending) {
    body = <LoadingState size='sm' className='min-h-16' />
  } else if (summaryQuery.isError) {
    body = (
      <ErrorState
        className='min-h-0 py-2'
        title={t('Check-in status unavailable')}
        description={getServerErrorMessage(summaryQuery.error)}
        onRetry={() => void summaryQuery.refetch()}
      />
    )
  } else if (summary === null) {
    body = (
      <div className='space-y-2'>
        <p role='status' className='text-muted-foreground text-sm'>
          {t(
            'This site check-in is not configured. Bind an authorized account before using it.'
          )}
        </p>
        {showBinder ? (
          <div className='flex flex-wrap gap-2'>
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() => setCreateSiteAccount(true)}
            >
              {t('Add site account')}
            </Button>
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() => setImportFromTool(true)}
            >
              {t('Import from check-in tool')}
            </Button>
          </div>
        ) : null}
        {showBinder ? (
          <ChannelCheckinAccounts
            siteType={props.siteType}
            selected={selectedAccount}
            onSelect={setSelectedAccount}
            onListed={handleAccountList}
            disabled={
              request.isPending || pending || operating || verification.isActive
            }
            onBind={(accountId) => {
              setSelectedAccount('')
              void bindAccount(accountId)
            }}
            bindLabel={
              request.isPending && request.variables?.action === 'status'
                ? t('Checking...')
                : t('Bind account and continue')
            }
          />
        ) : null}
      </div>
    )
  } else if (summary) {
    body = <CheckinSummary summary={summary} />
  }

  // An unavailable summary (403/404) has no actions; its GET error is shown
  // by the ErrorState above. A failed POST keeps its own message while the
  // summary is readable. The lock notice stays visible while the operator
  // still has to confirm the outcome with an explicit status read.
  let errorMessage = ''
  if (hasSummary) {
    if (needsStatusCheck) {
      errorMessage = t(
        'Check-in request could not be confirmed. Check status before submitting again.'
      )
    } else if (request.isError) {
      errorMessage = getServerErrorMessage(request.error)
    }
  }

  return (
    <section
      aria-label={t('Channel check-in')}
      className='min-w-0 space-y-3 rounded-lg border p-3'
    >
      <div className='flex min-w-0 flex-wrap items-center justify-between gap-2'>
        <h3 className='text-sm font-medium'>{t('Channel check-in')}</h3>
      </div>
      {body}
      {hasSummary ? (
        <div className='flex min-w-0 flex-wrap gap-2'>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={
              !props.canOperate || request.isPending || pending || !hasSummary
            }
            onClick={() => start('status')}
          >
            {request.isPending && request.variables?.action === 'status'
              ? t('Checking...')
              : t('Check status')}
          </Button>
          <Button
            type='button'
            size='sm'
            disabled={
              !props.canOperate ||
              request.isPending ||
              pending ||
              !summary ||
              !hasSummary ||
              !canSubmit
            }
            onClick={() => start('submit')}
          >
            {request.isPending && request.variables?.action === 'submit'
              ? t('Checking...')
              : t('Check in')}
          </Button>
        </div>
      ) : null}
      {errorMessage ? (
        <p role='alert' className='text-destructive text-xs wrap-anywhere'>
          {errorMessage}
        </p>
      ) : null}
      <SecureVerificationDialog {...verification.dialogProps} />
      {createSiteAccount && props.canBind ? (
        <AccountsMutateDrawer
          key={`checkin-site-create-${props.siteType}-${props.siteUrl ?? ''}`}
          initialPlatform={props.siteType}
          initialSiteUrl={props.siteUrl}
          onClose={() => setCreateSiteAccount(false)}
        />
      ) : null}
      {importFromTool && props.canBind ? (
        <AccountsImportDialog onClose={() => setImportFromTool(false)} />
      ) : null}
    </section>
  )
}
