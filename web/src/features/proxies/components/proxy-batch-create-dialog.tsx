import { useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { handleServerError } from '@/lib/handle-server-error'

import { batchCreateProxies } from '../api'
import { useProxySession } from '../hooks/use-proxy-session'

const MAX_BATCH_BYTES = 1024 * 1024

export function ProxyBatchCreateDialog(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
  onCreated: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const [data, setData] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (busy) return
    if (
      !data.trim() ||
      new TextEncoder().encode(data).byteLength > MAX_BATCH_BYTES
    ) {
      setError(t('Invalid proxy data'))
      return
    }
    setBusy(true)
    setError('')
    try {
      const authorized = await session.authorize('batch_create', [])
      if (!authorized) return
      try {
        if (!session.isCurrent()) return
        const result = await batchCreateProxies(
          data,
          authorized.proof,
          authorized.request.signal
        )
        if (!session.isCurrent()) return
        setData('')
        toast.success(
          t('Created {{count}} proxies; skipped {{skipped}}', {
            count: result.created,
            skipped: result.skipped,
          })
        )
        props.onCreated()
      } finally {
        authorized.request.finish()
      }
    } catch (failure) {
      if (session.isCurrent()) {
        setError(t('Failed to create proxies'))
        handleServerError(failure, t('Failed to create proxies'))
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
            setData('')
            setError('')
          }
          props.onOpenChange(open)
        }
      }}
      title={t('Batch create proxies')}
      description={t('Enter one proxy URL per line.')}
      contentClassName='sm:max-w-xl'
    >
      <form onSubmit={(event) => void submit(event)} className='space-y-4'>
        <fieldset disabled={busy} className='min-w-0 space-y-4'>
          <div className='space-y-2'>
            <Label htmlFor='proxy-batch-data'>{t('Proxy URLs')}</Label>
            <Textarea
              id='proxy-batch-data'
              value={data}
              onChange={(event) => setData(event.target.value)}
              rows={8}
              maxLength={MAX_BATCH_BYTES}
              required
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
          <Button type='submit' disabled={busy || !data.trim()}>
            {t(busy ? 'Creating...' : 'Create proxies')}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}
