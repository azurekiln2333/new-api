import { useMutation } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { isServerErrorCancelled } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { exportAccounts } from '../api'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import { useAccounts } from '../hooks/use-accounts'
import {
  ACCOUNT_CREDENTIAL_EXPORT_OPTIONS,
  SUB2API_DATA_SOURCE,
  credentialExportOperation,
  downloadCredentialFile,
  exportCredentialFiles,
  getCredentialRequestErrorMessage,
  localizeCredentialFileError,
  type CredentialExportSource,
} from '../lib/credential-files'

export interface AccountsExportDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  accountIds: number[]
  onExported?: () => void
}

export function AccountsExportDialog(props: AccountsExportDialogProps) {
  const { t } = useTranslation()
  const accounts = useAccounts()
  const scope = useAccountRequestScope()
  const selectionKey = [...new Set(props.accountIds)]
    .sort((left, right) => left - right)
    .join(',')
  const currentSelection = useRef({ open: props.open, key: selectionKey })
  currentSelection.current = { open: props.open, key: selectionKey }
  const requestRef = useRef<{
    owner: ReturnType<typeof scope.begin>
    source: CredentialExportSource | typeof SUB2API_DATA_SOURCE
    ids: number[]
    selectionKey: string
  } | null>(null)
  const [source, setSource] = useState<
    CredentialExportSource | typeof SUB2API_DATA_SOURCE
  >(SUB2API_DATA_SOURCE)
  const [confirmOpen, setConfirmOpen] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    setSource(SUB2API_DATA_SOURCE)
    setError('')
    setConfirmOpen(false)
    return () => {
      requestRef.current?.owner.abort()
      requestRef.current = null
    }
  }, [props.open, selectionKey, scope.begin])

  useEffect(() => {
    const identity = useAuthStore.getState().auth
    const unsubscribe = useAuthStore.subscribe((state) => {
      if (
        state.auth.user?.id === identity.user?.id &&
        state.auth.user?.role === identity.user?.role &&
        state.auth.session?.sid === identity.session?.sid
      ) {
        return
      }
      requestRef.current?.owner.abort()
      requestRef.current = null
      setConfirmOpen(false)
      setSource(SUB2API_DATA_SOURCE)
      setError('')
    })
    return unsubscribe
  }, [scope.begin])

  const mutation = useMutation({
    mutationFn: async () => {
      const request = requestRef.current
      if (!request) return
      const owner = request.owner
      const isCurrent = () =>
        owner.isCurrent() &&
        requestRef.current === request &&
        currentSelection.current.open &&
        currentSelection.current.key === request.selectionKey
      try {
        if (!isCurrent()) return
        if (request.ids.length === 0) {
          throw new Error('No account IDs selected.')
        }
        if (
          request.ids.length > 1000 ||
          request.ids.some((id) => !Number.isSafeInteger(id) || id <= 0)
        ) {
          throw new Error('Invalid account data')
        }
        const ids = [...new Set(request.ids)].sort(
          (left, right) => left - right
        )
        if (request.source === SUB2API_DATA_SOURCE) {
          const proof = await accounts.authorizeOperation(
            {
              scope: 'admin.account.manage',
              context: { action: 'export', ids },
            },
            undefined,
            owner.signal
          )
          if (!proof || !isCurrent()) return
          const blob = await exportAccounts(ids, proof, owner.signal)
          if (!isCurrent()) return
          downloadCredentialFile({ blob, filename: 'sub2api-accounts.json' })
        } else {
          const proof = await accounts.authorizeOperation(
            credentialExportOperation(),
            {
              title: t('Export credential files'),
              description: t(
                'One-time verification authorizes this source-specific credential download.'
              ),
            },
            owner.signal
          )
          if (!proof || !isCurrent()) return
          const file = await exportCredentialFiles(
            request.source,
            ids,
            proof,
            owner.signal
          )
          if (!isCurrent()) return
          downloadCredentialFile(file)
        }
        if (!isCurrent()) return
        props.onExported?.()
        props.onOpenChange(false)
      } catch (failure) {
        if (!isCurrent() || isServerErrorCancelled(failure)) return
        const message =
          localizeCredentialFileError(failure, t) ??
          (await getCredentialRequestErrorMessage(failure, t))
        if (isCurrent()) {
          setError(message ?? t('Failed to export account credentials'))
        }
      } finally {
        owner.finish()
        if (requestRef.current === request) requestRef.current = null
      }
    },
    retry: false,
    meta: { errorToast: false },
  })

  const close = () => {
    requestRef.current?.owner.abort()
    requestRef.current = null
    setConfirmOpen(false)
    setError('')
    props.onOpenChange(false)
  }
  const startExport = () => {
    if (requestRef.current || mutation.isPending || !props.open) return
    requestRef.current = {
      owner: scope.begin(),
      source,
      ids: [...props.accountIds],
      selectionKey,
    }
    setConfirmOpen(false)
    setError('')
    mutation.mutate()
  }
  return (
    <>
      <Dialog
        open={props.open && !confirmOpen && !accounts.verificationActive}
        onOpenChange={(open) => {
          if (!open) close()
        }}
        title={t('Export credential files')}
        description={t(
          'Choose the source format for the selected accounts. Credentials are disclosed only in the verified download.'
        )}
        contentClassName='sm:max-w-lg'
        footer={
          <>
            <Button variant='outline' onClick={close}>
              {t('Cancel')}
            </Button>
            <Button
              disabled={
                mutation.isPending ||
                props.accountIds.length === 0 ||
                scope.queryKey[2] !== 100
              }
              onClick={() => {
                setError('')
                setConfirmOpen(true)
              }}
            >
              {mutation.isPending ? t('Loading...') : t('Export credentials')}
            </Button>
          </>
        }
      >
        <div className='space-y-3'>
          <div className='space-y-2'>
            <Label htmlFor='accounts-export-source'>
              {t('Credential export format')}
            </Label>
            <NativeSelect
              id='accounts-export-source'
              aria-label={t('Credential export format')}
              value={source}
              disabled={mutation.isPending}
              onChange={(event) => {
                const option = ACCOUNT_CREDENTIAL_EXPORT_OPTIONS.find(
                  (candidate) => candidate.value === event.currentTarget.value
                )
                if (!option) return
                requestRef.current?.owner.abort()
                requestRef.current = null
                setSource(option.value)
                setError('')
              }}
            >
              {ACCOUNT_CREDENTIAL_EXPORT_OPTIONS.map((option) => (
                <NativeSelectOption key={option.value} value={option.value}>
                  {t(option.label)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
          <p className='text-muted-foreground text-sm'>
            {t('Exporting {{count}} accounts', {
              count: new Set(props.accountIds).size,
            })}
          </p>
          <p className='text-muted-foreground text-sm'>
            {t(
              'A one-time root verification is required before any credential file is downloaded.'
            )}
          </p>
          {error && (
            <p role='alert' className='text-destructive text-sm'>
              {error}
            </p>
          )}
        </div>
      </Dialog>
      <ConfirmDialog
        open={confirmOpen && props.open && !accounts.verificationActive}
        onOpenChange={setConfirmOpen}
        title={t('Export account credentials?')}
        desc={t(
          'The download contains full credentials for the selected accounts.'
        )}
        isLoading={mutation.isPending}
        confirmText={t('Download')}
        handleConfirm={startExport}
      />
    </>
  )
}

export default AccountsExportDialog
