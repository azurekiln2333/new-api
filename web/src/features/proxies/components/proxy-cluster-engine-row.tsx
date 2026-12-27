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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { deployMihomo } from '../api'
import { useProxyCluster } from '../hooks/use-proxy-data'
import { runInSession, useProxySession } from '../hooks/use-proxy-session'
import {
  clusterEngineSummary,
  clusterReasonDetail,
  clusterReasonHint,
  clusterReasonKey,
  clusterStatusRowReason,
} from '../lib/mihomo-engine-status'

/**
 * State of the engine above the nodes that need it:
 * - switched off: says what it is needed for and offers to enable it;
 * - switched off while an external engine is in use: names that one;
 * - failed: gives the reason, with a retry;
 * - on: "Ready N / M", with a spinner until every instance has settled.
 */
export function ProxyClusterEngineRow(props: {
  externalEngine: boolean
  onOpen: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const client = useQueryClient()
  const cluster = useProxyCluster()
  const deploy = useMutation({
    mutationFn: async () => {
      await runInSession(session, undefined, (signal) =>
        deployMihomo(true, signal)
      )
      // The node switches wait for the engine settings as well.
      await client.invalidateQueries({ queryKey: session.queryKey })
    },
    meta: { errorToast: false },
  })
  if (cluster.isPending) {
    return (
      <div className='text-muted-foreground flex items-center gap-2 text-xs'>
        <Spinner className='size-3.5' aria-hidden='true' />
        {t('Loading...')}
      </div>
    )
  }
  if (cluster.isLoadingError) {
    return (
      <div
        role='alert'
        className='text-destructive flex flex-wrap items-center gap-2 text-xs'
      >
        {[
          t('Failed to load cluster'),
          getServerErrorMessage(cluster.error),
        ].join(' · ')}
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

  const settings = (
    <Button type='button' size='sm' variant='outline' onClick={props.onOpen}>
      {t('Engine settings')}
    </Button>
  )
  const error = deploy.isError && (
    <p role='alert' className='text-destructive w-full text-xs'>
      {getServerErrorMessage(deploy.error, t('Failed to deploy the engine'))}
    </p>
  )
  if (props.externalEngine) {
    return (
      <EngineRow actions={settings}>
        <span className='font-medium'>{t('External engine')}</span>
      </EngineRow>
    )
  }
  if (!cluster.data?.local_enabled) {
    return (
      <EngineRow
        actions={
          <>
            <Button
              type='button'
              size='sm'
              disabled={deploy.isPending}
              onClick={() => deploy.mutate()}
            >
              {deploy.isPending && (
                <Spinner className='size-3' aria-hidden='true' />
              )}
              {t(deploy.isPending ? 'Enabling…' : 'Enable')}
            </Button>
            {settings}
          </>
        }
      >
        <span>
          {t('Nodes need the cluster engine before they can be used.')}
        </span>
        {error}
      </EngineRow>
    )
  }

  const summary = clusterEngineSummary(cluster.data, deploy.isPending)
  const reason = clusterStatusRowReason(cluster.data.nodes)
  return (
    <EngineRow
      actions={
        <>
          {reason && (
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={deploy.isPending}
              onClick={() => deploy.mutate()}
            >
              {t('Retry')}
            </Button>
          )}
          {settings}
        </>
      }
    >
      <span className='font-medium'>{t('Cluster engine')}</span>
      <span className='flex items-center gap-1.5'>
        {summary.pending && <Spinner className='size-3.5' aria-hidden='true' />}
        {t('Ready {{ready}} / {{total}}', {
          ready: summary.ready,
          total: summary.total,
        })}
      </span>
      {reason && (
        <span role='alert' className='text-destructive'>
          {[
            t(clusterReasonKey(reason)),
            clusterReasonDetail(reason, t),
            clusterReasonHint(reason, t),
          ]
            .filter(Boolean)
            .join(' · ')}
        </span>
      )}
      {error}
    </EngineRow>
  )
}

function EngineRow(props: { actions: ReactNode; children: ReactNode }) {
  const { t } = useTranslation()
  return (
    <div
      role='region'
      aria-label={t('Engine status')}
      className='bg-card/50 flex shrink-0 flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2 text-sm'
    >
      <div className='flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1'>
        {props.children}
      </div>
      <div className='flex items-center gap-2'>{props.actions}</div>
    </div>
  )
}
