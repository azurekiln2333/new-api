import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { saveMihomoSettings, synchronizeMihomo } from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import { engineHostLabel } from '../lib/proxy-display'
import type { MihomoSettings } from '../types'

/** External controller state and actions shared by the tab body and footer. */
export function useMihomoExternalSettings(
  settings: MihomoSettings | undefined,
  busy: boolean,
  onBusyChange: (busy: boolean) => void,
  onSaved: () => void
) {
  const { t } = useTranslation()
  const session = useProxySession()
  const [controllerURL, setControllerURL] = useState(
    settings?.controller_url ?? ''
  )
  const [secret, setSecret] = useState('')
  const [listenHost, setListenHost] = useState(() =>
    engineHostLabel(settings?.listen_host ?? '')
  )
  const [portBase, setPortBase] = useState(() =>
    String(settings?.port_base ?? '')
  )
  const [clearSecret, setClearSecret] = useState(false)
  const [error, setError] = useState('')
  const [syncApplied, setSyncApplied] = useState<number | null>(null)
  const storedHostLabel = engineHostLabel(settings?.listen_host ?? '')
  const changed =
    controllerURL !== (settings?.controller_url ?? '') ||
    listenHost.trim() !== storedHostLabel.trim() ||
    Number(portBase) !== settings?.port_base ||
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
    onBusyChange(true)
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
            onSaved()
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
      if (session.isCurrent()) onBusyChange(false)
    }
  }

  return {
    controllerURL,
    setControllerURL,
    secret,
    setSecret,
    listenHost,
    setListenHost,
    portBase,
    setPortBase,
    clearSecret,
    setClearSecret,
    error,
    syncApplied,
    changed,
    perform,
  }
}
