import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { PasswordInput } from '@/components/password-input'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  deployMihomo,
  getMihomoSettings,
  getProxyCluster,
  saveMihomoSettings,
  synchronizeMihomo,
} from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import { clusterNodeStatusLabel, engineHostLabel } from '../lib/proxy-display'
import type { MihomoSettings, ProxyCluster } from '../types'

function clusterStatusVariant(
  status: ProxyCluster['nodes'][number]['status']
): 'default' | 'secondary' | 'destructive' | 'outline' {
  switch (status) {
    case 'ready':
      return 'default'
    case 'failed':
      return 'destructive'
    case 'disabled':
      return 'outline'
    default:
      return 'secondary'
  }
}

export function MihomoSettingsDialog(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
  onSaved: () => void
  /** A non-closing change (cluster deployment) that refreshes the page. */
  onChanged?: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const [busy, setBusy] = useState(false)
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
  })
  return (
    <Dialog
      open={props.open}
      onOpenChange={(open) => {
        if (!busy) props.onOpenChange(open)
      }}
      title={t('Proxy engine settings')}
      description={t(
        'Leave empty to manage ordinary proxies and cluster egress without an external engine.'
      )}
      contentClassName='sm:max-w-lg'
    >
      {settings.isPending && <LoadingState />}
      {settings.isError && (
        <ErrorState
          title={t('Failed to load engine settings')}
          onRetry={() => void settings.refetch()}
        />
      )}
      {settings.data && (
        <>
          <MihomoSettingsForm
            settings={settings.data}
            busy={busy}
            onBusyChange={setBusy}
            onSaved={props.onSaved}
            onCancel={() => props.onOpenChange(false)}
          />
          <ClusterEnginePanel
            busy={busy}
            onBusyChange={setBusy}
            onDeployed={props.onChanged}
          />
        </>
      )}
    </Dialog>
  )
}

/** One-click managed engine deployment and per-instance state. */
function ClusterEnginePanel(props: {
  busy: boolean
  onBusyChange: (busy: boolean) => void
  onDeployed?: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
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
  })
  const deploy = async (enabled: boolean) => {
    if (props.busy) return
    props.onBusyChange(true)
    setError('')
    try {
      const authorized = await session.authorize('mihomo_deploy', [])
      if (!authorized) return
      try {
        if (!session.isCurrent()) return
        await deployMihomo(enabled, authorized.proof, authorized.request.signal)
        if (!session.isCurrent()) return
        // Keep the dialog open so every instance's applied state stays in view.
        await cluster.refetch()
        if (session.isCurrent()) props.onDeployed?.()
      } finally {
        authorized.request.finish()
      }
    } catch (failure) {
      if (session.isCurrent()) {
        markServerErrorHandled(failure)
        setError(
          getServerErrorMessage(failure, t('Failed to deploy the engine'))
        )
      }
    } finally {
      if (session.isCurrent()) props.onBusyChange(false)
    }
  }
  const data = cluster.data
  const enabled = data?.local_enabled ?? false
  return (
    <section className='space-y-3 border-t pt-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='min-w-0'>
          <p className='text-sm font-medium'>{t('Cluster engine')}</p>
          <p className='text-muted-foreground text-xs'>
            {t('Deploy the managed engine to every instance.')}
          </p>
        </div>
        <Button
          type='button'
          variant={enabled ? 'outline' : 'default'}
          disabled={props.busy || cluster.isPending}
          onClick={() => void deploy(!enabled)}
        >
          {t(enabled ? 'Disable cluster engine' : 'Enable cluster engine')}
        </Button>
      </div>
      <p className='text-muted-foreground text-xs'>
        {enabled
          ? t('Run the managed engine on this instance')
          : t('Engine is not deployed on the cluster')}
      </p>
      {cluster.isPending && <LoadingState />}
      {cluster.isError && (
        <ErrorState
          title={t('Failed to load cluster')}
          onRetry={() => void cluster.refetch()}
        />
      )}
      {data && data.nodes.length === 0 && (
        <p className='text-muted-foreground text-xs'>
          {t('No instances reported yet.')}
        </p>
      )}
      {data && data.nodes.length > 0 && (
        <div className='overflow-x-auto'>
          <table className='w-full min-w-[420px] text-left text-xs'>
            <thead className='text-muted-foreground'>
              <tr>
                <th className='p-2 font-medium'>{t('Name')}</th>
                <th className='p-2 font-medium'>{t('Domain')}</th>
                <th className='p-2 font-medium'>{t('Status')}</th>
                <th className='p-2 font-medium'>{t('Applied')}</th>
              </tr>
            </thead>
            <tbody>
              {data.nodes.map((node) => (
                <tr key={node.name} className='border-t' data-node={node.name}>
                  <td className='p-2 break-all'>{node.name}</td>
                  <td className='p-2 font-mono break-all'>
                    {node.domain || '-'}
                  </td>
                  <td className='p-2'>
                    <Badge variant={clusterStatusVariant(node.status)}>
                      {t(clusterNodeStatusLabel(node.status))}
                    </Badge>
                  </td>
                  <td className='p-2'>{node.applied}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {error && (
        <p role='alert' className='text-destructive text-sm'>
          {error}
        </p>
      )}
    </section>
  )
}

function MihomoSettingsForm(props: {
  settings: MihomoSettings
  busy: boolean
  onBusyChange: (busy: boolean) => void
  onSaved: () => void
  onCancel: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const [controllerURL, setControllerURL] = useState(
    props.settings.controller_url
  )
  const [secret, setSecret] = useState('')
  const storedHostLabel = engineHostLabel(props.settings.listen_host)
  const [listenHost, setListenHost] = useState(storedHostLabel)
  const [portBase, setPortBase] = useState(String(props.settings.port_base))
  const [clearSecret, setClearSecret] = useState(false)
  const busy = props.busy
  const [error, setError] = useState('')
  const [syncApplied, setSyncApplied] = useState<number | null>(null)
  // Unchanged fields (including the neutral default host) keep save disabled.
  const changed =
    controllerURL !== props.settings.controller_url ||
    listenHost.trim() !== storedHostLabel.trim() ||
    Number(portBase) !== props.settings.port_base ||
    !!secret ||
    clearSecret

  const perform = async (sync: boolean) => {
    if (busy) return
    const port = Number(portBase)
    if (
      !sync &&
      (!listenHost.trim() ||
        !Number.isInteger(port) ||
        port < 1024 ||
        port > 65535)
    ) {
      setError(t('Invalid proxy data'))
      return
    }
    props.onBusyChange(true)
    setError('')
    try {
      const request = session.beginRequest()
      try {
        if (!session.isCurrent()) return
        if (sync) {
          const result = await synchronizeMihomo(request.signal)
          if (session.isCurrent()) setSyncApplied(result.applied)
          return
        }
        const authorized = await session.authorize('mihomo_settings', [])
        if (!authorized) return
        try {
          await saveMihomoSettings(
            {
              controller_url: controllerURL.trim(),
              listen_host: listenHost.trim(),
              port_base: port,
              ...(secret ? { secret } : {}),
              ...(clearSecret ? { clear_secret: true } : {}),
            },
            authorized.proof,
            authorized.request.signal
          )
          if (session.isCurrent()) {
            setSecret('')
            props.onSaved()
          }
        } finally {
          authorized.request.finish()
        }
      } finally {
        request.finish()
      }
    } catch (failure) {
      if (session.isCurrent()) {
        markServerErrorHandled(failure)
        setError(
          getServerErrorMessage(
            failure,
            t(
              sync
                ? 'Failed to synchronize nodes'
                : 'Failed to save engine settings'
            )
          )
        )
      }
    } finally {
      if (session.isCurrent()) props.onBusyChange(false)
    }
  }
  return (
    <form
      onSubmit={(event) => {
        event.preventDefault()
        void perform(false)
      }}
      className='space-y-4'
    >
      <fieldset disabled={busy} className='space-y-4'>
        <div className='space-y-2'>
          <Label htmlFor='mihomo-controller'>{t('Controller URL')}</Label>
          <Input
            id='mihomo-controller'
            type='url'
            value={controllerURL}
            onChange={(event) => setControllerURL(event.target.value)}
            placeholder='http://127.0.0.1:9090'
            maxLength={2048}
          />
        </div>
        <div className='space-y-2'>
          <Label htmlFor='mihomo-secret'>{t('Controller secret')}</Label>
          <PasswordInput
            id='mihomo-secret'
            value={secret}
            onChange={(event) => setSecret(event.target.value)}
            disabled={clearSecret}
            autoComplete='new-password'
            placeholder={
              props.settings.secret_configured ? t('Configured') : ''
            }
            maxLength={8192}
          />
        </div>
        <div className='grid gap-3 sm:grid-cols-2'>
          <div className='space-y-2'>
            <Label htmlFor='mihomo-host'>{t('Listener host')}</Label>
            <Input
              id='mihomo-host'
              value={listenHost}
              onChange={(event) => setListenHost(event.target.value)}
              placeholder='127.0.0.1'
              required
              maxLength={255}
            />
          </div>
          <div className='space-y-2'>
            <Label htmlFor='mihomo-port'>{t('Listener port base')}</Label>
            <Input
              id='mihomo-port'
              type='number'
              min={1024}
              max={65535}
              step={1}
              value={portBase}
              onChange={(event) => setPortBase(event.target.value)}
              required
            />
          </div>
        </div>
        {props.settings.secret_configured && (
          <div className='flex items-center gap-2'>
            <Checkbox
              id='mihomo-clear-secret'
              checked={clearSecret}
              onCheckedChange={(value) => setClearSecret(value === true)}
            />
            <Label htmlFor='mihomo-clear-secret'>
              {t('Clear saved controller secret')}
            </Label>
          </div>
        )}
      </fieldset>
      <p className='text-muted-foreground text-xs'>
        {t(
          'The controller secret is write-only. Leave it blank to keep the saved secret.'
        )}
      </p>
      {error && (
        <p role='alert' className='text-destructive text-sm'>
          {error}
        </p>
      )}
      {syncApplied !== null && (
        <p role='status' className='text-sm'>
          {t('Synchronized {{count}} nodes', { count: syncApplied })}
        </p>
      )}
      <div className='flex flex-wrap justify-end gap-2'>
        <Button
          type='button'
          variant='outline'
          disabled={busy || changed || !props.settings.controller_url}
          onClick={() => void perform(true)}
        >
          {t('Sync nodes')}
        </Button>
        <Button
          type='button'
          variant='outline'
          disabled={busy}
          onClick={props.onCancel}
        >
          {t('Cancel')}
        </Button>
        <Button type='submit' disabled={busy}>
          {t(busy ? 'Saving...' : 'Save settings')}
        </Button>
      </div>
    </form>
  )
}
