import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import type { CpaImportState } from '../hooks/use-cpa-import'
import { AccountsImportCredentialResult } from './accounts-import-dialog'

export interface CpaImportDialogProps {
  state: CpaImportState
  onClose: () => void
  onReloadSettings: () => void
  reloading: boolean
}

export function CpaImportDialog(props: CpaImportDialogProps) {
  const { t } = useTranslation()
  // The shared proof dialog owns the authorization phase and cancellation.
  if (props.state.phase === 'idle' || props.state.phase === 'authorizing') return null
  const pending = props.state.phase === 'importing'
  return (
    <Dialog
      open
      showCloseButton={false}
      title={t('CPA import results')}
      onOpenChange={(open) => { if (!open) props.onClose() }}
      footer={<>
        <Button variant='outline' onClick={props.onClose}>{pending ? t('Cancel') : t('Close')}</Button>
        {props.state.phase === 'error' && props.state.reloadSettings && <Button disabled={props.reloading} onClick={props.onReloadSettings}>{props.reloading ? t('Loading...') : t('Reload CPA settings')}</Button>}
      </>}
    >
      {pending && <p role='status'>{t('Importing...')}</p>}
      {props.state.phase === 'error' && <p role='alert' className='text-destructive text-sm'>{t(props.state.message)}</p>}
      {props.state.phase === 'result' && <>
        <AccountsImportCredentialResult result={props.state.result} />
        <ul className='text-muted-foreground mt-3 space-y-1 break-words text-sm'>
          {props.state.result.items
            .filter((item) => item.success && typeof item.account_id === 'number' && Number.isSafeInteger(item.account_id) && item.account_id > 0)
            .map((item) => (
              <li key={item.index}>{t('Credential {{index}}: Local account #{{accountId}}', { index: item.index + 1, accountId: item.account_id })}</li>
            ))}
        </ul>
      </>}
    </Dialog>
  )
}
