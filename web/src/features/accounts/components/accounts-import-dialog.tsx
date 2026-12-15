import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { handleServerError } from '@/lib/handle-server-error'

import { importAccounts } from '../api'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import type { AccountImportResult } from '../types'
import { useAccounts } from './accounts-provider'

export function AccountsImportResult(props: { result: AccountImportResult }) {
  const { t } = useTranslation()
  return (
    <div role='status' className='space-y-3 break-words'>
      <p>{t('Imported {{created}} accounts; {{failed}} failed', { created: props.result.account_created, failed: props.result.account_failed })}</p>
      <p className='text-muted-foreground text-sm'>{t('Preserved {{created}} proxies; {{reused}} reused; {{failed}} failed', { created: props.result.proxy_created, reused: props.result.proxy_reused, failed: props.result.proxy_failed })}</p>
      {props.result.errors?.length ? <ul className='text-destructive list-inside list-disc text-sm'>{props.result.errors.map((error, index) => <li key={`${error.kind}-${index}`}>{t(error.message)}</li>)}</ul> : null}
    </div>
  )
}

export function AccountsImportDialog(props: { onClose: () => void }) {
  const { t } = useTranslation()
  const { authorize, verificationActive } = useAccounts()
  const client = useQueryClient()
  const scope = useAccountRequestScope()
  const pendingRequest = useRef<ReturnType<typeof scope.begin> | null>(null)
  const [file, setFile] = useState<File | null>(null)
  const [error, setError] = useState('')
  const mutation = useMutation({
    mutationFn: async () => {
      if (!file || file.size > 16 * 1024 * 1024) {
        setError(t('Select a sub2api JSON file up to 16 MB'))
        return null
      }
      const owner = scope.begin()
      pendingRequest.current = owner
      try {
        const payload = await file.text()
        if (!owner.isCurrent()) return null
        try {
          JSON.parse(payload)
        } catch {
          setError(t('Invalid sub2api account file'))
          return null
        }
        const proof = await authorize('import', [])
        if (!proof || !owner.isCurrent()) return null
        const result = await importAccounts(payload, proof, owner.signal)
        return owner.isCurrent() ? result : null
      } catch (failure) {
        if (owner.isCurrent()) handleServerError(failure)
        return null
      } finally { owner.finish() }
    },
    onSuccess: (result) => {
      if (!result || !pendingRequest.current?.isCurrent()) return
      setFile(null)
      void client.invalidateQueries({ queryKey: scope.queryKey })
    },
    retry: false,
    meta: { errorToast: false },
  })
  return (
    <Dialog open modal={!verificationActive} title={t('Import accounts')} onOpenChange={(open) => { if (!open && !mutation.isPending) props.onClose() }} footer={<><Button variant='outline' disabled={mutation.isPending} onClick={props.onClose}>{t('Close')}</Button>{!mutation.data && <Button disabled={mutation.isPending || !file} onClick={() => { setError(''); mutation.mutate() }}>{mutation.isPending ? t('Loading...') : t('Import')}</Button>}</>}>
      {mutation.data ? <AccountsImportResult result={mutation.data} /> : <div className='space-y-3'><Label htmlFor='accounts-import'>{t('sub2api JSON file')}</Label><Input id='accounts-import' type='file' accept='.json,application/json' disabled={mutation.isPending} onChange={(event) => setFile(event.target.files?.[0] ?? null)} /><p className='text-muted-foreground text-sm'>{t('Accounts and proxy backup fields are preserved. Proxy connections are configured separately.')}</p>{error && <p role='alert' className='text-destructive'>{error}</p>}</div>}
    </Dialog>
  )
}
