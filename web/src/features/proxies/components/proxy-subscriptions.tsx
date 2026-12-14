import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronDown } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { getProxyNodes, getProxySubscriptions } from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import type { ProxySubscription } from '../types'
import { ClashImportDialog } from './clash-import-dialog'
import { ProxyNodeEnableButton } from './proxy-node-enable-button'

export function ProxySubscriptions() {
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
        title={t('No Clash subscriptions found')}
        description={t('Select a Clash YAML file or paste its contents.')}
      />
    )
  }
  return (
    <div className='space-y-3'>
      {subscriptions.data.items.map((subscription) => (
        <SubscriptionCard key={subscription.id} subscription={subscription} />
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

function SubscriptionCard(props: { subscription: ProxySubscription }) {
  const { t, i18n } = useTranslation()
  const subscription = props.subscription
  const queryClient = useQueryClient()
  const [editing, setEditing] = useState(false)
  const [open, setOpen] = useState(false)
  const [page, setPage] = useState(1)
  const session = useProxySession()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const nodes = useQuery({
    queryKey: [
      ...session.queryKey,
      'subscription-nodes',
      subscription.id,
      page,
    ],
    queryFn: async ({ signal }) => {
      const request = session.beginRequest(signal)
      try {
        const result = await getProxyNodes(
          subscription.id,
          page,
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
    <Card>
      <CardHeader>
        <CardTitle className='text-base break-all'>
          {subscription.name}
        </CardTitle>
        <CardDescription>
          <Badge variant='outline'>
            {t(subscription.source === 'url' ? 'URL' : 'File')}
          </Badge>
          <span className='ms-2'>
            {t('{{count}} nodes', { count: subscription.node_count })}
          </span>
        </CardDescription>
        <CardAction>
          <Button
            variant='outline'
            size='sm'
            aria-label={t('Edit {{name}}', { name: subscription.name })}
            onClick={() => setEditing(true)}
          >
            {t('Edit')}
          </Button>
        </CardAction>
      </CardHeader>
      {editing && (
        <ClashImportDialog
          open
          subscription={subscription}
          onOpenChange={setEditing}
          onImported={() => {
            setEditing(false)
            void queryClient.invalidateQueries({ queryKey: session.queryKey })
          }}
        />
      )}
      <CardContent>
        <Collapsible open={open} onOpenChange={setOpen}>
          <CollapsibleTrigger
            render={
              <Button
                variant='outline'
                className='max-w-full'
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
          <CollapsibleContent className='space-y-3 pt-3'>
            {nodes.isPending && (
              <LoadingState inline message={t('Loading...')} />
            )}
            {nodes.isError && (
              <ErrorState
                title={t('Failed to load nodes')}
                onRetry={() => void nodes.refetch()}
              />
            )}
            {nodes.data?.items.length === 0 && (
              <EmptyState title={t('No subscription nodes found')} />
            )}
            {nodes.data && (
              <div className='divide-y rounded-lg border'>
                {nodes.data.items.map((node) => {
                  const groups = subscription.groups
                    .filter((group) => group.proxies.includes(node.name))
                    .map((group) => group.name)
                  let state = t('Not enabled')
                  if (!node.supported) state = t('Unsupported node')
                  else if (node.enabled && node.sync_status === 'failed') {
                    state = t('Synchronization failed')
                  } else if (node.enabled && node.sync_status === 'synced') {
                    state = t('Ready')
                  } else if (node.enabled) state = t('Synchronization pending')
                  return (
                    <div
                      key={node.id}
                      className='flex flex-wrap items-center justify-between gap-3 px-3 py-3'
                    >
                      <div className='min-w-0 flex-1'>
                        <p className='text-sm font-medium break-all'>
                          {node.name}
                        </p>
                        <p className='text-muted-foreground font-mono text-xs break-all'>
                          {node.type} · {node.server}
                          {node.port ? `:${node.port}` : ''}
                        </p>
                        <div className='mt-1 flex flex-wrap gap-1'>
                          <Badge variant='outline'>{state}</Badge>
                          {groups.map((group) => (
                            <Badge key={group} variant='secondary'>
                              {group}
                            </Badge>
                          ))}
                        </div>
                        {node.listener_port !== null && (
                          <p className='text-muted-foreground mt-1 text-xs'>
                            {t('Listener port')}:{' '}
                            {formatNumber(node.listener_port, locale)}
                          </p>
                        )}
                      </div>
                      <ProxyNodeEnableButton node={node} />
                    </div>
                  )
                })}
              </div>
            )}
            {nodes.data && nodes.data.total > 100 && (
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
                  disabled={page * 100 >= nodes.data.total}
                  onClick={() => setPage((value) => value + 1)}
                >
                  {t('Next')}
                </Button>
              </div>
            )}
          </CollapsibleContent>
        </Collapsible>
      </CardContent>
    </Card>
  )
}
