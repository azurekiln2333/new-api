import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { PasswordInput } from '@/components/password-input'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Spinner } from '@/components/ui/spinner'

import {
  clusterPhaseText,
  clusterReasonDetail,
  clusterReasonHint,
  clusterReasonKey,
  clusterStatusText,
  clusterStatusVariant,
  isClusterNodeOffline,
  readClusterShowOffline,
  writeClusterShowOffline,
} from '../lib/mihomo-engine-status'
import type {
  ClusterEngineSummary,
  MihomoSettings,
  ProxyCluster,
} from '../types'

/**
 * Managed cluster engine panel: one switch, a summary line, the per-instance
 * deployment table with each stage and failure reason, and a persisted
 * "show offline instances" toggle.
 */
export function ClusterEnginePanel(props: {
  busy: boolean
  busyAction: 'enable' | 'disable' | 'none'
  onDeploy: (enabled: boolean) => void
  cluster: ProxyCluster | undefined
  summary: ClusterEngineSummary
  isPending: boolean
  isError: boolean
  onRetryLoad: () => void
  /** False while the dialog is closed: the poll timer stops. */
  active: boolean
  onRefreshed: () => void
}) {
  const { t } = useTranslation()
  const { active, pending, onRefreshed } = {
    active: props.active,
    pending: props.summary.pending,
    onRefreshed: props.onRefreshed,
  }
  const [showOffline, setShowOffline] = useState<boolean>(() =>
    readClusterShowOffline()
  )
  const polling = useRef(false)

  // Poll every 2 seconds while the dialog is open and any online instance is
  // still settling. The parent stops polling once every instance is terminal.
  useEffect(() => {
    if (!active || !pending || props.busy) {
      polling.current = false
      return
    }
    const timer = window.setInterval(() => {
      if (polling.current) return
      polling.current = true
      onRefreshed()
      window.setTimeout(() => {
        polling.current = false
      }, 500)
    }, 2000)
    return () => window.clearInterval(timer)
  }, [active, pending, props.busy, onRefreshed])

  const data = props.cluster
  const enabled = data?.local_enabled ?? false
  const nodes = data?.nodes ?? []
  const offlineCount = nodes.filter(isClusterNodeOffline).length
  // Master first, then local, then natural name order; the list sorts the same
  // way as the system instances panel.
  const sorted = [...nodes].sort((a, b) => {
    if (Boolean(a.is_master) !== Boolean(b.is_master)) {
      return a.is_master ? -1 : 1
    }
    if (Boolean(a.is_local) !== Boolean(b.is_local)) {
      return a.is_local ? -1 : 1
    }
    return a.name.localeCompare(b.name, undefined, { numeric: true })
  })
  const visible = showOffline
    ? sorted
    : sorted.filter((node) => !isClusterNodeOffline(node))
  const summary = props.summary

  const toggleOffline = (value: boolean) => {
    setShowOffline(value)
    writeClusterShowOffline(value)
  }

  const enableLabel = t(
    props.busy && props.busyAction === 'enable'
      ? 'Enabling…'
      : 'Enable cluster engine'
  )
  const disableLabel = t(
    props.busy && props.busyAction === 'disable'
      ? 'Disabling…'
      : 'Disable cluster engine'
  )

  return (
    <section className='space-y-3'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <div className='flex min-w-0 items-center gap-2'>
          <p className='text-sm font-medium'>{t('Cluster engine')}</p>
          {enabled && (
            <Badge variant={summary.failed > 0 ? 'destructive' : 'secondary'}>
              <span role='status' aria-busy={summary.pending || props.busy}>
                {t('Ready {{ready}} / {{total}}', {
                  ready: summary.ready,
                  total: summary.total,
                })}
              </span>
            </Badge>
          )}
        </div>
        <Button
          type='button'
          variant={enabled ? 'outline' : 'default'}
          disabled={props.busy || props.isPending}
          onClick={() => props.onDeploy(!enabled)}
        >
          {props.busy && <Spinner className='size-3.5' aria-hidden='true' />}
          {enabled ? disableLabel : enableLabel}
        </Button>
      </div>
      {enabled && summary.failed > 0 && (
        <div role='alert' className='text-destructive space-y-1 text-xs'>
          <p className='font-medium'>
            {t('{{count}} instances failed to start', {
              count: summary.failed,
            })}
          </p>
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={props.busy}
            onClick={() => props.onDeploy(true)}
          >
            {t('Retry')}
          </Button>
        </div>
      )}
      {props.isPending && <Spinner className='size-4' aria-hidden='true' />}
      {props.isError && (
        <p role='alert' className='text-destructive text-sm'>
          {t('Failed to load cluster')}{' '}
          <Button
            type='button'
            size='sm'
            variant='outline'
            onClick={props.onRetryLoad}
          >
            {t('Retry')}
          </Button>
        </p>
      )}
      {enabled && !props.isPending && data && (
        <label className='text-muted-foreground flex items-center gap-2 text-xs'>
          <Checkbox
            checked={showOffline}
            onCheckedChange={(value) => toggleOffline(value === true)}
          />
          {t('Show offline instances ({{count}})', { count: offlineCount })}
        </label>
      )}
      {data && nodes.length === 0 && (
        <p className='text-muted-foreground text-xs'>
          {t('No instances reported yet.')}
        </p>
      )}
      {data && visible.length > 0 && (
        <div className='overflow-x-auto'>
          <table
            className='w-full text-start text-xs'
            aria-busy={summary.pending}
          >
            <thead className='text-muted-foreground'>
              <tr>
                <th className='p-2 text-start font-medium'>{t('Name')}</th>
                <th className='p-2 text-start font-medium'>{t('Domain')}</th>
                <th className='p-2 text-start font-medium'>{t('Status')}</th>
                <th className='p-2 text-start font-medium'>{t('Applied')}</th>
              </tr>
            </thead>
            <tbody>
              {visible.map((node) => (
                <tr key={node.name} className='border-t' data-node={node.name}>
                  <td className='p-2 break-all'>
                    <span>{node.name}</span>
                    {node.is_master && (
                      <Badge variant='secondary' className='ms-1'>
                        {t('Master')}
                      </Badge>
                    )}
                    {node.is_local && (
                      <Badge variant='outline' className='ms-1'>
                        {t('Local')}
                      </Badge>
                    )}
                  </td>
                  <td className='p-2 break-all'>
                    {node.domain ? (
                      node.domain
                    ) : (
                      <span className='text-muted-foreground'>
                        {t('Not set')}
                      </span>
                    )}
                  </td>
                  <td className='p-2'>
                    <Badge variant={clusterStatusVariant(node)}>
                      {clusterStatusText(node, t)}
                    </Badge>
                    {node.status === 'pending' && node.online && (
                      <span className='text-muted-foreground ms-2'>
                        {clusterPhaseText(node, t)}
                      </span>
                    )}
                    {node.status === 'failed' && node.reason && (
                      <>
                        <span className='text-destructive mt-1 block font-medium'>
                          {t(clusterReasonKey(node.reason))}
                          {clusterReasonDetail(node.reason, t) &&
                            ` · ${clusterReasonDetail(node.reason, t)}`}
                        </span>
                        <span className='text-muted-foreground block'>
                          {clusterReasonHint(node.reason, t)}
                        </span>
                      </>
                    )}
                    {node.skipped && node.skipped.length > 0 && (
                      <span className='text-destructive mt-1 block font-medium'>
                        {node.skipped.map((skip) => (
                          <span
                            key={`${skip.code}-${skip.node ?? ''}`}
                            className='block'
                          >
                            {t(clusterReasonKey(skip))}
                            {clusterReasonDetail(skip, t) &&
                              ` · ${clusterReasonDetail(skip, t)}`}
                          </span>
                        ))}
                      </span>
                    )}
                  </td>
                  <td className='p-2'>{node.applied}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}

/** External controller form rendered in the external tab body. */
export function MihomoExternalSettingsFields(props: {
  settings: MihomoSettings
  busy: boolean
  onBusyChange: (busy: boolean) => void
  onSaved: () => void
  secret: string
  onSecretChange: (value: string) => void
  clearSecret: boolean
  onClearSecretChange: (value: boolean) => void
  controllerURL: string
  onControllerURLChange: (value: string) => void
  listenHost: string
  onListenHostChange: (value: string) => void
  portBase: string
  onPortBaseChange: (value: string) => void
  error: string
  syncApplied: number | null
  onSync: () => void
}) {
  const { t } = useTranslation()
  const busy = props.busy
  return (
    <div className='space-y-4'>
      <fieldset disabled={busy} className='min-w-0 space-y-4'>
        <div className='space-y-2'>
          <Label htmlFor='mihomo-controller'>{t('Controller URL')}</Label>
          <Input
            id='mihomo-controller'
            type='url'
            value={props.controllerURL}
            onChange={(event) =>
              props.onControllerURLChange(event.target.value)
            }
            placeholder='http://127.0.0.1:9090'
            maxLength={2048}
          />
          <p className='text-muted-foreground text-xs'>
            {t(
              'Leave empty to manage ordinary proxies and cluster egress without an external engine.'
            )}
          </p>
        </div>
        <div className='space-y-2'>
          <Label htmlFor='mihomo-secret'>{t('Controller secret')}</Label>
          <PasswordInput
            id='mihomo-secret'
            value={props.secret}
            onChange={(event) => props.onSecretChange(event.target.value)}
            disabled={props.clearSecret}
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
              value={props.listenHost}
              onChange={(event) => props.onListenHostChange(event.target.value)}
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
              value={props.portBase}
              onChange={(event) => props.onPortBaseChange(event.target.value)}
              required
            />
          </div>
        </div>
        {props.settings.secret_configured && (
          <div className='flex items-center gap-2'>
            <Checkbox
              id='mihomo-clear-secret'
              checked={props.clearSecret}
              onCheckedChange={(value) =>
                props.onClearSecretChange(value === true)
              }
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
      {props.error && (
        <p role='alert' className='text-destructive text-sm'>
          {props.error}
        </p>
      )}
      {props.syncApplied !== null && (
        <p role='status' className='text-sm'>
          {t('Synchronized {{count}} nodes', { count: props.syncApplied })}
        </p>
      )}
    </div>
  )
}

/** Footer actions for the external tab. */
export function MihomoExternalSettingsActions(props: {
  settings: MihomoSettings | undefined
  busy: boolean
  onCancel: () => void
  onSave: () => void
  onSync: () => void
  syncDisabled: boolean
}) {
  const { t } = useTranslation()
  if (!props.settings) return null
  return (
    <div className='flex w-full flex-wrap justify-end gap-2'>
      <Button
        type='button'
        variant='outline'
        disabled={
          props.busy || props.syncDisabled || !props.settings.controller_url
        }
        onClick={props.onSync}
      >
        {t('Sync nodes')}
      </Button>
      <Button
        type='button'
        variant='outline'
        disabled={props.busy}
        onClick={props.onCancel}
      >
        {t('Cancel')}
      </Button>
      <Button type='button' disabled={props.busy} onClick={props.onSave}>
        {t(props.busy ? 'Saving...' : 'Save settings')}
      </Button>
    </div>
  )
}
