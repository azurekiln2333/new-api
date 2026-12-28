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
import { useQueryClient } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { DataTablePage } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { FilterCard } from '@/components/stat-badge'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { useMediaQuery } from '@/hooks'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  NodeRowContext,
  type NodeRowActions,
  type SubscriptionWork,
} from '../hooks/use-node-row-actions'
import { useSubscriptionNodes } from '../hooks/use-proxy-data'
import { useProxySession } from '../hooks/use-proxy-session'
import { useSubscriptionNodeTable } from '../hooks/use-subscription-node-table'
import {
  subscriptionNodeRows,
  type SubscriptionNodeRow,
} from '../lib/subscription-nodes'
import type { ProxySubscription } from '../types'
import { useEgressCatalog } from './egress-catalog-select'
import { NodeViewSwitch, type NodeView } from './node-view-switch'
import { SubscriptionBar } from './subscription-bar'
import { SubscriptionGroups } from './subscription-groups'
import { SubscriptionNodeDetailsDialog } from './subscription-node-details-dialog'
import { SubscriptionNodeNotices } from './subscription-node-notices'
import { SubscriptionNodesToolbar } from './subscription-nodes-toolbar'

const LOADING: ProxySubscription[] = []

/** Nodes or groups of one subscription, or of all of them together. */
export function SubscriptionNodes(props: {
  /** Undefined while they are loading. */
  subscriptions: ProxySubscription[] | undefined
  work: SubscriptionWork
  engineConfigured: boolean
  externalEngine: boolean
  onImport: (subscription?: ProxySubscription) => void
  onOpenEngine: () => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const session = useProxySession()
  const isMobile = useMediaQuery('(max-width: 640px)')
  const [view, setView] = useState<NodeView>('nodes')
  const [groupKeyword, setGroupKeyword] = useState('')
  const [selectedId, setSelectedId] = useState<number | null>(null)
  const [detailsId, setDetailsId] = useState<number | null>(null)
  const { groups: exitGroups } = useEgressCatalog(true)
  const externalEngine = props.externalEngine
  const subscriptions = props.subscriptions ?? LOADING
  const selected = subscriptions.find((item) => item.id === selectedId) ?? null
  const shown = useMemo(
    () => (selected ? [selected] : subscriptions),
    [selected, subscriptions]
  )
  const nodes = useSubscriptionNodes(shown, 'node')
  const rows = useMemo(
    () =>
      subscriptionNodeRows(shown, nodes.data, exitGroups, externalEngine, t),
    [exitGroups, externalEngine, nodes.data, shown, t]
  )
  const { table, columns, sorting, onSortingChange } = useSubscriptionNodeTable(
    rows,
    { showSubscription: shown.length > 1 }
  )
  const details = rows.find((node) => node.id === detailsId)
  const showStatus = (status: SubscriptionNodeRow['status']) => {
    setView('nodes')
    table.setColumnFilters([{ id: 'status', value: [status] }])
  }
  const actions: NodeRowActions = {
    ...props.work,
    engineConfigured: props.engineConfigured,
    onDetails: (node) => setDetailsId(node.id),
    onOpenEngine: props.onOpenEngine,
  }

  let content = (
    <DataTablePage
      table={table}
      columns={columns}
      isLoading={!props.subscriptions || nodes.isPending}
      emptyTitle={t('No subscription nodes found')}
      applyHeaderSize
      fixedHeight={!isMobile}
      mobileProps={{ enableRowSelection: true }}
    />
  )
  if (view === 'groups') {
    content = (
      <SubscriptionGroups
        subscriptions={shown}
        nodes={nodes.data}
        exitGroups={exitGroups}
        externalEngine={externalEngine}
        keyword={groupKeyword}
      />
    )
  } else if (nodes.error) {
    content = (
      <ErrorState
        title={t('Failed to load nodes')}
        description={getServerErrorMessage(nodes.error)}
        onRetry={() =>
          void client.refetchQueries({
            queryKey: [...session.queryKey, 'subscription-nodes'],
          })
        }
      />
    )
  }

  return (
    <NodeRowContext.Provider value={actions}>
      <FilterCard
        role='region'
        aria-label={t('Subscription node filters')}
        className='shrink-0 space-y-2'
      >
        {props.subscriptions ? (
          <SubscriptionBar
            subscriptions={subscriptions}
            selected={selected}
            onSelect={(id) => {
              setSelectedId(id)
              table.resetRowSelection()
              table.setPageIndex(0)
            }}
            refresh={props.work.refresh}
            onImportAgain={props.onImport}
          />
        ) : (
          <Skeleton className='h-8 w-72 max-w-full' />
        )}
        <div className='flex flex-wrap items-center gap-2 sm:gap-3'>
          <NodeViewSwitch value={view} onValueChange={setView} />
          <div className='min-w-0 flex-1 max-sm:basis-full'>
            {view === 'nodes' ? (
              <SubscriptionNodesToolbar
                table={table}
                sorting={sorting}
                onSortingChange={onSortingChange}
              />
            ) : (
              <Input
                value={groupKeyword}
                placeholder={t('Search groups')}
                aria-label={t('Search groups')}
                className='sm:w-60'
                onChange={(event) => setGroupKeyword(event.target.value)}
              />
            )}
          </div>
        </div>
        <SubscriptionNodeNotices nodes={rows} onShowStatus={showStatus} />
      </FilterCard>
      <div className='sm:min-h-60 sm:flex-1 sm:overflow-y-auto'>{content}</div>
      {details && (
        <SubscriptionNodeDetailsDialog
          node={details}
          quality={props.work.quality}
          onClose={() => setDetailsId(null)}
        />
      )}
    </NodeRowContext.Provider>
  )
}
