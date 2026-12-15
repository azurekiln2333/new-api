import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Field, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'

import { useAccountOAuth } from '../hooks/use-account-oauth'
import type { AccountOAuthMethod, AccountOAuthProvider } from '../oauth-types'

export function AccountOAuthStep(props: {
  provider: AccountOAuthProvider
  method: AccountOAuthMethod
  name: string
  notes: string
  onCreated: () => void
}) {
  const { t } = useTranslation()
  const inputID = useId()
  const [callback, setCallback] = useState('')
  const authorization = useAccountOAuth(
    {
      provider: props.provider,
      method: props.method,
      name: props.name,
      notes: props.notes,
    },
    props.onCreated
  )
  const flowID = authorization.flow?.flow_id
  useEffect(() => {
    setCallback('')
  }, [flowID])
  let errorMessage = t(
    'Account authorization failed. Start a new authorization.'
  )
  if (authorization.error === 'expired')
    errorMessage = t(
      'Account authorization expired. Start a new authorization.'
    )
  if (authorization.error === 'invalid') errorMessage = t('Invalid parameters')
  if (authorization.error === 'unknown')
    errorMessage = t('Check the authorization status before continuing.')

  return (
    <FieldGroup>
      {authorization.error && (
        <Alert variant='destructive'>
          <AlertDescription>{errorMessage}</AlertDescription>
        </Alert>
      )}
      {!authorization.flow ? (
        <Button
          type='button'
          disabled={authorization.busy}
          onClick={() => {
            void authorization.start()
          }}
        >
          {authorization.busy
            ? t('Starting account authorization...')
            : t('Start account authorization')}
        </Button>
      ) : (
        <>
          {authorization.error === 'unknown' && (
            <Button
              type='button'
              variant='outline'
              disabled={authorization.busy}
              onClick={() => {
                void authorization.checkStatus()
              }}
            >
              {t('Check authorization status')}
            </Button>
          )}
          {authorization.flow.status === 'awaiting_authorization' &&
            authorization.error !== 'unknown' && (
              <>
                <p className='text-muted-foreground text-sm'>
                  {props.provider === 'anthropic'
                    ? t(
                        'Paste the full callback URL or the displayed code#state.'
                      )
                    : t(
                        'Authorize with the provider, then paste the full callback URL here.'
                      )}
                </p>
                <Button
                  type='button'
                  variant='outline'
                  render={
                    <a
                      href={authorization.flow.authorization_url}
                      target='_blank'
                      rel='noopener noreferrer'
                      referrerPolicy='no-referrer'
                    />
                  }
                >
                  {t('Open provider authorization')}
                </Button>
                <Field>
                  <FieldLabel htmlFor={inputID}>
                    {t('Authorization callback URL')}
                  </FieldLabel>
                  <Input
                    id={inputID}
                    type='password'
                    value={callback}
                    maxLength={8192}
                    autoComplete='off'
                    spellCheck={false}
                    onChange={(event) => setCallback(event.target.value)}
                  />
                </Field>
                <Button
                  type='button'
                  disabled={authorization.busy || !callback.trim()}
                  onClick={() => {
                    const callbackURL = callback.trim()
                    setCallback('')
                    if (
                      props.provider === 'anthropic' &&
                      !callbackURL.includes('://') &&
                      callbackURL.includes('#')
                    ) {
                      const separator = callbackURL.indexOf('#')
                      void authorization.complete({
                        code: callbackURL.slice(0, separator),
                        state: callbackURL.slice(separator + 1),
                      })
                    } else {
                      void authorization.complete({ callback_url: callbackURL })
                    }
                  }}
                >
                  {t('Complete account authorization')}
                </Button>
              </>
            )}
          {authorization.flow.status === 'processing' && (
            <p role='status' className='text-muted-foreground text-sm'>
              {t('Account authorization is processing...')}
            </p>
          )}
        </>
      )}
    </FieldGroup>
  )
}
