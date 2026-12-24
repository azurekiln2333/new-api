import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { isServerErrorCancelled } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { importAccounts } from '../api'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import {
  ACCOUNT_CREDENTIAL_SOURCE_OPTIONS,
  SUB2API_DATA_SOURCE,
  describeCredentialSource,
  getCredentialFileAccept,
  getCredentialFileSelectionError,
  getCredentialImportItemMessage,
  getCredentialRequestErrorMessage,
  importCredentialFiles,
  localizeCredentialFileError,
  type CredentialImportResult,
  type CredentialSourceOption,
} from '../lib/credential-files'
import type { AccountImportResult } from '../types'

export function AccountsImportResult(props: { result: AccountImportResult }) {
  const { t } = useTranslation()
  const errors = useMemo(() => {
    const occurrences = new Map<string, number>()
    return props.result.errors?.map((error) => {
      const signature = JSON.stringify([error.kind, error.name, error.message])
      const occurrence = occurrences.get(signature) ?? 0
      occurrences.set(signature, occurrence + 1)
      return { ...error, key: JSON.stringify([signature, occurrence]) }
    })
  }, [props.result.errors])
  return (
    <div role='status' className='space-y-3 break-words'>
      <p>
        {t('Imported {{created}} accounts; {{failed}} failed', {
          created: props.result.account_created,
          failed: props.result.account_failed,
        })}
      </p>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Preserved {{created}} proxies; {{reused}} reused; {{failed}} failed',
          {
            created: props.result.proxy_created,
            reused: props.result.proxy_reused,
            failed: props.result.proxy_failed,
          }
        )}
      </p>
      {errors?.length ? (
        <ul className='text-destructive list-inside list-disc text-sm'>
          {errors.map((error) => (
            <li key={error.key}>
              {getCredentialImportItemMessage(
                error.message,
                t,
                'Invalid account data'
              )}
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  )
}

export function AccountsImportCredentialResult(props: {
  result: CredentialImportResult
}) {
  const { t } = useTranslation()
  const errorRows = useMemo(() => {
    const occurrences = new Map<string, number>()
    return (props.result.errors ?? []).map((error, position) => {
      const message = getCredentialImportItemMessage(
        error.message,
        t,
        'Invalid credential file'
      )
      const signature = JSON.stringify([
        error.index,
        error.kind,
        error.account,
        message,
      ])
      const occurrence = occurrences.get(signature) ?? 0
      occurrences.set(signature, occurrence + 1)
      return {
        key: `${signature}-${occurrence}`,
        account: error.account,
        message,
        order: typeof error.index === 'number' ? error.index + 1 : position + 1,
      }
    })
  }, [props.result.errors, t])
  return (
    <div role='status' className='space-y-3 break-words'>
      <p>
        {t('Imported {{created}} credentials; {{failed}} failed', {
          created: props.result.created,
          failed: props.result.failed,
        })}
      </p>
      {props.result.updated ? (
        <p className='text-muted-foreground text-sm'>
          {t('Updated {{updated}} existing', {
            updated: props.result.updated,
          })}
        </p>
      ) : null}
      {typeof props.result.bound === 'number' && props.result.bound > 0 ? (
        <p className='text-muted-foreground text-sm'>
          {t('Auto-bound {{bound}} channels', { bound: props.result.bound })}
        </p>
      ) : null}
      {typeof props.result.ambiguous === 'number' &&
      props.result.ambiguous > 0 ? (
        <p className='text-muted-foreground text-sm'>
          {t('{{ambiguous}} channels need manual selection', {
            ambiguous: props.result.ambiguous,
          })}
        </p>
      ) : null}
      {props.result.items.some((item) => !item.success) ? (
        <ul className='text-destructive list-inside list-disc text-sm'>
          {props.result.items
            .filter((item) => !item.success)
            .map((item) => (
              <li key={item.index}>
                {t('Credential {{index}}: {{message}}', {
                  index: item.index + 1,
                  message: getCredentialImportItemMessage(item.message, t),
                })}
              </li>
            ))}
        </ul>
      ) : null}
      {errorRows.length ? (
        <ul className='text-destructive list-inside list-disc text-sm'>
          {errorRows.map((error) => (
            <li key={error.key} className='wrap-anywhere'>
              {error.account
                ? t('Account {{index}} ({{account}}): {{message}}', {
                    index: error.order,
                    account: error.account,
                    message: error.message,
                  })
                : t('Account {{index}}: {{message}}', {
                    index: error.order,
                    message: error.message,
                  })}
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  )
}

export function AccountsImportDialog(props: { onClose: () => void }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const scope = useAccountRequestScope()
  const inputRef = useRef<HTMLInputElement>(null)
  const requestRef = useRef<{
    owner: ReturnType<typeof scope.begin>
    source: CredentialSourceOption['value']
    files: File[]
  } | null>(null)
  const [source, setSource] =
    useState<CredentialSourceOption['value']>(SUB2API_DATA_SOURCE)
  const [files, setFiles] = useState<File[]>([])
  const [error, setError] = useState('')
  const [legacyResult, setLegacyResult] = useState<AccountImportResult | null>(
    null
  )
  const [credentialResult, setCredentialResult] =
    useState<CredentialImportResult | null>(null)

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
      if (inputRef.current) inputRef.current.value = ''
      setFiles([])
      setError('')
      setLegacyResult(null)
      setCredentialResult(null)
    })
    return () => {
      unsubscribe()
      requestRef.current?.owner.abort()
      requestRef.current = null
    }
  }, [scope.begin])

  const mutation = useMutation({
    mutationFn: async () => {
      const request = requestRef.current
      if (!request) return
      const owner = request.owner
      try {
        if (!owner.isCurrent()) return
        if (request.source === SUB2API_DATA_SOURCE) {
          const file = request.files[0]
          if (
            request.files.length !== 1 ||
            !file ||
            file.size === 0 ||
            file.size > 16 * 1024 * 1024
          ) {
            throw new Error('Select a sub2api JSON file up to 16 MB')
          }
          const payload = await file.text()
          if (!owner.isCurrent()) return
          try {
            JSON.parse(payload)
          } catch {
            throw new Error('Invalid sub2api account file')
          }
          const result = await importAccounts(payload, owner.signal)
          if (!owner.isCurrent()) return
          setLegacyResult(result)
        } else {
          const validation = getCredentialFileSelectionError(
            request.source,
            request.files
          )
          if (validation) throw new Error(validation)
          const result = await importCredentialFiles(
            request.source,
            request.files,
            owner.signal
          )
          if (!owner.isCurrent()) return
          setCredentialResult(result)
        }
        if (inputRef.current) inputRef.current.value = ''
        setFiles([])
        void client.invalidateQueries({ queryKey: scope.queryKey })
      } catch (failure) {
        if (!owner.isCurrent() || isServerErrorCancelled(failure)) return
        const message =
          localizeCredentialFileError(failure, t) ??
          (await getCredentialRequestErrorMessage(failure, t))
        if (owner.isCurrent()) {
          setError(message ?? t('Failed to import account credentials'))
        }
      } finally {
        owner.finish()
        if (requestRef.current === request) requestRef.current = null
      }
    },
    retry: false,
    meta: { errorToast: false },
  })
  const isLegacy = source === SUB2API_DATA_SOURCE
  const isCheckin = source === 'gateway-checkin'
  const resultVisible = legacyResult !== null || credentialResult !== null
  const importLabel = isLegacy ? t('Import') : t('Import credential files')
  const selectedOption = ACCOUNT_CREDENTIAL_SOURCE_OPTIONS.find(
    (option) => option.value === source
  )
  let selectionError: string | null = null
  let importHint: string = t(
    'Credentials stay on this page until you submit. Import is additive and does not replace existing accounts.'
  )
  if (isLegacy) {
    importHint = t(
      'Accounts and proxy backup fields are preserved. Proxy connections are configured separately.'
    )
  } else if (source === 'gateway-checkin') {
    importHint = t(
      'Import the check-in tool export. Accounts are validated and written in one pass.'
    )
  }
  if (isLegacy) {
    if (files.length > 1) {
      selectionError = 'Select a single file for this source.'
    } else if (
      files[0] &&
      (files[0].size === 0 || files[0].size > 16 * 1024 * 1024)
    ) {
      selectionError = 'Select a sub2api JSON file up to 16 MB'
    }
  } else if (files.length) {
    selectionError = getCredentialFileSelectionError(source, files)
  }

  const close = () => {
    requestRef.current?.owner.abort()
    requestRef.current = null
    if (inputRef.current) inputRef.current.value = ''
    setFiles([])
    setError('')
    setLegacyResult(null)
    setCredentialResult(null)
    props.onClose()
  }
  const startImport = () => {
    // Reserve the attempt synchronously: React Query pending state updates on
    // the next render and cannot guard two clicks in the same event batch.
    if (
      requestRef.current ||
      mutation.isPending ||
      files.length === 0 ||
      selectionError ||
      selectedOption?.unavailable ||
      scope.queryKey[2] !== 100
    ) {
      return
    }
    requestRef.current = { owner: scope.begin(), source, files: [...files] }
    setError('')
    mutation.mutate()
  }
  return (
    <Dialog
      open
      title={t('Import accounts')}
      onOpenChange={(open) => {
        if (!open) close()
      }}
      footer={
        <>
          <Button variant='outline' onClick={close}>
            {t('Close')}
          </Button>
          {!resultVisible && (
            <Button
              disabled={
                mutation.isPending ||
                files.length === 0 ||
                selectionError !== null ||
                selectedOption?.unavailable ||
                scope.queryKey[2] !== 100
              }
              onClick={startImport}
            >
              {mutation.isPending ? t('Loading...') : importLabel}
            </Button>
          )}
        </>
      }
    >
      {legacyResult && <AccountsImportResult result={legacyResult} />}
      {credentialResult && (
        <AccountsImportCredentialResult result={credentialResult} />
      )}
      {!resultVisible && (
        <div className='space-y-4'>
          <div className='space-y-2'>
            <Label htmlFor='accounts-import-source'>{t('Import source')}</Label>
            <NativeSelect
              id='accounts-import-source'
              aria-label={t('Import source')}
              value={source}
              disabled={mutation.isPending}
              onChange={(event) => {
                const option = ACCOUNT_CREDENTIAL_SOURCE_OPTIONS.find(
                  (candidate) => candidate.value === event.currentTarget.value
                )
                if (!option || option.unavailable) return
                requestRef.current?.owner.abort()
                requestRef.current = null
                setSource(option.value)
                if (inputRef.current) inputRef.current.value = ''
                setFiles([])
                setError('')
              }}
            >
              {ACCOUNT_CREDENTIAL_SOURCE_OPTIONS.map((option) => (
                <NativeSelectOption
                  key={option.value}
                  value={option.value}
                  disabled={option.unavailable}
                >
                  {t(option.label)}
                  {option.unavailable ? ` (${t('Not supported yet')})` : ''}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            <p className='text-muted-foreground text-sm'>
              {describeCredentialSource(source, t)}
            </p>
          </div>
          <div className='space-y-2'>
            <Label htmlFor='accounts-import-files'>
              {t(isLegacy ? 'sub2api JSON file' : 'Credential files')}
            </Label>
            <Input
              key={source}
              ref={inputRef}
              id='accounts-import-files'
              aria-label={t(
                isLegacy ? 'sub2api JSON file' : 'Credential files'
              )}
              aria-invalid={Boolean(selectionError)}
              type='file'
              multiple={
                isCheckin
                  ? false
                  : Boolean(selectedOption && selectedOption.maxFiles > 1)
              }
              accept={
                source === SUB2API_DATA_SOURCE
                  ? '.json,application/json'
                  : getCredentialFileAccept(source)
              }
              disabled={mutation.isPending || selectedOption?.unavailable}
              onChange={(event) => {
                setFiles([...(event.target.files ?? [])])
                setError('')
              }}
            />
            <p className='text-muted-foreground text-sm'>{importHint}</p>
            {files.length > 0 ? (
              <p className='text-muted-foreground text-sm'>
                {t('{{count}} files selected', { count: files.length })}
              </p>
            ) : null}
            {selectedOption?.accept?.includes('.zip') &&
              !selectedOption.unavailable && (
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'The server enforces archive entry, expanded size, path, and compression limits before importing any archive member.'
                  )}
                </p>
              )}
            {(selectionError || error) && (
              <p role='alert' className='text-destructive'>
                {selectionError ? t(selectionError) : error}
              </p>
            )}
          </div>
        </div>
      )}
    </Dialog>
  )
}
