import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { PasswordInput } from '@/components/password-input'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  getMihomoSettings,
  saveMihomoSettings,
  synchronizeMihomo,
} from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import { engineHostLabel } from '../lib/proxy-display'
import type { MihomoSettings } from '../types'

export function MihomoSettingsDialog(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
  onSaved: () => void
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
        <MihomoSettingsForm
          settings={settings.data}
          busy={busy}
          onBusyChange={setBusy}
          onSaved={props.onSaved}
          onCancel={() => props.onOpenChange(false)}
        />
      )}
    </Dialog>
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
      const authorized = await session.authorize(
        sync ? 'mihomo_sync' : 'mihomo_settings',
        []
      )
      if (!authorized) return
      try {
        if (!session.isCurrent()) return
        if (sync) {
          const result = await synchronizeMihomo(
            authorized.proof,
            authorized.request.signal
          )
          if (session.isCurrent()) setSyncApplied(result.applied)
        } else {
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
        }
      } finally {
        authorized.request.finish()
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
