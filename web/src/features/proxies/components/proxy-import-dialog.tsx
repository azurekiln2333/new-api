import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { handleServerError } from '@/lib/handle-server-error'

import { importProxies } from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import type { ProxyDataPayload } from '../types'

const MAX_PROXY_BUNDLE_BYTES = 5 * 1024 * 1024

function parseProxyBundle(value: string): ProxyDataPayload | null {
  if (new TextEncoder().encode(value).byteLength > MAX_PROXY_BUNDLE_BYTES) {
    return null
  }
  try {
    const parsed: unknown = JSON.parse(value)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return null
    }
    const bundle = parsed as Partial<ProxyDataPayload>
    if (
      (bundle.type !== undefined &&
        bundle.type !== 'sub2api-data' &&
        bundle.type !== 'sub2api-bundle') ||
      (bundle.version !== undefined &&
        bundle.version !== 0 &&
        bundle.version !== 1) ||
      !Array.isArray(bundle.proxies) ||
      !Array.isArray(bundle.accounts)
    ) {
      return null
    }
    return bundle as ProxyDataPayload
  } catch {
    return null
  }
}

export function ProxyImportDialog(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
  onImported: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const [json, setJSON] = useState('')
  const [fileName, setFileName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const readVersion = useRef(0)
  useEffect(
    () => () => {
      readVersion.current++
    },
    []
  )

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (busy) return
    const bundle = parseProxyBundle(json)
    if (!bundle) {
      setError(t('Invalid proxy data'))
      return
    }
    setBusy(true)
    setError('')
    try {
      const authorized = await session.authorize('import', [])
      if (!authorized) return
      try {
        if (!session.isCurrent()) return
        const result = await importProxies(
          bundle,
          authorized.proof,
          authorized.request.signal
        )
        if (!session.isCurrent()) return
        setJSON('')
        setFileName('')
        toast.success(t('Proxy data imported'))
        if (result.errors?.length) {
          setError(t('Some proxies could not be imported'))
        }
        props.onImported()
      } finally {
        authorized.request.finish()
      }
    } catch (failure) {
      if (session.isCurrent()) {
        setError(t('Failed to import proxies'))
        handleServerError(failure, t('Failed to import proxies'))
      }
    } finally {
      if (session.isCurrent()) setBusy(false)
    }
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={(open) => {
        if (!busy) {
          if (!open) {
            readVersion.current++
            setJSON('')
            setFileName('')
            setError('')
          }
          props.onOpenChange(open)
        }
      }}
      title={t('Import proxies')}
      description={t(
        'Import a sub2api DataPayload containing proxies and no accounts. Proxy credentials stay write-only.'
      )}
      contentClassName='sm:max-w-xl'
    >
      <form onSubmit={(event) => void submit(event)} className='space-y-4'>
        <fieldset disabled={busy} className='min-w-0 space-y-4'>
          <div className='space-y-2'>
            <Label htmlFor='proxy-import-file'>{t('Proxy bundle file')}</Label>
            <Input
              id='proxy-import-file'
              type='file'
              accept='.json,application/json'
              onChange={(event) => {
                const file = event.currentTarget.files?.[0]
                const version = ++readVersion.current
                setFileName(file?.name ?? '')
                setJSON('')
                if (!file || file.size > MAX_PROXY_BUNDLE_BYTES) {
                  if (file) setError(t('Invalid proxy data'))
                  return
                }
                void file
                  .text()
                  .then((text) => {
                    if (
                      session.isCurrent() &&
                      readVersion.current === version
                    ) {
                      setJSON(text)
                    }
                  })
                  .catch(() => {
                    if (
                      session.isCurrent() &&
                      readVersion.current === version
                    ) {
                      setError(t('Invalid proxy data'))
                    }
                  })
              }}
            />
          </div>
          <p className='text-muted-foreground text-xs'>
            {fileName ||
              t('Select a proxy JSON file or paste a proxy-only DataPayload.')}
          </p>
          <div className='space-y-2'>
            <Label htmlFor='proxy-import-json'>
              {t('Proxy DataPayload JSON')}
            </Label>
            <Textarea
              id='proxy-import-json'
              value={fileName ? '' : json}
              onChange={(event) => {
                readVersion.current++
                setFileName('')
                setJSON(event.target.value)
              }}
              rows={8}
              maxLength={MAX_PROXY_BUNDLE_BYTES}
            />
          </div>
        </fieldset>
        {error && (
          <p role='alert' className='text-destructive text-sm'>
            {error}
          </p>
        )}
        <div className='flex justify-end gap-2'>
          <Button
            type='button'
            variant='outline'
            disabled={busy}
            onClick={() => props.onOpenChange(false)}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' disabled={busy || !parseProxyBundle(json)}>
            {t(busy ? 'Importing...' : 'Import proxies')}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}
