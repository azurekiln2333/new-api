import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { deployMihomo, getMihomoSettings, getProxyCluster } from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import { clusterEngineSummary } from '../lib/mihomo-engine-status'
import type { ProxyCluster } from '../types'
import {
  ClusterEnginePanel,
  MihomoExternalSettingsActions,
  MihomoExternalSettingsFields,
} from './mihomo-engine-parts'
import { useMihomoExternalSettings } from './mihomo-external-settings'

/** Poll interval used while a deployment is still settling. */
const CLUSTER_POLL_INTERVAL_MS = 2000

/**
 * Engine settings dialog with two tabs:
 * - 集群引擎 (default): one-click managed cluster deployment with per-instance
 *   progress, failure reasons and retry.
 * - 外部引擎: external controller form; its actions sit in the dialog footer.
 */
export function MihomoSettingsDialog(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
  onSaved: () => void
  /** A non-closing change (cluster deployment) that refreshes the page. */
  onChanged?: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const queryClient = useQueryClient()
  const [tab, setTab] = useState<'cluster' | 'external'>('cluster')
  const [busy, setBusy] = useState(false)
  const [action, setAction] = useState<'enable' | 'disable' | 'none'>('none')
  const [deployError, setDeployError] = useState('')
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
    enabled: props.open,
  })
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
    enabled: props.open,
    refetchInterval: (query) => {
      if (!props.open) return false
      return clusterEngineSummary(query.state.data, false).pending
        ? CLUSTER_POLL_INTERVAL_MS
        : false
    },
  })
  const deploying = busy && action !== 'none'
  const summary = clusterEngineSummary(cluster.data, deploying)
  const enabled = cluster.data?.local_enabled ?? false
  const refreshCluster = async () => {
    await queryClient.invalidateQueries({
      queryKey: [...session.queryKey, 'proxy-cluster'],
    })
  }
  // While the switch request is in flight the dialog keeps it in view and the
  // per-instance state is refreshed until every instance settles.
  useEffect(() => {
    if (!props.open || !deploying) return
    const timer = window.setInterval(() => {
      void queryClient.invalidateQueries({
        queryKey: [...session.queryKey, 'proxy-cluster'],
      })
    }, CLUSTER_POLL_INTERVAL_MS)
    return () => window.clearInterval(timer)
  }, [props.open, deploying, queryClient, session])

  const deploy = async (next: boolean) => {
    if (busy) return
    setBusy(true)
    setAction(next ? 'enable' : 'disable')
    setDeployError('')
    try {
      const authorized = await session.authorize('mihomo_deploy', [])
      if (!authorized) return
      try {
        if (!session.isCurrent()) return
        await deployMihomo(next, authorized.proof, authorized.request.signal)
        if (!session.isCurrent()) return
        await refreshCluster()
        props.onChanged?.()
      } finally {
        authorized.request.finish()
      }
    } catch (failure) {
      if (session.isCurrent()) {
        markServerErrorHandled(failure)
        setDeployError(
          getServerErrorMessage(failure, t('Failed to deploy the engine'))
        )
      }
    } finally {
      if (session.isCurrent()) {
        setBusy(false)
        setAction('none')
      }
    }
  }

  const external = useMihomoExternalSettings(
    settings.data,
    busy,
    setBusy,
    props.onSaved
  )

  const footer =
    tab === 'external' && settings.data ? (
      <MihomoExternalSettingsActions
        settings={settings.data}
        busy={busy}
        syncEnabled={
          external.changed &&
          !external.secret &&
          !!settings.data.controller_url
        }
        onSave={() => void external.perform(false)}
        onSync={() => void external.perform(true)}
        onCancel={() => props.onOpenChange(false)}
      />
    ) : undefined

  return (
    <Dialog
      open={props.open}
      onOpenChange={(open) => props.onOpenChange(open)}
      title={t('Proxy engine settings')}
      description={t(
        'Leave empty to manage ordinary proxies and cluster egress without an external engine.'
      )}
      contentClassName='sm:max-w-2xl'
      footer={footer}
    >
      <Tabs
        value={tab}
        onValueChange={(value) => {
          if (value === 'cluster' || value === 'external') setTab(value)
        }}
      >
        <TabsList aria-label={t('Proxy engine settings')}>
          <TabsTrigger value='cluster'>{t('Cluster engine')}</TabsTrigger>
          <TabsTrigger value='external'>{t('External engine')}</TabsTrigger>
        </TabsList>
        <TabsContent value='cluster' className='space-y-3 pt-3'>
          <ClusterEnginePanel
            busy={busy}
            busyAction={action}
            onDeploy={(next) => void deploy(next)}
            cluster={cluster.data}
            summary={summary}
            isPending={cluster.isPending}
            isError={cluster.isError}
            onRetryLoad={() => void cluster.refetch()}
            active={props.open}
            onRefreshed={() => void refreshCluster()}
          />
          {deployError && (
            <p role='alert' className='text-destructive text-sm'>
              {deployError}
            </p>
          )}
          {enabled && (
            <p className='text-muted-foreground text-xs'>
              {t(
                'Enabling the cluster engine overrides the saved external controller address. Disabling restores it.'
              )}
            </p>
          )}
        </TabsContent>
        <TabsContent value='external' className='space-y-3 pt-3'>
          {settings.isPending && <LoadingState />}
          {settings.isError && (
            <ErrorState
              title={t('Failed to load engine settings')}
              onRetry={() => void settings.refetch()}
            />
          )}
          {settings.data && (
            <MihomoExternalSettingsFields
              settings={settings.data}
              busy={busy}
              onBusyChange={setBusy}
              onSaved={props.onSaved}
              secret={external.secret}
              onSecretChange={external.setSecret}
              clearSecret={external.clearSecret}
              onClearSecretChange={external.setClearSecret}
              controllerURL={external.controllerURL}
              onControllerURLChange={external.setControllerURL}
              listenHost={external.listenHost}
              onListenHostChange={external.setListenHost}
              portBase={external.portBase}
              onPortBaseChange={external.setPortBase}
              error={external.error}
              syncApplied={external.syncApplied}
              onSync={() => void external.perform(true)}
            />
          )}
        </TabsContent>
      </Tabs>
    </Dialog>
  )
}

/** Kept for callers that only need the cluster data type. */
export type { ProxyCluster }
