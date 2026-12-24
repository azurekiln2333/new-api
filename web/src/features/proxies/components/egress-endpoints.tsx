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
import { Pencil, TestTube2 } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { DataTableRowActionMenu } from '@/components/data-table/core/row-action-menu'
import { ErrorState } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  DropdownMenuItem,
  DropdownMenuShortcut,
} from '@/components/ui/dropdown-menu'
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
import { useMediaQuery } from '@/hooks/use-media-query'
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
  EgressIdError,
  updateEgressEndpointDomain,
} from '../egress-api'
import { useProxySession } from '../hooks/use-proxy-session'
import {
  egressFailureText,
  egressInstanceOnline,
  egressLastChecked,
  egressLastSuccess,
  egressNodeOffline,
  egressNodeStatus,
  egressReachText,
  readEgressVisibility,
  writeEgressVisibility,
  type EgressVisibility,
} from '../lib/egress-display'
import {
  clusterEndpointDomain,
  validateClusterDomain,
} from '../lib/proxy-display'

const REACH_CLASS_NAME: Record<'online' | 'offline', string> = {
  online:
    'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300',
  offline:
    'bg-amber-50 text-amber-700 dark:bg-amber-500/15 dark:text-amber-300',
}

const REACH_DOT_CLASS_NAME: Record<'online' | 'offline', string> = {
  online: 'bg-emerald-500',
  offline: 'bg-amber-500',
}

const VISIBILITY_GROUP_CLASS =
  'bg-muted h-8 max-w-full shrink-0 overflow-x-auto rounded-lg p-[3px]'
const VISIBILITY_ITEM_CLASS =
  'text-muted-foreground hover:text-foreground aria-pressed:bg-background aria-pressed:text-foreground dark:aria-pressed:bg-input/40 h-full gap-1.5 rounded-md px-2.5 hover:bg-transparent aria-pressed:shadow-none'
const VISIBILITY_COUNT_CLASS =
  'bg-foreground/[0.06] group-aria-pressed/toggle:bg-primary/10 group-aria-pressed/toggle:text-primary min-w-5 rounded-full px-1.5 text-center text-xs tabular-nums'

const NATURAL_NAME_COLLATOR = new Intl.Collator(undefined, {
  numeric: true,
  sensitivity: 'base',
})

/**
 * Whether the row is the instance serving this browser. The directory's own
 * `is_local` flag wins; otherwise the row matches when its node name equals the
 * instance list's `self` identity (the same rule the system-info list uses).
 */
function endpointLocal(endpoint: EgressEndpoint, selfNodeName?: string) {
  if (endpoint.is_local === true) return true
  if (endpoint.is_local === false || !selfNodeName) return false
  return endpoint.source_key === selfNodeName
}

/**
 * The egress node table: online/stale visibility toggle persisted in
 * localStorage, keyword search, batch test and batch domain edit. Rows keep
 * the order the API returned (the system instance order); a polling refresh
 * never replaces a domain draft that is being edited.
 *
 * Reachability is decided by the instance heartbeat first and the standalone
 * domain second, the same rule as the system-instance heartbeat check.
 */
export function EgressEndpointsPanel(props: {
  endpoints: EgressEndpoint[]
  /** Node-name to instance master flag, from the system-instance list. */
  masterNodes?: ReadonlySet<string>
  /** Node name of the instance serving this browser; tags the Local row. */
  selfNodeName?: string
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
  const mobile = useMediaQuery('(max-width: 639px)')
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
  const loaded = props.loaded ?? !props.isIncomplete
  // The directory order is the system-instance order: the master instance
  // first, then natural name order. An explicit master flag on a row wins; the
  // node-name set covers servers that only mark the role on the instance list.
  const masterNames = props.masterNodes
  const endpoints = [...props.endpoints].sort((left, right) => {
    const leftMaster =
      left.is_master === true || masterNames?.has(left.source_key) === true
    const rightMaster =
      right.is_master === true || masterNames?.has(right.source_key) === true
    if (leftMaster !== rightMaster) return leftMaster ? -1 : 1
    return NATURAL_NAME_COLLATOR.compare(
      left.name || left.source_key,
      right.name || right.source_key
    )
  })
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

  // One rule decides counts, filtering and the hidden set: a node is online
  // while its instance heartbeat is fresh, so live nodes that were never
  // probed stay listed and only stale ones are hidden by default.
  const offlineCount = endpoints.filter(egressNodeOffline).length
  const onlineCount = endpoints.length - offlineCount
  // Only an empty directory is a loading state; a refresh keeps the rows.
  const loadingEmpty = props.isPending && endpoints.length === 0
  const needle = keyword.trim().toLowerCase()
  const visible = endpoints.filter((endpoint) => {
    if (visibility === 'online' && egressNodeOffline(endpoint)) return false
    if (!needle) return true
    return [
      endpoint.name,
      endpoint.source_key,
      endpoint.relay_url,
      endpoint.exit_ip ?? '',
      endpoint.region ?? '',
      endpoint.observed_by ?? '',
      egressReachText(endpoint, t),
    ]
      .join(' ')
      .toLowerCase()
      .includes(needle)
  })
  const rowCells = (
    endpoint: EgressEndpoint,
    options?: { master?: boolean; local?: boolean }
  ) => ({
    endpoint,
    master: options?.master === true,
    local: options?.local === true,
    groupNames: props.groupNames,
    locale,
    testing: testingIds.has(endpoint.id),
    testError: testErrors[endpoint.id] ?? '',
    editing: editingId === endpoint.id,
    onEditingChange: (editing: boolean) =>
      setEditingId(editing ? endpoint.id : null),
    onTest: () => props.onTest?.(endpoint),
    onDomainSaved: (domain: string) =>
      props.onDomainSaved?.(endpoint, domain, 'inline'),
  })

  return (
    <section
      aria-busy={props.isPending}
      className='bg-card flex min-w-0 flex-none shrink-0 flex-col rounded-lg border shadow-none'
    >
      <div className='flex min-h-9 flex-col gap-2 border-b px-4 py-2 sm:flex-row sm:items-center sm:justify-between'>
        <div className='flex min-w-0 flex-1 flex-wrap items-center gap-2'>
          <Input
            value={keyword}
            onChange={(event) => setKeyword(event.target.value)}
            placeholder={t('Search nodes, domains, regions...')}
            aria-label={t('Search egress nodes')}
            className='h-8 max-w-[240px] min-w-0 flex-1 sm:max-w-[320px]'
          />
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
            <ToggleGroupItem value='all' className={VISIBILITY_ITEM_CLASS}>
              {t('All')}{' '}
              <span className={VISIBILITY_COUNT_CLASS}>
                {formatNumber(endpoints.length, locale)}
              </span>
            </ToggleGroupItem>
            <ToggleGroupItem value='online' className={VISIBILITY_ITEM_CLASS}>
              {t('Show stale')}{' '}
              <span className={VISIBILITY_COUNT_CLASS}>
                {formatNumber(offlineCount, locale)}
              </span>
            </ToggleGroupItem>
          </ToggleGroup>
          <span className='text-muted-foreground text-xs tabular-nums'>
            {t('{{online}} online', {
              online: formatNumber(onlineCount, locale),
            })}
          </span>
        </div>
        <div className='flex shrink-0 flex-wrap items-center gap-2'>
          {props.onBulkEditDomains && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={props.onBulkEditDomains}
            >
              {t('Edit domains')}
            </Button>
          )}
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
      {!loadingEmpty && visible.length > 0 && mobile && (
        <ul className='divide-y'>
          {visible.map((endpoint) => (
            <li key={endpoint.id} className='px-3 py-2.5'>
              <MobileEndpointCard
                {...rowCells(endpoint, {
                  master:
                    endpoint.is_master === true ||
                    masterNames?.has(endpoint.source_key) === true,
                  local: endpointLocal(endpoint, props.selfNodeName),
                })}
              />
            </li>
          ))}
        </ul>
      )}
      {!loadingEmpty && visible.length > 0 && !mobile && (
        <StaticDataTable
          tableClassName='w-full table-fixed'
          className='rounded-none border-0 border-t'
        >
          <TableHeader>
            <TableRow className='bg-muted/40 hover:bg-muted/40'>
              <TableHead className='h-9 px-4 text-xs'>{t('Node')}</TableHead>
              <TableHead className='h-9 w-[220px] px-4 text-xs'>
                {t('Status')}
              </TableHead>
              <TableHead className='h-9 w-[96px] px-4 text-right text-xs'>
                {t('Latency')}
              </TableHead>
              <TableHead className='h-9 w-[120px] px-4 text-xs'>
                {t('Last checked')}
              </TableHead>
              <TableHead className='h-9 w-[180px] px-4 text-xs'>
                {t('Region groups')}
              </TableHead>
              <TableHead className='h-9 w-[88px] pr-4 text-right text-xs'>
                {t('Actions')}
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {visible.map((endpoint) => (
              <EndpointTableRow
                key={endpoint.id}
                {...rowCells(endpoint, {
                  master:
                    endpoint.is_master === true ||
                    masterNames?.has(endpoint.source_key) === true,
                  local: endpointLocal(endpoint, props.selfNodeName),
                })}
              />
            ))}
          </TableBody>
        </StaticDataTable>
      )}
    </section>
  )
}

/**
 * Shared reachability badge: the status word sits on a dot whose colour
 * follows the word. The full probe detail is available on hover.
 */
function ReachBadge(props: { endpoint: EgressEndpoint }) {
  const { t } = useTranslation()
  const { endpoint } = props
  const { reach } = egressNodeStatus(endpoint)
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
            className={cn('gap-1.5 whitespace-nowrap', REACH_CLASS_NAME[reach])}
          >
            <span
              className={cn(
                'size-1.5 rounded-full',
                REACH_DOT_CLASS_NAME[reach]
              )}
              aria-hidden='true'
            />
            {egressReachText(endpoint, t)}
          </Badge>
        </TooltipTrigger>
        {tooltip && (
          <TooltipContent className='text-xs whitespace-pre-line'>
            {tooltip}
          </TooltipContent>
        )}
      </Tooltip>
    </TooltipProvider>
  )
}

/**
 * The second line under the status word: a domain warning or the "no domain"
 * hint. Only rendered when the node is live and the domain needs attention;
 * an online node with a working domain has no second line.
 */
function DomainHint(props: { endpoint: EgressEndpoint }) {
  const { t } = useTranslation()
  const status = egressNodeStatus(props.endpoint)
  if (status.hint === 'none') return null
  if (status.hint === 'unset') {
    return (
      <p className='text-muted-foreground mt-1 line-clamp-2 text-[11px]'>
        {t('No domain. Cannot forward.')}
      </p>
    )
  }
  if (status.hint === 'checking') {
    return (
      <p className='text-muted-foreground mt-1 text-[11px]'>
        {t('Checking domain')}
      </p>
    )
  }
  return (
    <p className='text-destructive mt-1 line-clamp-2 text-[11px]'>
      {t('Domain unreachable: {{reason}}', {
        reason: egressFailureText(props.endpoint, t),
      })}
    </p>
  )
}

/**
 * A node's name row: the display name plus the small tags that explain where
 * it runs (master, local, or a non-instance kind).
 */
function NodeName(props: {
  endpoint: EgressEndpoint
  master?: boolean
  local?: boolean
}) {
  const { t } = useTranslation()
  const { endpoint } = props
  return (
    <div className='flex min-w-0 items-center gap-1.5'>
      <span className='min-w-0 truncate text-sm font-medium'>
        {endpoint.name || endpoint.source_key}
      </span>
      {props.master && (
        <Badge variant='outline' className='h-5 shrink-0 px-1.5 text-[11px]'>
          {t('Master')}
        </Badge>
      )}
      {props.local && (
        <Badge variant='outline' className='h-5 shrink-0 px-1.5 text-[11px]'>
          {t('Local')}
        </Badge>
      )}
      {endpoint.kind !== 'cluster_node' && (
        <Badge variant='secondary' className='h-5 shrink-0 px-1.5 text-[11px]'>
          {endpoint.kind === 'proxy'
            ? t('External proxy')
            : t('Managed engine node')}
        </Badge>
      )}
    </div>
  )
}

/** The optional exit IP / region line; omitted when the node has neither. */
function NodeSubtitle(props: { endpoint: EgressEndpoint }) {
  const subtitle = [props.endpoint.exit_ip, props.endpoint.region]
    .filter(Boolean)
    .join(' · ')
  if (!subtitle) return null
  return (
    <div className='text-muted-foreground truncate font-mono text-[11px]'>
      {subtitle}
    </div>
  )
}

/**
 * Last probe time, or the heartbeat time when no probe has run yet. The
 * server already turns a missing probe timestamp into the heartbeat time; a
 * row with neither shows nothing instead of a dash.
 */
function LastCheckedCell(props: {
  endpoint: EgressEndpoint
  locale: string | undefined
}) {
  const checked =
    egressLastChecked(props.endpoint) ??
    (egressInstanceOnline(props.endpoint)
      ? (props.endpoint.heartbeat_at ?? null)
      : null)
  if (checked === null) return null
  return (
    <span title={formatTimestampToDate(checked)}>
      {formatTimestampRelative(checked, 'seconds', props.locale)}
    </span>
  )
}

/** Latency only once a probe measured it; a failure shows the reason above. */
function latencyText(endpoint: EgressEndpoint, locale: string | undefined) {
  if (endpoint.latency_ms === null || endpoint.latency_ms === undefined) {
    return null
  }
  return `${formatNumber(endpoint.latency_ms, locale)} ms`
}

/** Region group badges; an empty list renders nothing. */
function GroupBadges(props: {
  endpoint: EgressEndpoint
  groupNames?: ReadonlyMap<string, string>
}) {
  if (props.endpoint.group_ids.length === 0) return null
  return (
    <div className='flex min-w-0 flex-wrap items-center gap-1'>
      {props.endpoint.group_ids.map((id) => (
        <Badge key={id} variant='outline' className='h-5 px-1.5 text-[11px]'>
          {props.groupNames?.get(id) ?? `#${id}`}
        </Badge>
      ))}
    </div>
  )
}

/**
 * Row actions in the same shape as the API keys page: a horizontal strip of
 * ghost icon buttons (Test, Edit domain) and the overflow menu. The test
 * button spins in place while a probe runs; the overflow menu keeps the less
 * common path and destructive entries.
 */
function EndpointRowActions(props: {
  endpoint: EgressEndpoint
  testing: boolean
  onTest: () => void
  onEditDomain: () => void
  editDomainDisabled: boolean
}) {
  const { t } = useTranslation()
  const name = props.endpoint.name || props.endpoint.source_key
  return (
    <div className='flex items-center justify-end gap-1'>
      <TooltipProvider delay={100}>
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='ghost'
                size='icon-sm'
                disabled={!props.endpoint.enabled || props.testing}
                aria-label={t('Test {{name}}', { name })}
                onClick={props.onTest}
              />
            }
          >
            {props.testing ? (
              <Spinner
                className='size-4'
                aria-hidden='true'
                data-testid='egress-test-spinner'
              />
            ) : (
              <TestTube2 className='size-4' aria-hidden='true' />
            )}
          </TooltipTrigger>
          <TooltipContent>{t('Test')}</TooltipContent>
        </Tooltip>
      </TooltipProvider>
      <TooltipProvider delay={100}>
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='ghost'
                size='icon-sm'
                disabled={props.editDomainDisabled}
                aria-label={t('Edit domain row {{name}}', { name })}
                onClick={props.onEditDomain}
              />
            }
          >
            <Pencil className='size-4' aria-hidden='true' />
          </TooltipTrigger>
          <TooltipContent>{t('Edit domain')}</TooltipContent>
        </Tooltip>
      </TooltipProvider>
      <DataTableRowActionMenu ariaLabel={t('Open menu')} modal={false}>
        <DropdownMenuItem
          disabled={!props.endpoint.enabled || props.testing}
          onClick={props.onTest}
        >
          {t('Test')}
          <DropdownMenuShortcut>
            <TestTube2 className='size-4' aria-hidden='true' />
          </DropdownMenuShortcut>
        </DropdownMenuItem>
        <DropdownMenuItem
          disabled={props.editDomainDisabled}
          onClick={props.onEditDomain}
        >
          {t('Edit domain')}
          <DropdownMenuShortcut>
            <Pencil className='size-4' aria-hidden='true' />
          </DropdownMenuShortcut>
        </DropdownMenuItem>
      </DataTableRowActionMenu>
    </div>
  )
}

/**
 * One table row. The domain is edited in the node cell's second line: Enter
 * saves, Esc cancels, an empty value clears the domain. A polling refresh
 * while the admin is typing updates the probe fields but never the draft.
 */
function EndpointTableRow(props: {
  endpoint: EgressEndpoint
  master?: boolean
  local?: boolean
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
  const latency = latencyText(endpoint, props.locale)
  const canEditDomain = endpoint.kind === 'cluster_node'
  return (
    <TableRow className='hover:bg-muted/30 h-[52px]'>
      <TableCell className='max-w-0 px-4 py-2 align-middle'>
        <div className='flex min-w-0 flex-col gap-0.5'>
          <NodeName
            endpoint={endpoint}
            master={props.master}
            local={props.local}
          />
          {props.editing ? null : <NodeSubtitle endpoint={endpoint} />}
          <DomainCell
            endpoint={endpoint}
            editing={props.editing}
            onEditingChange={props.onEditingChange}
            onSaved={props.onDomainSaved}
          />
        </div>
      </TableCell>
      <TableCell className='px-4 py-2 align-middle'>
        <ReachBadge endpoint={endpoint} />
        <DomainHint endpoint={endpoint} />
        {props.testError && (
          <p role='alert' className='text-destructive mt-1 text-[11px]'>
            {t('Test failed: {{reason}}', { reason: props.testError })}
          </p>
        )}
      </TableCell>
      <TableCell className='px-4 py-2 text-right align-middle'>
        {latency && (
          <span className='font-mono text-xs tabular-nums'>{latency}</span>
        )}
      </TableCell>
      <TableCell className='text-muted-foreground px-4 py-2 align-middle text-xs whitespace-nowrap'>
        <LastCheckedCell endpoint={endpoint} locale={props.locale} />
      </TableCell>
      <TableCell className='px-4 py-2 align-middle'>
        <GroupBadges endpoint={endpoint} groupNames={props.groupNames} />
      </TableCell>
      <TableCell className='px-4 py-2 text-right align-middle'>
        <EndpointRowActions
          endpoint={endpoint}
          testing={props.testing}
          onTest={props.onTest}
          onEditDomain={() => props.onEditingChange(true)}
          editDomainDisabled={!canEditDomain}
        />
      </TableCell>
    </TableRow>
  )
}

/**
 * Mobile card: name and status share the first line, the key numbers the
 * second, then the domain and the horizontal icon actions. One layout, no
 * horizontal scroll at 390px.
 */
function MobileEndpointCard(props: {
  endpoint: EgressEndpoint
  master?: boolean
  local?: boolean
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
  const latency = latencyText(endpoint, props.locale)
  const canEditDomain = endpoint.kind === 'cluster_node'
  const checked = egressLastChecked(endpoint) ?? endpoint.heartbeat_at ?? null
  return (
    <article className='flex min-w-0 flex-col gap-1.5'>
      <div className='flex min-w-0 items-start justify-between gap-2'>
        <div className='flex min-w-0 flex-1 flex-col gap-0.5'>
          <NodeName
            endpoint={endpoint}
            master={props.master}
            local={props.local}
          />
          <NodeSubtitle endpoint={endpoint} />
        </div>
        <ReachBadge endpoint={endpoint} />
      </div>
      <DomainHint endpoint={endpoint} />
      {props.testError && (
        <p role='alert' className='text-destructive text-[11px]'>
          {t('Test failed: {{reason}}', { reason: props.testError })}
        </p>
      )}
      <div className='text-muted-foreground flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-xs'>
        {latency && <span className='font-mono tabular-nums'>{latency}</span>}
        {checked !== null && (
          <span title={formatTimestampToDate(checked)}>
            {formatTimestampRelative(checked, 'seconds', props.locale)}
          </span>
        )}
        <GroupBadges endpoint={endpoint} groupNames={props.groupNames} />
      </div>
      <DomainCell
        endpoint={endpoint}
        editing={props.editing}
        onEditingChange={props.onEditingChange}
        onSaved={props.onDomainSaved}
      />
      <EndpointRowActions
        endpoint={endpoint}
        testing={props.testing}
        onTest={props.onTest}
        onEditDomain={() => props.onEditingChange(true)}
        editDomainDisabled={!canEditDomain}
      />
    </article>
  )
}

/**
 * Domain line: the current domain opens in an inline input on click; empty
 * domains show a light "Set domain" control. Enter saves, Esc cancels, and
 * the value may be cleared. Saving uses the browser session only.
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
    if (props.endpoint.kind !== 'cluster_node') return null
    if (!current) {
      return (
        <button
          type='button'
          className='text-muted-foreground hover:text-foreground w-fit max-w-full truncate rounded text-left text-xs underline-offset-4 hover:underline focus-visible:ring-2 focus-visible:outline-none'
          onClick={startEdit}
          aria-label={t('Set domain')}
        >
          {t('Set domain')}
        </button>
      )
    }
    return (
      <button
        type='button'
        className='block max-w-full truncate rounded text-left font-mono text-xs underline-offset-4 hover:underline focus-visible:ring-2 focus-visible:outline-none'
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
      className='flex min-w-0 flex-col gap-1'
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
