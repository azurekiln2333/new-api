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
import { FlaskConical } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable, RowIconActions } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import {
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { toIntlLocale } from '@/i18n/languages'
import {
  formatNumber,
  formatTimestampRelative,
  formatTimestampToDate,
} from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import {
  type EgressEndpoint,
  type EgressProbeState,
  EgressIdError,
  updateEgressEndpointDomain,
} from '../egress-api'
import { useProxySession } from '../hooks/use-proxy-session'
import {
  egressFailureText,
  egressLastChecked,
  egressLastSuccess,
  egressProbeFailed,
  egressProbeState,
  egressProbeStateText,
  readEgressVisibility,
  writeEgressVisibility,
  type EgressVisibility,
} from '../lib/egress-display'
import {
  clusterEndpointDomain,
  validateClusterDomain,
} from '../lib/proxy-display'

const STATUS_CLASS_NAME: Record<EgressProbeState, string> = {
  online:
    'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300',
  syncing: 'bg-sky-50 text-sky-700 dark:bg-sky-500/15 dark:text-sky-300',
  failed: 'bg-destructive/10 text-destructive dark:bg-destructive/20',
  unknown: 'bg-muted text-muted-foreground',
}

const STATUS_DOT_CLASS_NAME: Record<EgressProbeState, string> = {
  online: 'bg-emerald-500',
  syncing: 'bg-sky-500',
  failed: 'bg-destructive',
  unknown: 'bg-muted-foreground/50',
}

const VISIBILITY_GROUP_CLASS =
  'bg-muted h-8 max-w-full shrink-0 overflow-x-auto rounded-lg p-[3px]'
const VISIBILITY_ITEM_CLASS =
  'text-muted-foreground hover:text-foreground aria-pressed:bg-background aria-pressed:text-foreground dark:aria-pressed:bg-input/40 h-full gap-1.5 rounded-md px-2.5 hover:bg-transparent aria-pressed:shadow-none'
const VISIBILITY_COUNT_CLASS =
  'bg-foreground/[0.06] group-aria-pressed/toggle:bg-primary/10 group-aria-pressed/toggle:text-primary min-w-5 rounded-full px-1.5 text-center text-xs tabular-nums'

/**
 * The egress node table: online/all visibility toggle persisted in
 * localStorage, keyword search, batch test and batch domain edit. Rows keep
 * the order the API returned (the system instance order); a polling refresh
 * never replaces a domain draft that is being edited.
 */
export function EgressEndpointsPanel(props: {
  endpoints: EgressEndpoint[]
  isPending: boolean
  isError: boolean
  isIncomplete?: boolean
  /** True only after a complete directory was loaded. */
  loaded?: boolean
  groupNames?: ReadonlyMap<string, string>
  onRetry: () => void
  testingIds?: ReadonlySet<string>
  testErrors?: Readonly<Record<string, string>>
  testingBatch?: boolean
  onTest?: (endpoint: EgressEndpoint) => void
  onTestAll?: () => void
  onDomainSaved?: (
    endpoint: EgressEndpoint,
    domain: string,
    source: 'inline' | 'batch'
  ) => void
  onBulkEditDomains?: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [visibility, setVisibility] = useState<EgressVisibility>(() =>
    readEgressVisibility()
  )
  const [keyword, setKeyword] = useState('')
  const [editingId, setEditingId] = useState<string | null>(null)
  const testingIds = props.testingIds ?? new Set<string>()
  const testErrors = props.testErrors ?? {}

  const changeVisibility = (next: EgressVisibility) => {
    setVisibility(next)
    writeEgressVisibility(next)
  }

  if (props.isError) {
    return (
      <ErrorState
        title={t('Failed to load egress endpoints')}
        onRetry={props.onRetry}
      />
    )
  }
  const endpoints = props.endpoints
  const loaded = props.loaded ?? !props.isIncomplete
  if (!props.isPending && endpoints.length === 0) {
    return (
      <div className='space-y-1 p-4'>
        {props.isIncomplete && (
          <p className='text-destructive text-xs' role='alert'>
            {t(
              'Egress catalog is incomplete: some nodes or groups were not loaded'
            )}
          </p>
        )}
        <p className='text-muted-foreground text-sm'>
          {loaded
            ? t('No egress endpoints registered yet.')
            : t('Egress catalog is not loaded yet')}
        </p>
      </div>
    )
  }

  const failedCount = endpoints.filter(egressProbeFailed).length
  const onlineCount = endpoints.length - failedCount
  // Only an empty directory is a loading state; a refresh keeps the rows.
  const loadingEmpty = props.isPending && endpoints.length === 0
  const needle = keyword.trim().toLowerCase()
  const visible = endpoints.filter((endpoint) => {
    if (visibility === 'online' && egressProbeFailed(endpoint)) return false
    if (!needle) return true
    return [
      endpoint.name,
      endpoint.source_key,
      endpoint.relay_url,
      endpoint.exit_ip ?? '',
      endpoint.region ?? '',
      endpoint.observed_by ?? '',
      egressProbeStateText(endpoint, t),
      egressFailureText(endpoint, t),
    ]
      .join(' ')
      .toLowerCase()
      .includes(needle)
  })

  return (
    <section
      aria-busy={props.isPending}
      className='bg-card flex min-h-0 min-w-0 flex-col overflow-hidden rounded-lg border shadow-none'
    >
      <div className='flex min-h-9 flex-col gap-2 border-b px-4 py-2 sm:flex-row sm:items-center sm:justify-between'>
        <div className='flex min-w-0 flex-1 flex-wrap items-center gap-2'>
          <ToggleGroup
            value={[visibility]}
            onValueChange={(value) => {
              const next = value[0]
              if (next !== 'online' && next !== 'all') return
              changeVisibility(next)
            }}
            aria-label={t('Filter egress nodes by status')}
            spacing={1}
            className={VISIBILITY_GROUP_CLASS}
          >
            <ToggleGroupItem value='online' className={VISIBILITY_ITEM_CLASS}>
              {t('Online')}{' '}
              <span className={VISIBILITY_COUNT_CLASS}>
                {formatNumber(onlineCount, locale)}
              </span>
            </ToggleGroupItem>
            <ToggleGroupItem value='all' className={VISIBILITY_ITEM_CLASS}>
              {t('All')}{' '}
              <span className={VISIBILITY_COUNT_CLASS}>
                {formatNumber(endpoints.length, locale)}
              </span>
              {failedCount > 0 ? (
                <span
                  className='bg-destructive/10 text-destructive min-w-5 rounded-full px-1.5 text-center text-xs tabular-nums'
                  title={t('Failed nodes')}
                >
                  {formatNumber(failedCount, locale)}
                </span>
              ) : null}
            </ToggleGroupItem>
          </ToggleGroup>
          <Input
            value={keyword}
            onChange={(event) => setKeyword(event.target.value)}
            placeholder={t('Search nodes, domains, regions...')}
            aria-label={t('Search egress nodes')}
            className='h-8 max-w-[240px] min-w-0 flex-1 sm:max-w-[320px]'
          />
        </div>
        <div className='flex shrink-0 flex-wrap items-center gap-2'>
          {props.onTestAll && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={props.testingBatch || testingIds.size > 0}
              onClick={props.onTestAll}
            >
              {props.testingBatch && (
                <Spinner className='size-3.5' aria-hidden='true' />
              )}
              {t('Test all')}
            </Button>
          )}
          {props.onBulkEditDomains && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={props.onBulkEditDomains}
            >
              {t('Batch edit domains')}
            </Button>
          )}
        </div>
      </div>
      {props.isIncomplete && (
        <p className='text-destructive px-4 py-2 text-xs' role='alert'>
          {t(
            'Egress catalog is incomplete: some nodes or groups were not loaded'
          )}
        </p>
      )}
      {loadingEmpty && (
        <p className='text-muted-foreground p-4 text-sm'>{t('Loading...')}</p>
      )}
      {!loadingEmpty && visible.length === 0 && (
        <p className='text-muted-foreground p-4 text-sm'>
          {t('No egress nodes match the current filter.')}
        </p>
      )}
      {!loadingEmpty && visible.length > 0 && (
        <StaticDataTable
          tableClassName='min-w-[1080px]'
          className='rounded-none border-0 border-t'
        >
          <TableHeader>
            <TableRow className='bg-muted/40 hover:bg-muted/40'>
              <TableHead className='h-9 min-w-[220px] px-4 text-xs'>
                {t('Node')}
              </TableHead>
              <TableHead className='h-9 min-w-[240px] px-4 text-xs'>
                {t('Instance domain')}
              </TableHead>
              <TableHead className='h-9 w-[180px] px-4 text-xs'>
                {t('Status')}
              </TableHead>
              <TableHead className='h-9 w-[100px] px-4 text-xs'>
                {t('Latency')}
              </TableHead>
              <TableHead className='h-9 w-[150px] px-4 text-xs'>
                {t('Last checked')}
              </TableHead>
              <TableHead className='h-9 min-w-[120px] px-4 text-xs'>
                {t('Region groups')}
              </TableHead>
              <TableHead className='h-9 w-[110px] pr-4 text-right text-xs'>
                {t('Actions')}
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {visible.map((endpoint) => (
              <EndpointTableRow
                key={endpoint.id}
                endpoint={endpoint}
                groupNames={props.groupNames}
                locale={locale}
                testing={testingIds.has(endpoint.id)}
                testError={testErrors[endpoint.id] ?? ''}
                editing={editingId === endpoint.id}
                onEditingChange={(editing) =>
                  setEditingId(editing ? endpoint.id : null)
                }
                onTest={() => props.onTest?.(endpoint)}
                onDomainSaved={(domain) =>
                  props.onDomainSaved?.(endpoint, domain, 'inline')
                }
              />
            ))}
          </TableBody>
        </StaticDataTable>
      )}
    </section>
  )
}

/**
 * One table row. The domain cell edits in place: Enter saves, Esc cancels,
 * and an empty value clears the domain. A polling refresh while the admin is
 * typing updates the displayed probe fields but never resets the draft.
 */
function EndpointTableRow(props: {
  endpoint: EgressEndpoint
  groupNames?: ReadonlyMap<string, string>
  locale: string | undefined
  testing: boolean
  testError?: string
  editing: boolean
  onEditingChange: (editing: boolean) => void
  onTest: () => void
  onDomainSaved: (domain: string) => void
}) {
  const { t } = useTranslation()
  const { endpoint } = props
  const subtitle =
    [endpoint.exit_ip, endpoint.region].filter(Boolean).join(' · ') || '-'
  return (
    <TableRow className='hover:bg-muted/30'>
      <TableCell className='px-4 py-2.5 align-middle'>
        <div className='flex min-w-0 items-center gap-2'>
          <div className='min-w-0'>
            <div className='flex min-w-0 flex-wrap items-center gap-1.5'>
              <span className='truncate text-sm font-medium'>
                {endpoint.name || endpoint.source_key}
              </span>
              {endpoint.is_local && (
                <Badge variant='outline' className='h-5 px-1.5 text-[11px]'>
                  {t('Local')}
                </Badge>
              )}
              {endpoint.kind !== 'cluster_node' && (
                <Badge variant='secondary' className='h-5 px-1.5 text-[11px]'>
                  {endpoint.kind === 'proxy'
                    ? t('External proxy')
                    : t('Managed engine node')}
                </Badge>
              )}
            </div>
            <div className='text-muted-foreground truncate font-mono text-[11px]'>
              {subtitle}
            </div>
          </div>
        </div>
      </TableCell>
      <TableCell className='px-4 py-2.5 align-middle'>
        <DomainCell
          endpoint={endpoint}
          editing={props.editing}
          onEditingChange={props.onEditingChange}
          onSaved={props.onDomainSaved}
        />
      </TableCell>
      <TableCell className='px-4 py-2.5 align-middle'>
        <ProbeStatusCell endpoint={endpoint} />
        {props.testError && (
          <p role='alert' className='text-destructive mt-1 text-[11px]'>
            {t('Test failed: {{reason}}', { reason: props.testError })}
          </p>
        )}
      </TableCell>
      <TableCell className='px-4 py-2.5 align-middle'>
        {endpoint.latency_ms === null || endpoint.latency_ms === undefined ? (
          <span className='text-muted-foreground text-xs'>-</span>
        ) : (
          <span className='font-mono text-xs tabular-nums'>
            {formatNumber(endpoint.latency_ms, props.locale)} ms
          </span>
        )}
      </TableCell>
      <TableCell className='text-muted-foreground px-4 py-2.5 align-middle text-xs whitespace-nowrap'>
        <LastCheckedCell endpoint={endpoint} locale={props.locale} />
      </TableCell>
      <TableCell className='px-4 py-2.5 align-middle'>
        <div className='flex flex-wrap items-center gap-1'>
          {endpoint.group_ids.length === 0 ? (
            <span className='text-muted-foreground text-xs'>-</span>
          ) : (
            endpoint.group_ids.map((id) => (
              <Badge
                key={id}
                variant='outline'
                className='h-5 px-1.5 text-[11px]'
              >
                {props.groupNames?.get(id) ?? `#${id}`}
              </Badge>
            ))
          )}
        </div>
      </TableCell>
      <TableCell className='px-4 py-2.5 text-right align-middle'>
        <div className='flex justify-end'>
          <RowIconActions
            menuLabel={t('Actions for {{name}}', {
              name: endpoint.name || endpoint.source_key,
            })}
            actions={[
              {
                id: 'test',
                label: t('Test {{name}}', {
                  name: endpoint.name || endpoint.source_key,
                }),
                icon: props.testing ? (
                  <Spinner
                    className='size-4'
                    aria-hidden='true'
                    data-testid='egress-test-spinner'
                  />
                ) : (
                  <FlaskConical className='size-4' aria-hidden='true' />
                ),
                disabled: !endpoint.enabled,
                pending: props.testing,
                onSelect: props.onTest,
              },
            ]}
          />
        </div>
      </TableCell>
    </TableRow>
  )
}

/** Status badge plus short failure reason; hover shows the full detail. */
function ProbeStatusCell(props: { endpoint: EgressEndpoint }) {
  const { t } = useTranslation()
  const { endpoint } = props
  const state = egressProbeState(endpoint)
  const lastSuccess = egressLastSuccess(endpoint)
  const lastChecked = egressLastChecked(endpoint)
  const tooltip = [
    endpoint.failure_reason
      ? t('Reason: {{reason}}', {
          reason: egressFailureText(endpoint, t),
        })
      : undefined,
    endpoint.failure_detail
      ? t('Detail: {{detail}}', { detail: endpoint.failure_detail })
      : undefined,
    lastSuccess
      ? t('Last success: {{time}}', {
          time: formatTimestampToDate(lastSuccess),
        })
      : undefined,
    endpoint.observed_by
      ? t('Checked by {{node}}', { node: endpoint.observed_by })
      : undefined,
    lastChecked
      ? t('Last checked: {{time}}', {
          time: formatTimestampToDate(lastChecked),
        })
      : undefined,
  ]
    .filter(Boolean)
    .join('\n')
  return (
    <TooltipProvider delay={100}>
      <Tooltip>
        <TooltipTrigger
          render={
            <button
              type='button'
              className='inline-flex max-w-full rounded-full text-left focus-visible:ring-2 focus-visible:outline-none'
              aria-label={t('Probe status for {{name}}', {
                name: endpoint.name || endpoint.source_key,
              })}
            />
          }
        >
          <Badge
            variant='secondary'
            className={cn(
              'gap-1.5 whitespace-nowrap',
              STATUS_CLASS_NAME[state]
            )}
          >
            <span
              className={cn(
                'size-1.5 rounded-full',
                STATUS_DOT_CLASS_NAME[state]
              )}
              aria-hidden='true'
            />
            {egressProbeStateText(endpoint, t)}
            {state === 'failed' && (
              <span className='font-normal'>
                · {egressFailureText(endpoint, t)}
              </span>
            )}
          </Badge>
        </TooltipTrigger>
        <TooltipContent className='text-xs whitespace-pre-line'>
          {tooltip}
        </TooltipContent>
      </Tooltip>
    </TooltipProvider>
  )
}

function LastCheckedCell(props: {
  endpoint: EgressEndpoint
  locale: string | undefined
}) {
  const checked = egressLastChecked(props.endpoint)
  if (checked === null) {
    return <span>-</span>
  }
  return (
    <span title={formatTimestampToDate(checked)}>
      {formatTimestampRelative(checked, 'seconds', props.locale)}
    </span>
  )
}

/**
 * Domain cell: the current domain opens in an inline input on click; empty
 * domains show a "Set domain" button. Enter saves, Esc cancels, and the value
 * may be cleared. Saving uses the browser session only, no step-up proof.
 */
function DomainCell(props: {
  endpoint: EgressEndpoint
  editing: boolean
  onEditingChange: (editing: boolean) => void
  onSaved: (domain: string) => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  // Once a save succeeds the API answer is shown right away; the next catalog
  // refresh replaces it with the server's relay_url.
  const [savedDomain, setSavedDomain] = useState<string | null>(null)
  const current = savedDomain ?? clusterEndpointDomain(props.endpoint)
  const [value, setValue] = useState(current)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const startValue = useRef(current)
  const previousEndpointId = useRef(props.endpoint.id)
  const previousRelayUrl = useRef(props.endpoint.relay_url)
  if (previousEndpointId.current !== props.endpoint.id) {
    previousEndpointId.current = props.endpoint.id
    previousRelayUrl.current = props.endpoint.relay_url
    startValue.current = current
    setSavedDomain(null)
  } else if (previousRelayUrl.current !== props.endpoint.relay_url) {
    // The catalog caught up with the save; drop the local override so later
    // server-side changes are shown again.
    previousRelayUrl.current = props.endpoint.relay_url
    if (savedDomain !== null) setSavedDomain(null)
  }

  const startEdit = () => {
    if (props.endpoint.kind !== 'cluster_node') return
    startValue.current = current
    setValue(current)
    setError('')
    props.onEditingChange(true)
  }

  const cancel = () => {
    setValue(startValue.current)
    setError('')
    props.onEditingChange(false)
  }

  const save = async () => {
    if (busy) return
    const checked = validateClusterDomain(value)
    if (!checked.ok) {
      setError(t(checked.error || 'Invalid domain'))
      return
    }
    setError('')
    setBusy(true)
    try {
      const request = session.beginRequest()
      try {
        await updateEgressEndpointDomain(
          props.endpoint.id,
          checked.domain,
          undefined,
          request.signal
        )
        if (!session.isCurrent()) return
        setSavedDomain(checked.domain)
        props.onEditingChange(false)
        props.onSaved(checked.domain)
      } finally {
        request.finish()
      }
    } catch (caught: unknown) {
      if (session.isCurrent()) {
        setError(
          caught instanceof EgressIdError
            ? t('Egress ID exceeds the safe integer range')
            : getServerErrorMessage(caught, t('Failed to save the domain'))
        )
      }
    } finally {
      if (session.isCurrent()) setBusy(false)
    }
  }

  if (!props.editing) {
    if (props.endpoint.kind !== 'cluster_node') {
      return <span className='text-muted-foreground text-xs'>-</span>
    }
    if (!current) {
      return (
        <Button
          type='button'
          variant='ghost'
          size='sm'
          className='h-7 px-2 text-xs'
          onClick={startEdit}
        >
          {t('Set domain')}
        </Button>
      )
    }
    return (
      <button
        type='button'
        className='block max-w-full truncate rounded px-1 text-left font-mono text-xs underline-offset-4 hover:underline focus-visible:ring-2 focus-visible:outline-none'
        onClick={startEdit}
        aria-label={t('Edit domain {{name}}', {
          name: props.endpoint.source_key || props.endpoint.id,
        })}
        title={current}
      >
        {current}
      </button>
    )
  }

  return (
    <form
      className='flex flex-col gap-1'
      onSubmit={(event) => {
        event.preventDefault()
        void save()
      }}
    >
      <Input
        autoFocus
        value={value}
        onChange={(event) => setValue(event.target.value)}
        onKeyDown={(event) => {
          if (event.key === 'Escape') {
            event.preventDefault()
            cancel()
          }
        }}
        placeholder='hk-1.example.com'
        maxLength={253}
        disabled={busy}
        aria-label={t('Domain')}
        aria-invalid={error ? true : undefined}
        className='h-7 max-w-[220px] font-mono text-xs'
      />
      {error && (
        <p role='alert' className='text-destructive text-[11px]'>
          {error}
        </p>
      )}
      <div className='flex items-center gap-1'>
        <Button
          type='submit'
          size='sm'
          className='h-6 px-2 text-[11px]'
          disabled={busy}
        >
          {busy ? <Spinner className='size-3' aria-hidden='true' /> : t('Save')}
        </Button>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          className='h-6 px-2 text-[11px]'
          disabled={busy}
          onClick={cancel}
        >
          {t('Cancel')}
        </Button>
      </div>
    </form>
  )
}
