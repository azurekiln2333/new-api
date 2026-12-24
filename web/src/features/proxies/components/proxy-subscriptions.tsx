import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronDown, MoreHorizontal, RefreshCw } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Input } from '@/components/ui/input'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  getAllProxyNodes,
  getMihomoSettings,
  getProxyCluster,
  getProxyNodeGroups,
  getProxySubscriptions,
  setProxyNodesEnabledBatched,
} from '../api'
import {
  getEgressEndpoints,
  getEgressGroups,
  selectEgressGroupMember,
  type EgressEndpoint,
  type EgressGroup,
} from '../egress-api'
import { useProxySession } from '../hooks/use-proxy-session'
import type { ProxyNode, ProxySubscription } from '../types'
import { ProxyNodeEnableButton } from './proxy-node-enable-button'

const SORT_STORAGE_KEY = 'proxies.subscription-nodes.sort'
const NODE_PAGE_SIZE = 100
type NodeSortKey = 'name' | 'type' | 'status' | 'latency'
type SortDirection = 'asc' | 'desc'

function readStoredSort(): { key: NodeSortKey; direction: SortDirection } {
  try {
    const raw = window.localStorage.getItem(SORT_STORAGE_KEY)
    if (raw) {
      const parsed = JSON.parse(raw) as { key?: string; direction?: string }
      const key: NodeSortKey =
        parsed.key === 'type' ||
        parsed.key === 'status' ||
        parsed.key === 'latency'
          ? parsed.key
          : 'name'
      const direction: SortDirection =
        parsed.direction === 'desc' ? 'desc' : 'asc'
      return { key, direction }
    }
  } catch {
    // Storage may be unavailable in private mode; fall back to defaults.
  }
  return { key: 'name', direction: 'asc' }
}

function engineStatusLabel(
  node: ProxyNode,
  t: (key: string, options?: Record<string, unknown>) => string
): string {
  const status = node.engine_status ?? 'disabled'
  switch (status) {
    case 'ready':
      return t('Available on {{applied}}/{{total}} instances', {
        applied: node.engine_applied ?? 0,
        total: node.engine_total ?? 0,
      })
    case 'pending':
      return t('Waiting for engine')
    case 'failed':
      return node.engine_reason
        ? t('Failed: {{reason}}', { reason: node.engine_reason })
        : t('Synchronization failed')
    case 'unavailable':
      return t('Engine is not enabled')
    default:
      return t('Not enabled')
  }
}

function sortDirectionLabel(
  sort: { key: NodeSortKey; direction: SortDirection },
  key: NodeSortKey
): string {
  if (sort.key !== key) return ''
  return sort.direction === 'asc' ? '↑' : '↓'
}
function chainDisplayLabel(
  chainNext: string | undefined,
  groupsBySourceName: Map<string, { name: string; selected: string }>,
  t: (key: string, options?: Record<string, unknown>) => string
): string {
  if (!chainNext) return ''
  const group = groupsBySourceName.get(chainNext)
  if (!group) return t('Via {{name}}', { name: chainNext })
  if (!group.selected) return t('Via group {{group}}', { group: group.name })
  if (group.selected === 'DIRECT') {
    return t('Via group {{group}} (current Direct)', { group: group.name })
  }
  return t('Via group {{group}} (current {{node}})', {
    group: group.name,
    node: group.selected,
  })
}
export function ProxySubscriptions(props: {
  onOpenEngineSettings?: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const [page, setPage] = useState(1)
  const subscriptions = useQuery({
    queryKey: [...session.queryKey, 'subscriptions', page],
    queryFn: async ({ signal }) => {
      const request = session.beginRequest(signal)
      try {
        const result = await getProxySubscriptions(page, request.signal)
        if (!session.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return result
      } finally {
        request.finish()
      }
    },
    gcTime: 0,
  })
  if (subscriptions.isPending) return <LoadingState message={t('Loading...')} />
  if (subscriptions.isError) {
    return (
      <ErrorState
        title={t('Failed to load subscriptions')}
        onRetry={() => void subscriptions.refetch()}
      />
    )
  }
  if (subscriptions.data.items.length === 0) {
    return (
      <EmptyState
        title={t('No node subscriptions found')}
        description={t(
          'Select a YAML subscription file or paste its contents.'
        )}
      />
    )
  }
  return (
    <div className='space-y-3'>
      {subscriptions.data.items.map((subscription) => (
        <SubscriptionCard
          key={subscription.id}
          subscription={subscription}
          onOpenEngineSettings={props.onOpenEngineSettings}
        />
      ))}
      {subscriptions.data.total > 100 && (
        <div className='flex justify-end gap-2'>
          <Button
            variant='outline'
            disabled={page <= 1}
            onClick={() => setPage((value) => value - 1)}
          >
            {t('Previous')}
          </Button>
          <Button
            variant='outline'
            disabled={page * 100 >= subscriptions.data.total}
            onClick={() => setPage((value) => value + 1)}
          >
            {t('Next')}
          </Button>
        </div>
      )}
    </div>
  )
}

function SubscriptionCard(props: {
  subscription: ProxySubscription
  onOpenEngineSettings?: () => void
}) {
  const { t, i18n } = useTranslation()
  const subscription = props.subscription
  const [open, setOpen] = useState(false)
  const [page, setPage] = useState(1)
  const [sort, setSort] = useState(readStoredSort)
  useEffect(() => {
    try {
      window.localStorage.setItem(SORT_STORAGE_KEY, JSON.stringify(sort))
    } catch {
      // Storage can be unavailable; in-memory sort still applies.
    }
  }, [sort])
  const session = useProxySession()
  const client = useQueryClient()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language) ?? 'en'
  const [selected, setSelected] = useState<Set<number>>(new Set())
  const [actionNotice, setActionNotice] = useState<string | null>(null)
  const [failures, setFailures] = useState<
    { id: number; name: string; reason: string }[]
  >([])
  const [filterGroup, setFilterGroup] = useState('')
  const [filterStatus, setFilterStatus] = useState('')
  const [filterType, setFilterType] = useState('')
  const [keyword, setKeyword] = useState('')
  const [showGroups, setShowGroups] = useState(false)
  const cluster = useQuery({
    queryKey: [...session.queryKey, 'proxy-cluster'],
    queryFn: async ({ signal }) => {
      const request = session.beginRequest(signal)
      try {
        const result = await getProxyCluster(request.signal)
        if (!session.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return result
      } finally {
        request.finish()
      }
    },
    enabled: open,
  })
  const settings = useQuery({
    queryKey: [...session.queryKey, 'mihomo-settings'],
    queryFn: async ({ signal }) => {
      const request = session.beginRequest(signal)
      try {
        const result = await getMihomoSettings(request.signal)
        if (!session.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return result
      } finally {
        request.finish()
      }
    },
    enabled: open,
  })
  // The node list is fetched in full (backend caps page_size at 1000) so filters,
  // "select all" and "enable all" cover the whole subscription instead of the
  // current page; pagination is then applied to the filtered result on the client.
  const [syncBannerOpen, setSyncBannerOpen] = useState(true)
  const [nodesRefetchToken, setNodesRefetchToken] = useState(0)
  const nodes = useQuery({
    queryKey: [
      ...session.queryKey,
      'subscription-nodes',
      subscription.id,
      sort.key,
      sort.direction,
      nodesRefetchToken,
    ],
    queryFn: async ({ signal }) => {
      const request = session.beginRequest(signal)
      try {
        const all = await getAllProxyNodes(subscription.id, request.signal, {
          sort: sort.key,
          order: sort.direction,
        })
        if (!session.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return {
          items: all.items,
          total: all.total,
          page: 1,
          page_size: all.items.length,
        }
      } finally {
        request.finish()
      }
    },
    enabled: open,
    gcTime: 0,
  })
  const allNodes = useMemo(() => nodes.data?.items ?? [], [nodes.data])
  // Group definitions are needed to tell whether a dialer-proxy target is a
  // group and, if so, which member is currently selected.
  const egressGroups = useQuery({
    queryKey: [
      ...session.queryKey,
      'subscription-egress-groups',
      subscription.id,
    ],
    queryFn: async ({ signal }) => {
      const request = session.beginRequest(signal)
      try {
        const result = await getEgressGroups(
          { p: 1, page_size: 100 },
          request.signal
        )
        if (!session.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return result
      } finally {
        request.finish()
      }
    },
    enabled: open,
    gcTime: 0,
  })
  const groupsBySourceName = useMemo(() => {
    const map = new Map<string, { name: string; selected: string }>()
    for (const group of egressGroups.data?.items ?? []) {
      if (group.source_subscription_id !== String(subscription.id)) continue
      map.set(group.source_name || group.name, {
        name: group.name,
        selected: group.direct ? 'DIRECT' : group.selected || '',
      })
    }
    return map
  }, [egressGroups.data, subscription.id])
  const types = useMemo(
    () => [...new Set(allNodes.map((node) => node.type))].sort(),
    [allNodes]
  )
  const groupOptions = useMemo(() => {
    const names = new Set<string>()
    for (const node of allNodes) {
      for (const name of node.group_names ?? []) names.add(name)
    }
    return [...names].sort()
  }, [allNodes])
  const filteredNodes = useMemo(
    () =>
      allNodes.filter((node) => {
        if (filterType && node.type !== filterType) {
          return false
        }
        if (
          filterStatus &&
          (node.engine_status ?? 'disabled') !== filterStatus
        ) {
          return false
        }
        if (filterGroup && !(node.group_names ?? []).includes(filterGroup)) {
          return false
        }
        if (
          keyword.trim() &&
          !node.name.toLowerCase().includes(keyword.trim().toLowerCase())
        ) {
          return false
        }
        return true
      }),
    [allNodes, filterType, filterStatus, filterGroup, keyword]
  )
  const visibleNodes = useMemo(
    () =>
      filteredNodes.slice((page - 1) * NODE_PAGE_SIZE, page * NODE_PAGE_SIZE),
    [filteredNodes, page]
  )
  const enabledNodes = filteredNodes.filter((node) => node.supported)
  const headerLabels: Record<NodeSortKey, string> = {
    name: t('Name'),
    type: t('Type'),
    status: t('Status'),
    latency: t('Latency'),
  }
  const allSelected =
    enabledNodes.length > 0 &&
    enabledNodes.every((node) => selected.has(node.id))

  const toggleSort = (key: NodeSortKey) => {
    setSort((current) =>
      current.key === key
        ? { key, direction: current.direction === 'asc' ? 'desc' : 'asc' }
        : { key, direction: 'asc' }
    )
    setPage(1)
  }
  const clearSelection = () => setSelected(new Set())

  const refreshAfterMutation = () => {
    void client.invalidateQueries({ queryKey: [...session.queryKey] })
  }

  const [batchProgress, setBatchProgress] = useState<{
    done: number
    total: number
  } | null>(null)
  const [batchRunning, setBatchRunning] = useState(false)

  const runBatch = async (ids: number[], enabled: boolean) => {
    if (!ids.length || batchRunning) return
    setActionNotice(null)
    setFailures([])
    setBatchRunning(true)
    setBatchProgress({ done: 0, total: ids.length })
    try {
      const outcome = await setProxyNodesEnabledBatched(
        ids,
        enabled,
        (chunk) => session.authorize('node_enable_batch', chunk),
        (done, total) => {
          if (session.isCurrent()) setBatchProgress({ done, total })
        }
      )
      if (!session.isCurrent()) return
      if (!outcome.completed) return
      const failureList = outcome.failures.map((failure) => {
        const node = allNodes.find((item) => item.id === failure.id)
        return {
          id: failure.id,
          name: node?.name ?? String(failure.id),
          reason: failure.reason,
        }
      })
      setFailures(failureList)
      setActionNotice(
        t('Completed {{done}} of {{total}}', {
          done: outcome.succeeded,
          total: ids.length,
        })
      )
      setSelected(new Set())
      refreshAfterMutation()
    } catch (failure) {
      if (session.isCurrent()) {
        setActionNotice(
          getServerErrorMessage(failure, t('Failed to update nodes'))
        )
      }
    } finally {
      if (session.isCurrent()) {
        setBatchRunning(false)
        setBatchProgress(null)
      }
    }
  }

  const engineEnabled = settings.data?.controller_url.trim() !== ''
  const engineNodes = cluster.data?.nodes ?? []
  const engineReadyCount = engineNodes.filter(
    (node) => node.status === 'ready'
  ).length
  const showClusterStatus = cluster.isSuccess && engineNodes.length > 0
  const failedNodes = (nodes.data?.items ?? []).filter(
    (node) => node.engine_status === 'failed'
  )
  const failedNodeNames = failedNodes
    .slice(0, 3)
    .map((node) =>
      node.engine_reason ? `${node.name}: ${node.engine_reason}` : node.name
    )
    .join(', ')

  useEffect(() => {
    setSyncBannerOpen(true)
  }, [nodes.data])
  const triggerRefresh = () => {
    setActionNotice(null)
    void nodes.refetch()
    void cluster.refetch()
  }

  const [selectedNode, setSelectedNode] = useState<ProxyNode | null>(null)
  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <div className='rounded-lg border'>
        <div className='flex flex-wrap items-center justify-between gap-3 p-3'>
          <div className='min-w-0'>
            <p className='text-sm font-medium break-all'>{subscription.name}</p>
            <p className='text-muted-foreground text-xs'>
              <Badge variant='outline'>
                {t(subscription.source === 'url' ? 'URL' : 'File')}
              </Badge>
              <span className='ms-2'>
                {t('{{count}} nodes', { count: subscription.node_count })}
              </span>
            </p>
          </div>
          <div className='flex items-center gap-2'>
            <Button
              size='icon-sm'
              variant='ghost'
              aria-label={t('Refresh nodes')}
              onClick={triggerRefresh}
            >
              <RefreshCw aria-hidden='true' />
            </Button>
            <CollapsibleTrigger
              render={
                <Button
                  variant='outline'
                  size='sm'
                  aria-label={t('View nodes {{name}}', {
                    name: subscription.name,
                  })}
                />
              }
            >
              <span className='min-w-0 truncate'>
                {t('View nodes {{name}}', { name: subscription.name })}
              </span>
              <ChevronDown className='size-4 shrink-0' aria-hidden='true' />
            </CollapsibleTrigger>
          </div>
        </div>
        <CollapsibleContent className='space-y-3 border-t p-3'>
          <div className='flex flex-wrap items-center gap-2 rounded-md border p-2 text-sm'>
            {showClusterStatus && (
              <span className='text-muted-foreground'>
                {t('Cluster engine ready on {{ready}} of {{total}}', {
                  ready: engineReadyCount,
                  total: engineNodes.length,
                })}
              </span>
            )}
            {engineEnabled === false && (
              <>
                <span>
                  {t(
                    'Nodes need the cluster engine to be enabled before they can be used'
                  )}
                </span>
                <Button
                  size='sm'
                  variant='outline'
                  onClick={props.onOpenEngineSettings}
                >
                  {t('Enable engine')}
                </Button>
              </>
            )}
            {settings.isError && (
              <span role='alert' className='text-destructive text-xs'>
                {t('Failed to load engine settings')}
              </span>
            )}
            <Button
              size='sm'
              variant='ghost'
              onClick={() => {
                void settings.refetch()
                void cluster.refetch()
              }}
            >
              {t('Retry')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              className='ms-auto'
              onClick={props.onOpenEngineSettings}
            >
              {t('Engine settings')}
            </Button>
          </div>
          {engineEnabled === true &&
            failedNodes.length > 0 &&
            syncBannerOpen && (
              <div
                role='alert'
                className='flex flex-wrap items-center justify-between gap-2 rounded-md border p-2 text-sm'
              >
                <span>
                  {t('Some nodes failed to synchronize: {{names}}', {
                    names: failedNodeNames,
                  })}
                </span>
                <Button
                  size='sm'
                  variant='outline'
                  onClick={() => {
                    setSyncBannerOpen(false)
                    setNodesRefetchToken((value) => value + 1)
                    void cluster.refetch()
                  }}
                >
                  {t('Retry')}
                </Button>
              </div>
            )}
          {settings.isError && (
            <p role='alert' className='text-destructive text-xs'>
              {t('Failed to load engine settings')}
            </p>
          )}
          <div className='flex flex-wrap items-center gap-2'>
            <Button
              size='sm'
              variant='outline'
              onClick={() => setShowGroups((value) => !value)}
            >
              {t('Groups')}
            </Button>
            <SelectFilter
              label={t('Group')}
              value={filterGroup}
              options={groupOptions}
              onChange={(value) => {
                setFilterGroup(value)
                setPage(1)
                clearSelection()
              }}
            />
            <SelectFilter
              label={t('Type')}
              value={filterType}
              options={types}
              onChange={(value) => {
                setFilterType(value)
                setPage(1)
                clearSelection()
              }}
            />
            <SelectFilter
              label={t('Status')}
              value={filterStatus}
              options={[
                { value: 'ready', label: t('Available') },
                { value: 'pending', label: t('Waiting for engine') },
                { value: 'failed', label: t('Synchronization failed') },
                { value: 'disabled', label: t('Not enabled') },
                { value: 'unavailable', label: t('Engine is not enabled') },
              ]}
              onChange={(value) => {
                setFilterStatus(value)
                setPage(1)
                clearSelection()
              }}
            />
            <Input
              value={keyword}
              onChange={(event) => {
                setKeyword(event.target.value)
                setPage(1)
              }}
              placeholder={t('Search by name')}
              aria-label={t('Filter nodes by name')}
              className='h-8 max-w-[200px] min-w-0 flex-1'
            />
            <div className='ms-auto flex flex-wrap items-center gap-2'>
              {selected.size > 0 && (
                <>
                  <span className='text-muted-foreground text-xs'>
                    {t('{{count}} selected', { count: selected.size })}
                  </span>
                  <Button
                    size='sm'
                    disabled={batchRunning}
                    onClick={() => void runBatch([...selected], true)}
                  >
                    {t('Enable selected')}
                  </Button>
                  <Button
                    size='sm'
                    variant='outline'
                    disabled={batchRunning}
                    onClick={() => void runBatch([...selected], false)}
                  >
                    {t('Disable selected')}
                  </Button>
                </>
              )}
              <Button
                size='sm'
                variant='outline'
                disabled={batchRunning}
                onClick={() =>
                  void runBatch(
                    enabledNodes.map((node) => node.id),
                    true
                  )
                }
              >
                {t('Enable all')}
              </Button>
            </div>
          </div>
          {batchProgress && batchRunning && (
            <p
              role='status'
              aria-live='polite'
              className='text-muted-foreground text-sm'
              data-testid='node-batch-progress'
            >
              {t('Updating {{done}} of {{total}}', {
                done: batchProgress.done,
                total: batchProgress.total,
              })}
            </p>
          )}
          {actionNotice && (
            <p role='status' className='text-muted-foreground text-sm'>
              {actionNotice}
            </p>
          )}
          {failures.length > 0 && (
            <ul className='text-destructive space-y-1 text-xs' role='alert'>
              {failures.map((failure) => (
                <li key={failure.id}>
                  {failure.name}: {failure.reason}
                </li>
              ))}
            </ul>
          )}
          {showGroups && (
            <GroupView
              subscriptionId={subscription.id}
              nodes={allNodes}
              onClose={() => setShowGroups(false)}
            />
          )}
          {nodes.isPending && <LoadingState inline message={t('Loading...')} />}
          {nodes.isError && (
            <ErrorState
              title={t('Failed to load nodes')}
              onRetry={() => void nodes.refetch()}
            />
          )}
          {nodes.data?.items.length === 0 && (
            <EmptyState title={t('No subscription nodes found')} />
          )}
          {nodes.data && nodes.data.items.length > 0 && (
            <div className='overflow-x-auto rounded-lg border' role='table'>
              <div
                role='row'
                className='text-muted-foreground bg-muted/40 flex items-center gap-2 px-3 py-2 text-xs'
              >
                <span className='w-6'>
                  <Checkbox
                    checked={allSelected}
                    aria-label={t('Select all')}
                    onCheckedChange={(value) =>
                      setSelected(
                        value === true
                          ? new Set(enabledNodes.map((node) => node.id))
                          : new Set()
                      )
                    }
                  />
                </span>
                {(['name', 'type', 'status', 'latency'] as NodeSortKey[]).map(
                  (key) => (
                    <button
                      key={key}
                      type='button'
                      role='columnheader'
                      className='hover:text-foreground flex items-center gap-1 px-1 text-start'
                      onClick={() => toggleSort(key)}
                    >
                      {headerLabels[key]}
                      {sortDirectionLabel(sort, key)}
                    </button>
                  )
                )}
                <button
                  type='button'
                  role='columnheader'
                  className='px-1 text-start'
                >
                  {t('Groups')}
                </button>
                <span className='ml-auto'>{t('Actions')}</span>
              </div>
              {visibleNodes.map((node) => (
                <NodeRow
                  key={node.id}
                  node={node}
                  selected={selected.has(node.id)}
                  onSelect={(checked) =>
                    setSelected((previous) => {
                      const next = new Set(previous)
                      if (checked) next.add(node.id)
                      else next.delete(node.id)
                      return next
                    })
                  }
                  onDetails={() => setSelectedNode(node)}
                  locale={locale}
                  groupsBySourceName={groupsBySourceName}
                />
              ))}
            </div>
          )}
          {filteredNodes.length > NODE_PAGE_SIZE && (
            <div className='flex justify-end gap-2'>
              <Button
                variant='outline'
                disabled={page <= 1}
                onClick={() => setPage((value) => value - 1)}
              >
                {t('Previous')}
              </Button>
              <Button
                variant='outline'
                disabled={page * NODE_PAGE_SIZE >= filteredNodes.length}
                onClick={() => setPage((value) => value + 1)}
              >
                {t('Next')}
              </Button>
            </div>
          )}

          {selectedNode && (
            <NodeDetailsDialog
              node={selectedNode}
              onClose={() => setSelectedNode(null)}
              groupsBySourceName={groupsBySourceName}
            />
          )}
        </CollapsibleContent>
      </div>
    </Collapsible>
  )
}

function SelectFilter(props: {
  label: string
  value: string
  options: (string | { value: string; label: string })[]
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <Button variant='outline' size='sm'>
            {props.value ? `${props.label}: ${props.value}` : props.label}
          </Button>
        }
      />
      <DropdownMenuContent>
        <DropdownMenuItem onClick={() => props.onChange('')}>
          {t('All')}
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        {props.options.map((option) => {
          const value = typeof option === 'string' ? option : option.value
          const label = typeof option === 'string' ? option : option.label
          return (
            <DropdownMenuItem key={value} onClick={() => props.onChange(value)}>
              {label}
            </DropdownMenuItem>
          )
        })}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

function NodeRow(props: {
  node: ProxyNode
  selected: boolean
  onSelect: (checked: boolean) => void
  onDetails: () => void
  locale: string
  groupsBySourceName: Map<string, { name: string; selected: string }>
}) {
  const { t } = useTranslation()
  const node = props.node
  const groups = node.group_names ?? []
  const visibleGroups = groups.slice(0, 2)
  const extraGroups = groups.length - visibleGroups.length
  const status = engineStatusLabel(node, t)
  const chainLabel = chainDisplayLabel(
    node.chain_next,
    props.groupsBySourceName,
    t
  )
  const canEnable = node.supported && !node.enabled
  return (
    <div
      role='row'
      className='flex items-center gap-2 border-t px-3 py-2 text-sm'
      data-testid={`node-row-${node.id}`}
    >
      <span className='w-6'>
        <Checkbox
          checked={props.selected}
          aria-label={t('Select node {{name}}', { name: node.name })}
          onCheckedChange={(value) => props.onSelect(value === true)}
        />
      </span>
      <span className='min-w-0 flex-1'>
        <span className='block truncate font-medium'>{node.name}</span>
        {chainLabel && (
          <span className='text-muted-foreground block text-xs'>
            {chainLabel}
          </span>
        )}
        {canEnable && (
          <span className='text-muted-foreground block text-xs'>
            {t('Not enabled yet')}
          </span>
        )}
      </span>
      <Badge variant='outline'>{node.type}</Badge>
      <Badge variant={node.engine_status === 'ready' ? 'secondary' : 'outline'}>
        {status}
      </Badge>
      <span className='text-muted-foreground text-xs'>
        {node.last_latency_ms != null
          ? `${formatNumber(node.last_latency_ms, props.locale)} ms`
          : ''}
      </span>
      <span className='flex items-center gap-1'>
        {visibleGroups.map((group) => (
          <Badge key={group} variant='secondary'>
            {group}
          </Badge>
        ))}
        {extraGroups > 0 && (
          <Badge variant='outline' title={groups.join(', ')}>
            +{extraGroups}
          </Badge>
        )}
      </span>
      <span className='ml-auto flex items-center gap-1'>
        <ProxyNodeEnableButton node={node} />
        <Button
          size='icon-sm'
          variant='ghost'
          aria-label={t('Actions for {{name}}', { name: node.name })}
          onClick={() => props.onDetails()}
        >
          <MoreHorizontal aria-hidden='true' />
        </Button>
      </span>
    </div>
  )
}

function GroupView(props: {
  subscriptionId: number
  nodes: ProxyNode[]
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language) ?? 'en'
  const session = useProxySession()
  const client = useQueryClient()
  const egress = useQuery({
    queryKey: [
      ...session.queryKey,
      'subscription-egress-groups',
      props.subscriptionId,
    ],
    queryFn: async ({ signal }) => {
      const request = session.beginRequest(signal)
      try {
        const result = await getEgressGroups(
          { p: 1, page_size: 100 },
          request.signal
        )
        if (!session.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return result
      } finally {
        request.finish()
      }
    },
    gcTime: 0,
  })
  const groupRows = useQuery({
    queryKey: [
      ...session.queryKey,
      'subscription-group-rows',
      props.subscriptionId,
    ],
    queryFn: async ({ signal }) => {
      const request = session.beginRequest(signal)
      try {
        const result = await getProxyNodeGroups(
          props.subscriptionId,
          request.signal
        )
        if (!session.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return result
      } finally {
        request.finish()
      }
    },
    gcTime: 0,
  })
  const rowByName = useMemo(
    () => new Map((groupRows.data ?? []).map((row) => [row.name, row])),
    [groupRows.data]
  )
  const synced = (egress.data?.items ?? []).filter(
    (group) => group.source_subscription_id === String(props.subscriptionId)
  )
  const endpoints = useQuery({
    queryKey: [
      ...session.queryKey,
      'subscription-egress-endpoints',
      props.subscriptionId,
    ],
    queryFn: async ({ signal }) => {
      const request = session.beginRequest(signal)
      try {
        const result = await getEgressEndpoints(
          { p: 1, page_size: 100 },
          request.signal
        )
        if (!session.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return result
      } finally {
        request.finish()
      }
    },
    enabled: synced.length > 0,
    gcTime: 0,
  })
  const nodeNameById = useMemo(() => {
    const names = new Map<string, string>()
    for (const node of props.nodes) names.set(String(node.id), node.name)
    return names
  }, [props.nodes])
  const endpointById = useMemo(() => {
    const byId = new Map<string, EgressEndpoint>()
    for (const endpoint of endpoints.data?.items ?? []) {
      byId.set(endpoint.id, endpoint)
    }
    return byId
  }, [endpoints.data])
  const selectedMemberLatency = (group: EgressGroup): number | null => {
    if (group.direct || !group.selected || group.selected === 'DIRECT') {
      return null
    }
    for (const endpointId of group.endpoint_ids) {
      const endpoint = endpointById.get(endpointId)
      if (!endpoint) continue
      const label = nodeNameById.get(endpoint.source_key) ?? endpoint.name
      if (label === group.selected) return endpoint.latency_ms ?? null
    }
    return null
  }
  const selectMember = useMutation({
    mutationFn: async (input: {
      groupId: string
      member: string
      direct: boolean
    }) => {
      const request = session.beginRequest()
      try {
        await selectEgressGroupMember(
          input.groupId,
          input.member,
          input.direct,
          request.signal
        )
        return session.isCurrent()
      } finally {
        request.finish()
      }
    },
    onSuccess: (changed) => {
      if (changed && session.isCurrent()) {
        void client.invalidateQueries({ queryKey: [...session.queryKey] })
      }
    },
  })
  const groupTypeLabel = (type: string) => {
    switch (type) {
      case 'select':
        return t('Manual selection')
      case 'url-test':
        return t('Automatic speed test')
      case 'fallback':
        return t('Failover')
      case 'load-balance':
        return t('Load balancing')
      default:
        return type
    }
  }
  return (
    <div className='space-y-2 rounded-lg border p-3'>
      <div className='flex items-center justify-between'>
        <div>
          <p className='text-sm font-semibold'>{t('Groups')}</p>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Enable a group to use it as one exit for channels and accounts.'
            )}
          </p>
        </div>
        <Button size='sm' variant='ghost' onClick={props.onClose}>
          {t('Close')}
        </Button>
      </div>
      {egress.isPending && <LoadingState inline message={t('Loading...')} />}
      {egress.isError && (
        <ErrorState
          title={t('Failed to load egress groups')}
          onRetry={() => void egress.refetch()}
        />
      )}
      {groupRows.isError && (
        <ErrorState
          title={t('Failed to load groups')}
          onRetry={() => void groupRows.refetch()}
        />
      )}
      {egress.data && synced.length === 0 && (
        <p className='text-muted-foreground text-xs'>
          {t('No subscription groups found')}
        </p>
      )}
      <div className='grid grid-cols-1 gap-2 md:grid-cols-2'>
        {synced.map((group) => {
          const row = rowByName.get(group.source_name || group.name)
          const choices = (row?.members ?? []).filter(
            (member) => member !== 'DIRECT'
          )
          const selectedLabel =
            group.direct || group.selected === 'DIRECT'
              ? t('Direct connection')
              : group.selected || ''
          const latency = selectedMemberLatency(group)
          const selectionLabel =
            latency != null
              ? t('Current selection: {{name}} · {{latency}} ms', {
                  name: selectedLabel || t('None'),
                  latency: formatNumber(latency, locale),
                })
              : `${t('Current selection')}: ${selectedLabel || t('None')}`
          return (
            <article key={group.id} className='rounded-md border p-2'>
              <div className='flex items-start justify-between gap-2'>
                <div className='min-w-0'>
                  <p className='truncate text-sm font-medium'>{group.name}</p>
                  {row && (
                    <p className='text-muted-foreground text-xs'>
                      {row.supported
                        ? engineStatusLabel(row, t)
                        : t(row.unsupported_reason || 'Not supported')}
                    </p>
                  )}
                </div>
                {row && <ProxyNodeEnableButton node={row} />}
              </div>
              <p className='text-muted-foreground text-xs'>
                {groupTypeLabel(group.kind || 'select')} ·{' '}
                {t('{{count}} members', {
                  count: group.endpoint_ids.length,
                })}
                {group.bound_channel_count > 0 &&
                  ` · ${t('{{count}} channels bound', {
                    count: group.bound_channel_count,
                  })}`}
              </p>
              {group.kind === 'select' && (
                <div className='mt-1 flex flex-wrap items-center gap-2'>
                  <span className='text-muted-foreground text-xs'>
                    {selectionLabel}
                  </span>
                  <DropdownMenu>
                    <DropdownMenuTrigger
                      render={<Button size='sm' variant='outline' />}
                    >
                      {t('Choose')}
                    </DropdownMenuTrigger>
                    <DropdownMenuContent>
                      <DropdownMenuItem
                        onClick={() =>
                          selectMember.mutate({
                            groupId: group.id,
                            member: 'DIRECT',
                            direct: true,
                          })
                        }
                      >
                        {t('Direct connection')}
                      </DropdownMenuItem>
                      {choices.map((choice) => (
                        <DropdownMenuItem
                          key={choice}
                          onClick={() =>
                            selectMember.mutate({
                              groupId: group.id,
                              member: choice,
                              direct: false,
                            })
                          }
                        >
                          {choice}
                        </DropdownMenuItem>
                      ))}
                    </DropdownMenuContent>
                  </DropdownMenu>
                </div>
              )}
              {group.kind !== 'select' && (
                <p className='text-muted-foreground mt-1 text-xs'>
                  {selectionLabel}
                </p>
              )}
              <GroupMembers
                groupId={group.id}
                nodes={props.nodes}
                selectable={group.kind === 'select'}
                selected={group.direct ? '' : group.selected || ''}
                onSelect={(member) =>
                  selectMember.mutate({
                    groupId: group.id,
                    member,
                    direct: member === 'DIRECT',
                  })
                }
              />
            </article>
          )
        })}
      </div>
    </div>
  )
}

function GroupMembers(props: {
  groupId: string
  nodes: ProxyNode[]
  selectable: boolean
  selected: string
  onSelect: (member: string) => void
}) {
  const { t, i18n } = useTranslation()
  const session = useProxySession()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language) ?? 'en'
  const nodeNames = useMemo(() => {
    const names = new Map<string, string>()
    for (const node of props.nodes) names.set(String(node.id), node.name)
    return names
  }, [props.nodes])
  const [open, setOpen] = useState(false)
  const members = useQuery({
    queryKey: [...session.queryKey, 'egress-group-members', props.groupId],
    queryFn: async ({ signal }) => {
      const request = session.beginRequest(signal)
      try {
        const result = await getEgressEndpoints(
          { p: 1, page_size: 100, group_id: props.groupId },
          request.signal
        )
        if (!session.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return result
      } finally {
        request.finish()
      }
    },
    enabled: open,
    gcTime: 0,
  })
  return (
    <div className='mt-2 space-y-1'>
      <Button
        size='sm'
        variant='ghost'
        className='px-1'
        aria-expanded={open}
        onClick={() => setOpen((value) => !value)}
      >
        {t('Members')}
        <ChevronDown
          className={`size-4 transition-transform ${open ? 'rotate-180' : ''}`}
          aria-hidden='true'
        />
      </Button>
      {open && members.isPending && (
        <LoadingState inline message={t('Loading...')} />
      )}
      {open && members.isError && (
        <ErrorState
          title={t('Failed to load group members')}
          onRetry={() => void members.refetch()}
        />
      )}
      {open && members.data && members.data.items.length === 0 && (
        <p className='text-muted-foreground text-xs'>{t('None')}</p>
      )}
      {open && members.data && members.data.items.length > 0 && (
        <ul className='space-y-1 text-sm'>
          {members.data.items.map((member) => {
            const label = nodeNames.get(member.source_key) ?? member.name
            const active = props.selected === label
            return (
              <li key={member.id} className='flex items-center gap-2'>
                {props.selectable ? (
                  <Button
                    size='sm'
                    variant={active ? 'secondary' : 'ghost'}
                    className='min-w-0 flex-1 justify-start'
                    onClick={() => props.onSelect(label)}
                  >
                    <span className='truncate'>{label}</span>
                  </Button>
                ) : (
                  <span className='min-w-0 flex-1 truncate'>{label}</span>
                )}
                <span className='text-muted-foreground text-xs'>
                  {member.latency_ms != null
                    ? `${formatNumber(member.latency_ms, locale)} ms`
                    : ''}
                </span>
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}

function NodeDetailsDialog(props: {
  node: ProxyNode
  onClose: () => void
  groupsBySourceName: Map<string, { name: string; selected: string }>
}) {
  const { t } = useTranslation()
  const node = props.node
  const status = engineStatusLabel(node, t)
  const chainLabel = chainDisplayLabel(
    node.chain_next,
    props.groupsBySourceName,
    t
  )
  return (
    <Dialog open onOpenChange={(open) => !open && props.onClose()}>
      <DialogContent className='sm:max-w-md'>
        <DialogHeader>
          <DialogTitle>{node.name}</DialogTitle>
          <DialogDescription>{status}</DialogDescription>
        </DialogHeader>
        <dl className='grid grid-cols-[auto_1fr] gap-x-3 gap-y-2 text-sm'>
          <dt className='text-muted-foreground'>{t('Type')}</dt>
          <dd>{node.type}</dd>
          <dt className='text-muted-foreground'>{t('Server')}</dt>
          <dd className='break-all'>
            {node.server}:{node.port}
          </dd>
          {node.engine_status === 'failed' && node.engine_reason && (
            <>
              <dt className='text-muted-foreground'>{t('Failure reason')}</dt>
              <dd className='text-destructive'>{node.engine_reason}</dd>
            </>
          )}
          {node.unsupported_reason && (
            <>
              <dt className='text-muted-foreground'>{t('Reason')}</dt>
              <dd className='text-destructive'>{t(node.unsupported_reason)}</dd>
            </>
          )}
          {chainLabel && (
            <>
              <dt className='text-muted-foreground'>{t('Chain')}</dt>
              <dd>{chainLabel}</dd>
            </>
          )}
          {(node.group_names ?? []).length > 0 && (
            <>
              <dt className='text-muted-foreground'>{t('Groups')}</dt>
              <dd className='flex flex-wrap gap-1'>
                {(node.group_names ?? []).map((group) => (
                  <Badge key={group} variant='secondary'>
                    {group}
                  </Badge>
                ))}
              </dd>
            </>
          )}
          {node.listener_port != null && (
            <>
              <dt className='text-muted-foreground'>{t('Internal port')}</dt>
              <dd className='space-y-1'>
                <p>{String(node.listener_port)}</p>
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'The engine listens on this local port so requests can be routed through this node. It is not the server address.'
                  )}
                </p>
              </dd>
            </>
          )}
        </dl>
        <DialogFooter>
          <Button variant='outline' onClick={props.onClose}>
            {t('Close')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
