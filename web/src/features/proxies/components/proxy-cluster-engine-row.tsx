import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { deployMihomo, getProxyCluster } from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import {
  clusterEngineSummary,
  clusterReasonDetail,
  clusterReasonHint,
  clusterReasonKey,
  clusterStatusRowReason,
} from '../lib/mihomo-engine-status'

/**
 * Top-of-tab engine status row above the subscription nodes list:
 * - engine disabled: explains that nodes need the cluster engine and offers
 *   an inline enable button;
 * - failure: names the bounded reason with a retry button;
 * - settling: shows "Ready N / M" and keeps polling;
 * - ready: shows "Ready N / M" with an "Engine settings" button.
 */
export function ProxyClusterEngineRow(props: {
  onOpen: () => void
  /** Inline enable/retry action; when omitted the row only reports status. */
  onDeploy?: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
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
    refetchInterval: (query) =>
      clusterEngineSummary(query.state.data, false).pending ? 2000 : false,
  })
  const summary = clusterEngineSummary(cluster.data, busy)
  const rowReason = clusterStatusRowReason(cluster.data?.nodes ?? [])
  if (cluster.isPending) {
    return (
      <div className='text-muted-foreground flex items-center gap-2 text-xs'>
        <Spinner className='size-3.5' aria-hidden='true' />
        {t('Loading...')}
      </div>
    )
  }
  if (cluster.isError) {
    return (
      <div
        role='alert'
        className='text-destructive flex flex-wrap items-center gap-2 text-xs'
      >
        {t('Failed to load cluster')}
        <Button
          type='button'
          size='sm'
          variant='outline'
          onClick={() => void cluster.refetch()}
        >
          {t('Retry')}
        </Button>
      </div>
    )
  }
  const enabled = cluster.data?.local_enabled ?? false

  const deploy = async () => {
    if (props.onDeploy) {
      props.onDeploy()
      return
    }
    if (busy) return
    setBusy(true)
    setError('')
    try {
      const request = session.beginRequest()
      try {
        if (!session.isCurrent()) return
        await deployMihomo(true, request.signal)
        if (session.isCurrent()) await cluster.refetch()
      } finally {
        request.finish()
      }
    } catch (failure) {
      if (session.isCurrent()) {
        markServerErrorHandled(failure)
        setError(
          getServerErrorMessage(failure, t('Failed to deploy the engine'))
        )
      }
    } finally {
      if (session.isCurrent()) setBusy(false)
    }
  }

  if (!enabled) {
    return (
      <div
        role='region'
        aria-label={t('Engine status')}
        className='flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2 text-xs'
      >
        <span>
          {t('Nodes need the cluster engine before they can be used.')}
        </span>
        <div className='flex items-center gap-2'>
          <Button
            type='button'
            size='sm'
            disabled={busy}
            onClick={() => void deploy()}
          >
            {busy && <Spinner className='size-3' aria-hidden='true' />}
            {t(busy ? 'Enabling…' : 'Enable')}
          </Button>
          <Button
            type='button'
            size='sm'
            variant='ghost'
            onClick={props.onOpen}
          >
            {t('Engine settings')}
          </Button>
        </div>
        {error && (
          <p role='alert' className='text-destructive w-full text-xs'>
            {error}
          </p>
        )}
      </div>
    )
  }

  return (
    <div
      role='region'
      aria-label={t('Engine status')}
      className='flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2 text-xs'
    >
      <div className='flex min-w-0 flex-wrap items-center gap-2'>
        <span className='font-medium'>
          {t('Ready {{ready}} / {{total}}', {
            ready: summary.ready,
            total: summary.total,
          })}
        </span>
        {rowReason && (
          <span role='alert' className='text-destructive'>
            {t(clusterReasonKey(rowReason))}
            {clusterReasonDetail(rowReason, t) &&
              ` · ${clusterReasonDetail(rowReason, t)}`}
            {' · '}
            {clusterReasonHint(rowReason, t)}
          </span>
        )}
      </div>
      <div className='flex items-center gap-2'>
        {rowReason && (
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={busy}
            onClick={() => void deploy()}
          >
            {t('Retry')}
          </Button>
        )}
        <Button
          type='button'
          size='sm'
          variant='outline'
          onClick={props.onOpen}
        >
          {t('Engine settings')}
        </Button>
      </div>
    </div>
  )
}
