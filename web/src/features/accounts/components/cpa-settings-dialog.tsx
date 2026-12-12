import { zodResolver } from '@hookform/resolvers/zod'
import { useEffect, useId, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Dialog } from '@/components/dialog'
import { PasswordInput } from '@/components/password-input'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { AuthOperationError } from '@/lib/secure-verification'

import type { CpaSettings, CpaSettingsInput } from '../cpa-types'
import { useAccounts } from '../hooks/use-accounts'
import { useCpaRequestScope } from '../hooks/use-cpa-source'

export type CpaActionOwner = ReturnType<
  ReturnType<typeof useCpaRequestScope>['begin']
>

const cpaSettingsSchema = z
  .object({
    base_url: z
      .string()
      .max(2048)
      .refine((value) => {
        if (value.trim() === '') return true
        try {
          const url = new URL(value.trim())
          const local = ['localhost', '127.0.0.1', '[::1]'].includes(
            url.hostname
          )
          const unsafeCharacter = [...value].some(
            (character) =>
              character === '\\' ||
              character.charCodeAt(0) < 32 ||
              character.charCodeAt(0) === 127
          )
          return (
            (url.protocol === 'https:' ||
              (local && url.protocol === 'http:')) &&
            !url.username &&
            !url.password &&
            !url.search &&
            !url.hash &&
            !unsafeCharacter
          )
        } catch {
          return false
        }
      }, 'CPA base URL must use HTTPS, except on localhost.'),
    management_key: z
      .string()
      .max(4096)
      .refine(
        (value) => /^[\x21-\x7e]*$/.test(value),
        'The management key must contain printable ASCII characters without spaces.'
      ),
    clear_key: z.boolean(),
  })
  .refine((value) => !value.clear_key || !value.management_key, {
    message: 'Enter a management key or clear the saved key, not both.',
    path: ['management_key'],
  })

type CpaSettingsForm = z.infer<typeof cpaSettingsSchema>

export interface CpaSettingsDialogProps {
  settings: CpaSettings
  saving: boolean
  testing: boolean
  onClose: () => void
  onSave: (
    input: CpaSettingsInput,
    proof: string,
    owner: CpaActionOwner
  ) => Promise<void>
  onTestConnection: (proof: string, owner: CpaActionOwner) => Promise<void>
}

export function CpaSettingsDialog(props: CpaSettingsDialogProps) {
  const { t } = useTranslation()
  const accounts = useAccounts()
  const cancelVerification = accounts.cancelVerification
  const scope = useCpaRequestScope(props.settings.revision)
  const formID = useId()
  const form = useForm<CpaSettingsForm>({
    resolver: zodResolver(cpaSettingsSchema),
    defaultValues: {
      base_url: props.settings.base_url,
      management_key: '',
      clear_key: false,
    },
  })
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const request = useRef<CpaActionOwner | null>(null)
  const actionPending = useRef(false)
  const clearKey = form.watch('clear_key')
  const disabled = pending || props.saving || props.testing

  useEffect(
    () => () => {
      request.current?.abort()
      cancelVerification()
    },
    [cancelVerification]
  )

  const save = async (values: CpaSettingsForm) => {
    if (actionPending.current) return
    actionPending.current = true
    const owner = scope.begin()
    request.current = owner
    setPending(true)
    setError('')
    const input: CpaSettingsInput = {
      base_url: values.base_url,
      revision: props.settings.revision,
      ...(values.management_key
        ? { management_key: values.management_key }
        : {}),
      ...(values.clear_key ? { clear_key: true } : {}),
    }
    let keyAction: 'keep' | 'replace' | 'clear' = 'keep'
    if (values.management_key) keyAction = 'replace'
    if (values.clear_key) keyAction = 'clear'
    try {
      const proof = await accounts.authorizeOperation(
        {
          scope: 'cpa.settings.update',
          context: {
            base_url: values.base_url,
            revision: props.settings.revision,
            key_action: keyAction,
          },
        },
        undefined,
        owner.signal
      )
      if (proof && owner.isCurrent()) {
        const draft = { ...input }
        form.setValue('management_key', '')
        await props.onSave(draft, proof, owner)
      }
    } catch (failure) {
      if (owner.isCurrent()) setError(AuthOperationError.from(failure).message)
    } finally {
      actionPending.current = false
      if (owner.isCurrent()) setPending(false)
      owner.finish()
    }
  }

  const testConnection = async () => {
    if (actionPending.current || !props.settings.key_configured) return
    actionPending.current = true
    const owner = scope.begin()
    request.current = owner
    setPending(true)
    setError('')
    try {
      const proof = await accounts.authorizeOperation(
        {
          scope: 'cpa.connection.test',
          context: { revision: props.settings.revision },
        },
        undefined,
        owner.signal
      )
      if (proof && owner.isCurrent()) await props.onTestConnection(proof, owner)
    } catch (failure) {
      if (owner.isCurrent()) setError(AuthOperationError.from(failure).message)
    } finally {
      actionPending.current = false
      if (owner.isCurrent()) setPending(false)
      owner.finish()
    }
  }

  const close = () => {
    request.current?.abort()
    accounts.cancelVerification()
    form.reset({
      base_url: props.settings.base_url,
      management_key: '',
      clear_key: false,
    })
    props.onClose()
  }

  return (
    <Dialog
      open
      modal={!accounts.verificationActive}
      onOpenChange={(open) => {
        if (!open && !accounts.verificationActive) close()
      }}
      title={t('CPA settings')}
      description={t(
        'The management key is encrypted and never returned to this browser.'
      )}
      contentClassName='sm:max-w-xl'
      footer={
        <>
          <Button type='button' variant='outline' onClick={close}>
            {t('Cancel')}
          </Button>
          <Button
            type='button'
            variant='outline'
            disabled={
              disabled ||
              !props.settings.key_configured ||
              !props.settings.revision
            }
            onClick={() => void testConnection()}
          >
            {props.testing ? t('Loading...') : t('Test CPA connection')}
          </Button>
          <Button type='submit' form={formID} disabled={disabled}>
            {props.saving ? t('Loading...') : t('Save changes')}
          </Button>
        </>
      }
    >
      <Form {...form}>
        <form
          id={formID}
          className='grid gap-4'
          autoComplete='off'
          onSubmit={form.handleSubmit(save)}
        >
          <FormField
            control={form.control}
            name='base_url'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Base URL')}</FormLabel>
                <FormControl>
                  <Input {...field} disabled={disabled} />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={form.control}
            name='management_key'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Management key')}</FormLabel>
                <FormControl>
                  <PasswordInput
                    {...field}
                    disabled={disabled || clearKey}
                    placeholder={
                      props.settings.key_configured ? t('Configured') : ''
                    }
                    autoComplete='new-password'
                  />
                </FormControl>
                <FormDescription>
                  {t('Leave blank to keep the saved key.')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={form.control}
            name='clear_key'
            render={({ field }) => (
              <FormItem className='flex flex-row items-center gap-2'>
                <FormControl>
                  <Checkbox
                    checked={field.value}
                    disabled={disabled}
                    onCheckedChange={(checked) => {
                      field.onChange(Boolean(checked))
                      if (checked) form.setValue('management_key', '')
                    }}
                  />
                </FormControl>
                <FormLabel>{t('Clear saved management key')}</FormLabel>
              </FormItem>
            )}
          />
          {error && (
            <p role='alert' className='text-destructive text-sm'>
              {t(error)}
            </p>
          )}
        </form>
      </Form>
    </Dialog>
  )
}
