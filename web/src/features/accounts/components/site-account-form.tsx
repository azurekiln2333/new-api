import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useForm, type UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { handleServerError } from '@/lib/handle-server-error'

import { saveAccount } from '../api'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import {
  siteAccountCredentialLabels,
  siteAccountDefaults,
  siteAccountFields,
  siteAccountMissingCredential,
  siteAccountPayload,
  siteAccountSchema,
  type SiteAccountForm,
  type SiteAccountPlatform,
} from '../lib/site-account'
import type { Account } from '../types'

export type SiteAccountController = {
  t: ReturnType<typeof useTranslation>['t']
  form: UseFormReturn<SiteAccountForm>
  platform: SiteAccountPlatform
  type: string
  step: number
  setStep: (step: number) => void
  pending: boolean
  onNext: () => void
  onChangeConnection: (value: string) => void
  onSubmit: () => void
}

/**
 * Three-step site account form: platform, connection method, details. The
 * accounts drawer and the channel check-in panel share this controller and
 * the field body below.
 */
export function useSiteAccountForm(props: {
  platform: SiteAccountPlatform
  siteUrl?: string
  account?: Account
  onSaved: () => void
}): SiteAccountController {
  const { t } = useTranslation()
  const client = useQueryClient()
  const scope = useAccountRequestScope()
  const [step, setStep] = useState(props.account ? 2 : 0)
  const [seed] = useState(() => props)
  const form = useForm<SiteAccountForm>({
    resolver: zodResolver(siteAccountSchema(t)),
    defaultValues: siteAccountDefaults(
      seed.platform,
      seed.account,
      seed.siteUrl ?? ''
    ),
  })
  const platform = form.watch('platform')
  const type = form.watch('type')

  const mutation = useMutation({
    mutationFn: async () => {
      const values = siteAccountSchema(t).parse(form.getValues())
      const owner = scope.begin()
      try {
        if (!owner.isCurrent()) return null
        const saved = await saveAccount(
          siteAccountPayload(values),
          seed.account?.id,
          owner.signal
        )
        return { saved, owner }
      } catch (error) {
        if (owner.isCurrent()) handleServerError(error)
        return null
      } finally {
        owner.finish()
      }
    },
    onSuccess: (result) => {
      if (!result?.owner.isCurrent()) return
      void client.invalidateQueries({ queryKey: scope.queryKey })
      void client.invalidateQueries({
        queryKey: ['channel-checkin', 'accounts'],
      })
      seed.onSaved()
    },
    retry: false,
    meta: { errorToast: false },
  })

  function changeConnection(value: string): void {
    form.setValue('type', value as SiteAccountForm['type'], {
      shouldDirty: true,
    })
    form.setValue('password', '')
    form.setValue('access_token', '')
    form.setValue('refresh_token', '')
    form.clearErrors()
  }

  async function nextStep(): Promise<void> {
    if (step === 0) {
      if (await form.trigger('platform')) setStep(1)
      return
    }
    const values = form.getValues()
    const missing = siteAccountMissingCredential(
      values.platform,
      values.type,
      values
    )
    if (missing) {
      form.setError(missing as keyof SiteAccountForm, {
        message: t('Account credentials are required'),
      })
      return
    }
    if (await form.trigger()) setStep(2)
  }

  return {
    t,
    form,
    platform,
    type,
    step,
    setStep,
    pending: mutation.isPending,
    onChangeConnection: changeConnection,
    onNext: () => {
      void nextStep()
    },
    onSubmit: () => {
      void form.handleSubmit(() => mutation.mutate())()
    },
  }
}

/** Fields of the three-step site account form. */
export function SiteAccountFormFields(props: {
  controller: SiteAccountController
  editing: boolean
  masked: Record<string, string>
  pending: boolean
}) {
  const controller = props.controller
  const { t, form } = controller
  const methods = [
    { value: 'password', label: t('Password') },
    { value: 'token', label: t('Access token') },
  ]
  const labels = siteAccountCredentialLabels(t)
  return (
    <Form {...form}>
      <form
        id='site-account-form'
        className='space-y-4'
        onSubmit={(event) => {
          event.preventDefault()
          if (!props.editing && controller.step < 2) {
            controller.onNext()
            return
          }
          controller.onSubmit()
        }}
      >
        <fieldset disabled={props.pending} className='contents'>
          {(props.editing || controller.step === 0) && (
            <FormField
              control={form.control}
              name='platform'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Platform')}</FormLabel>
                  <Select
                    items={[
                      { value: 'sub2api', label: t('Sub2API site') },
                      { value: 'newapi', label: t('New API site') },
                    ]}
                    value={field.value}
                    onValueChange={(value) => {
                      if (value && value !== field.value) {
                        field.onChange(value)
                        form.clearErrors()
                      }
                    }}
                    disabled={props.editing}
                  >
                    <FormControl>
                      <SelectTrigger
                        className='w-full'
                        aria-label={t('Platform')}
                      >
                        <SelectValue />
                      </SelectTrigger>
                    </FormControl>
                    <SelectContent alignItemWithTrigger={false}>
                      <SelectItem value='sub2api'>
                        {t('Sub2API site')}
                      </SelectItem>
                      <SelectItem value='newapi'>
                        {t('New API site')}
                      </SelectItem>
                    </SelectContent>
                  </Select>
                  <FormMessage />
                </FormItem>
              )}
            />
          )}
          {(props.editing || controller.step >= 1) && (
            <FormItem>
              <FormLabel>{t('Connection method')}</FormLabel>
              <Select
                items={methods}
                value={controller.type}
                onValueChange={(value) => {
                  if (value && value !== controller.type) {
                    controller.onChangeConnection(value)
                  }
                }}
                disabled={props.editing}
              >
                <FormControl>
                  <SelectTrigger
                    className='w-full'
                    aria-label={t('Connection method')}
                  >
                    <SelectValue />
                  </SelectTrigger>
                </FormControl>
                <SelectContent alignItemWithTrigger={false}>
                  {methods.map((method) => (
                    <SelectItem key={method.value} value={method.value}>
                      {method.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </FormItem>
          )}
          {(props.editing || controller.step >= 1) &&
            siteAccountFields(controller.platform, controller.type).map(
              (name) => (
                <SiteAccountField
                  key={name}
                  name={name}
                  label={labels[name]}
                  masked={Boolean(props.masked[name])}
                  form={form}
                  t={t}
                />
              )
            )}
          {(props.editing || controller.step === 2) && (
            <>
              <FormField
                control={form.control}
                name='name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Name')}</FormLabel>
                    <FormControl>
                      <Input {...field} maxLength={100} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='notes'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Notes')}</FormLabel>
                    <FormControl>
                      <Textarea {...field} rows={2} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </>
          )}
        </fieldset>
      </form>
    </Form>
  )
}

function SiteAccountField(props: {
  name: string
  label: string
  masked: boolean
  form: UseFormReturn<SiteAccountForm>
  t: ReturnType<typeof useTranslation>['t']
}) {
  const name = props.name as keyof SiteAccountForm
  const secret =
    props.name === 'password' ||
    props.name === 'access_token' ||
    props.name === 'refresh_token' ||
    props.name === 'totp'
  let placeholder = ''
  if (props.name === 'site_url') placeholder = 'https://example.com'
  else if (props.masked) placeholder = props.t('Configured')
  return (
    <FormField
      control={props.form.control}
      name={name}
      render={({ field }) => (
        <FormItem>
          <FormLabel>{props.label}</FormLabel>
          <FormControl>
            <Input
              {...field}
              type={secret ? 'password' : 'text'}
              autoComplete={secret ? 'new-password' : 'off'}
              placeholder={placeholder}
            />
          </FormControl>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}

/** Footer controls for the three-step form: Cancel, Previous, Next / Save. */
export function SiteAccountFormFooter(props: {
  controller: SiteAccountController
  editing: boolean
  pending: boolean
  onClose: () => void
}) {
  const controller = props.controller
  const { t } = controller
  return (
    <>
      <Button
        type='button'
        variant='outline'
        disabled={props.pending}
        onClick={props.onClose}
      >
        {t('Cancel')}
      </Button>
      {!props.editing && controller.step > 0 && (
        <Button
          type='button'
          variant='outline'
          disabled={props.pending}
          onClick={() => controller.setStep(controller.step - 1)}
        >
          {t('Previous step')}
        </Button>
      )}
      {!props.editing && controller.step < 2 ? (
        <Button type='button' disabled={props.pending} onClick={controller.onNext}>
          {t('Next step')}
        </Button>
      ) : (
        <Button type='submit' form='site-account-form' disabled={props.pending}>
          {props.pending ? t('Saving...') : t('Save changes')}
        </Button>
      )}
    </>
  )
}

/** Complete standalone site account form, used outside the accounts drawer. */
export function SiteAccountFormBody(props: {
  platform: SiteAccountPlatform
  siteUrl?: string
  account?: Account
  onClose: () => void
}) {
  const controller = useSiteAccountForm({
    platform: props.platform,
    siteUrl: props.siteUrl,
    account: props.account,
    onSaved: props.onClose,
  })
  return (
    <>
      <SiteAccountFormFields
        controller={controller}
        editing={Boolean(props.account)}
        masked={props.account?.credentials_masked ?? {}}
        pending={controller.pending}
      />
      <div className='flex flex-wrap gap-2'>
        <SiteAccountFormFooter
          controller={controller}
          editing={Boolean(props.account)}
          pending={controller.pending}
          onClose={props.onClose}
        />
      </div>
    </>
  )
}
