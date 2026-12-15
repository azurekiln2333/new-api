import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ChevronDown } from 'lucide-react'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  SideDrawerSection,
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Combobox } from '@/components/ui/combobox'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { handleServerError } from '@/lib/handle-server-error'

import { saveAccount } from '../api'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import { useAccounts } from '../hooks/use-accounts'
import {
  accountFormDefaults,
  accountFormMissingRequiredCredential,
  accountFormPayload,
  accountFormSchema,
  type AccountForm,
} from '../lib/account-form'
import type { Account } from '../types'
import { AccountOAuthStep } from './account-oauth-step'

export function AccountsMutateDrawer(props: {
  account?: Account
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const { authorize, verificationActive } = useAccounts()
  const scope = useAccountRequestScope()
  const [step, setStep] = useState(props.account ? 2 : 0)
  const [advanced, setAdvanced] = useState(false)
  const [onlineMethod, setOnlineMethod] = useState<
    'pkce' | 'setup-token' | null
  >(null)
  const form = useForm<AccountForm>({
    resolver: zodResolver(accountFormSchema(t)),
    defaultValues: accountFormDefaults(props.account),
  })
  const { dirtyFields } = form.formState
  const platform = form.watch('platform')
  const type = form.watch('type')
  const name = form.watch('name')
  const notes = form.watch('notes')
  let fields = ['access_token', 'refresh_token', 'expires_at']
  if (platform === 'openai') {
    fields = [
      'access_token',
      'refresh_token',
      'id_token',
      'account_id',
      'expires_at',
    ]
  }
  if (type === 'setup-token') fields = ['token']
  if (type === 'apikey' || type === 'upstream') fields = ['api_key']
  const labels: Record<string, string> = {
    access_token: t('Access token'),
    refresh_token: t('Refresh token'),
    id_token: t('ID token'),
    account_id: t('Account ID'),
    expires_at: t('Token expiration'),
    token: t('Setup token'),
    api_key: t('API Key'),
  }
  const numericLabels = {
    concurrency: t('Concurrency'),
    priority: t('Priority'),
    rate_multiplier: t('Rate multiplier'),
  }
  const steps = [t('Platform'), t('Connection method'), t('Account details')]
  const methods = [
    { value: 'oauth', label: t('OAuth credentials') },
    ...(platform === 'anthropic'
      ? [{ value: 'setup-token', label: t('Setup token') }]
      : []),
    { value: 'apikey', label: t('API Key') },
    { value: 'upstream', label: t('Upstream') },
    ...(!props.account
      ? [
          { value: 'online-pkce', label: t('Online OAuth authorization') },
          ...(platform === 'anthropic'
            ? [
                {
                  value: 'online-setup-token',
                  label: t('Online setup-token authorization'),
                },
              ]
            : []),
        ]
      : []),
  ]

  const mutation = useMutation({
    mutationFn: async () => {
      const values = accountFormSchema(t).parse(form.getValues())
      const input = accountFormPayload(values, Boolean(dirtyFields.extra_json))
      const missingCredential = accountFormMissingRequiredCredential(values)
      if (!props.account && missingCredential) {
        setStep(1)
        form.setError(`credentials.${missingCredential}`, {
          message: t('Account credentials are required'),
        })
        return null
      }
      if (props.account) {
        for (const key of [
          'name',
          'notes',
          'platform',
          'type',
          'concurrency',
          'priority',
          'rate_multiplier',
          'status',
          'expires_at',
          'auto_pause_on_expired',
          'schedulable',
        ] as const) {
          if (!dirtyFields[key]) delete input[key]
        }
        if (Object.keys(input.credentials ?? {}).length === 0) {
          delete input.credentials
        }
        if (!input.clear_credentials?.length) delete input.clear_credentials
      }
      const owner = scope.begin()
      try {
        const proof = await authorize(
          props.account ? 'update' : 'create',
          props.account ? [props.account.id] : []
        )
        if (!proof || !owner.isCurrent()) return null
        const saved = await saveAccount(
          input,
          proof,
          props.account?.id,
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
      form.reset(accountFormDefaults())
      void client.invalidateQueries({ queryKey: scope.queryKey })
      props.onClose()
    },
    retry: false,
    meta: { errorToast: false },
  })

  function changeConnection(value: string): void {
    // Returning to a different platform/method starts a fresh credential draft.
    // Hidden tokens and clear-field intents must never travel with that choice.
    let selectedOnline: 'pkce' | 'setup-token' | null = null
    if (value === 'online-pkce') selectedOnline = 'pkce'
    if (value === 'online-setup-token') selectedOnline = 'setup-token'
    setOnlineMethod(selectedOnline)
    let accountType = value as AccountForm['type']
    if (selectedOnline) {
      accountType = selectedOnline === 'setup-token' ? 'setup-token' : 'oauth'
    }
    form.setValue('type', accountType, { shouldDirty: true })
    form.setValue('credentials', accountFormDefaults().credentials)
    form.setValue('clear_credentials', [])
    form.clearErrors('credentials')
  }

  async function nextStep(): Promise<void> {
    if (step === 0) {
      if (await form.trigger('platform')) setStep(1)
      return
    }
    if (onlineMethod) {
      setStep(2)
      return
    }
    const missingCredential = accountFormMissingRequiredCredential(
      form.getValues()
    )
    if (missingCredential) {
      form.setError(`credentials.${missingCredential}`, {
        message: t('Account credentials are required'),
      })
      return
    }
    if (await form.trigger('type')) setStep(2)
  }

  function close(): void {
    if (mutation.isPending) return
    form.reset(accountFormDefaults())
    setOnlineMethod(null)
    props.onClose()
  }

  return (
    <Sheet
      open
      modal={!verificationActive}
      onOpenChange={(open) => {
        if (!open) close()
      }}
    >
      <SheetContent className={sideDrawerContentClassName('sm:max-w-[600px]')}>
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle>
            {props.account ? t('Edit account') : t('Create account')}
          </SheetTitle>
          <SheetDescription>
            {t(
              'Credentials are write-only. Leave a field empty to keep its saved value.'
            )}
          </SheetDescription>
          {!props.account && (
            <ol
              aria-label={t('Account setup steps')}
              className='mt-3 grid grid-cols-3 gap-2 text-xs'
            >
              {steps.map((label, index) => (
                <li
                  key={label}
                  aria-current={step === index ? 'step' : undefined}
                  className={
                    step === index
                      ? 'text-primary font-semibold'
                      : 'text-muted-foreground'
                  }
                >
                  {index + 1}. {label}
                </li>
              ))}
            </ol>
          )}
        </SheetHeader>
        <Form {...form}>
          <form
            id='account-form'
            className={sideDrawerFormClassName()}
            onSubmit={(event) => {
              if (onlineMethod) {
                event.preventDefault()
                if (step < 2) void nextStep()
                return
              }
              if (!props.account && step < 2) {
                event.preventDefault()
                void nextStep()
                return
              }
              void form.handleSubmit(
                () => mutation.mutate(),
                (errors) => {
                  if (
                    errors.extra_json ||
                    errors.concurrency ||
                    errors.priority ||
                    errors.rate_multiplier
                  ) {
                    setAdvanced(true)
                  }
                }
              )(event)
            }}
          >
            <fieldset disabled={mutation.isPending} className='contents'>
              {(props.account || step === 0) && (
                <SideDrawerSection>
                  <FormField
                    control={form.control}
                    name='platform'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Platform')}</FormLabel>
                        <FormControl>
                          <Combobox
                            aria-label={t('Platform')}
                            options={[
                              { value: 'anthropic', label: 'Claude' },
                              { value: 'openai', label: 'Codex' },
                              ...(props.account &&
                              !['anthropic', 'openai'].includes(
                                props.account.platform
                              )
                                ? [
                                    {
                                      value: props.account.platform,
                                      label: props.account.platform,
                                    },
                                  ]
                                : []),
                            ]}
                            value={field.value}
                            onValueChange={(value) => {
                              if (value && value !== field.value) {
                                field.onChange(value)
                                changeConnection('oauth')
                              }
                            }}
                            disabled={!!props.account}
                          />
                        </FormControl>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                </SideDrawerSection>
              )}
              {(props.account || step === 1) && (
                <SideDrawerSection>
                  <FormField
                    control={form.control}
                    name='type'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Connection method')}</FormLabel>
                        <FormControl>
                          <Combobox
                            aria-label={t('Connection method')}
                            options={methods}
                            value={
                              onlineMethod
                                ? `online-${onlineMethod}`
                                : field.value
                            }
                            onValueChange={(value: string | null) => {
                              if (
                                value &&
                                value !==
                                  (onlineMethod
                                    ? `online-${onlineMethod}`
                                    : field.value)
                              ) {
                                changeConnection(value)
                              }
                            }}
                            disabled={!!props.account}
                          />
                        </FormControl>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  {!onlineMethod &&
                    fields.map((name) => (
                      <div key={name} className='space-y-2'>
                        <FormField
                          control={form.control}
                          name={`credentials.${name}`}
                          render={({ field }) => (
                            <FormItem>
                              <FormLabel>{labels[name]}</FormLabel>
                              <FormControl>
                                <Input
                                  {...field}
                                  type='password'
                                  autoComplete='new-password'
                                  placeholder={
                                    props.account?.credentials_masked[name]
                                      ? t('Configured')
                                      : ''
                                  }
                                />
                              </FormControl>
                              <FormMessage />
                            </FormItem>
                          )}
                        />
                        {props.account?.credentials_masked[name] && (
                          <label className='flex items-center gap-2 text-xs'>
                            <Checkbox
                              checked={form
                                .watch('clear_credentials')
                                .includes(name)}
                              onCheckedChange={(checked) =>
                                form.setValue(
                                  'clear_credentials',
                                  checked
                                    ? [
                                        ...form.getValues('clear_credentials'),
                                        name,
                                      ]
                                    : form
                                        .getValues('clear_credentials')
                                        .filter((key) => key !== name)
                                )
                              }
                            />
                            {t('Clear saved {{field}}', {
                              field: labels[name],
                            })}
                          </label>
                        )}
                      </div>
                    ))}
                </SideDrawerSection>
              )}
              {(props.account || step === 2) && (
                <>
                  <SideDrawerSection>
                    <FormField
                      control={form.control}
                      name='name'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>{t('Name')}</FormLabel>
                          <FormControl>
                            <Input
                              {...field}
                              maxLength={onlineMethod ? 200 : 100}
                            />
                          </FormControl>
                          <FormMessage />
                        </FormItem>
                      )}
                    />
                    <FormItem>
                      <Label htmlFor='account-proxy'>{t('Proxy')}</Label>
                      <Combobox
                        id='account-proxy'
                        aria-label={t('Proxy')}
                        disabled
                        value={
                          props.account?.proxy_id
                            ? String(props.account.proxy_id)
                            : 'none'
                        }
                        options={[
                          { value: 'none', label: t('None') },
                          ...(props.account?.proxy_id
                            ? [
                                {
                                  value: String(props.account.proxy_id),
                                  label: `#${props.account.proxy_id}`,
                                },
                              ]
                            : []),
                        ]}
                      />
                      <p className='text-muted-foreground text-xs'>
                        {props.account?.proxy_pending
                          ? t('Proxy import is pending')
                          : t('Proxy selection is not available')}
                      </p>
                    </FormItem>
                    <FormField
                      control={form.control}
                      name='notes'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>{t('Notes')}</FormLabel>
                          <FormControl>
                            <Textarea {...field} rows={3} />
                          </FormControl>
                          <FormMessage />
                        </FormItem>
                      )}
                    />
                  </SideDrawerSection>
                  {onlineMethod &&
                    (platform === 'anthropic' || platform === 'openai') && (
                      <SideDrawerSection>
                        <AccountOAuthStep
                          key={`${platform}:${onlineMethod}`}
                          provider={platform}
                          method={onlineMethod}
                          name={name}
                          notes={notes}
                          onCreated={close}
                        />
                      </SideDrawerSection>
                    )}
                  {!onlineMethod && (
                    <Collapsible open={advanced} onOpenChange={setAdvanced}>
                      <CollapsibleTrigger
                        render={
                          <Button
                            type='button'
                            variant='ghost'
                            className='w-full justify-between px-0'
                          />
                        }
                      >
                        {t('Advanced settings')}
                        <ChevronDown
                          aria-hidden='true'
                          className={advanced ? 'size-4 rotate-180' : 'size-4'}
                        />
                      </CollapsibleTrigger>
                      <CollapsibleContent>
                        <SideDrawerSection className='pt-3'>
                          <div className='grid grid-cols-1 gap-4 sm:grid-cols-2'>
                            {(
                              [
                                'concurrency',
                                'priority',
                                'rate_multiplier',
                              ] as const
                            ).map((name) => (
                              <FormField
                                key={name}
                                control={form.control}
                                name={name}
                                render={({ field }) => (
                                  <FormItem>
                                    <FormLabel>{numericLabels[name]}</FormLabel>
                                    <FormControl>
                                      <Input
                                        {...field}
                                        type='number'
                                        min={0}
                                        step={
                                          name === 'rate_multiplier' ? 'any' : 1
                                        }
                                        onChange={(event) =>
                                          field.onChange(
                                            event.target.valueAsNumber
                                          )
                                        }
                                      />
                                    </FormControl>
                                    <FormMessage />
                                  </FormItem>
                                )}
                              />
                            ))}
                          </div>
                          <FormField
                            control={form.control}
                            name='status'
                            render={({ field }) => (
                              <FormItem>
                                <FormLabel>{t('Status')}</FormLabel>
                                <FormControl>
                                  <Combobox
                                    aria-label={t('Status')}
                                    options={[
                                      { value: 'active', label: t('Active') },
                                      {
                                        value: 'disabled',
                                        label: t('Disabled'),
                                      },
                                      { value: 'error', label: t('Error') },
                                    ]}
                                    value={field.value}
                                    onValueChange={(value) => {
                                      if (value) field.onChange(value)
                                    }}
                                  />
                                </FormControl>
                                <FormMessage />
                              </FormItem>
                            )}
                          />
                          <FormField
                            control={form.control}
                            name='expires_at'
                            render={({ field }) => (
                              <FormItem>
                                <FormLabel>{t('Expiration Time')}</FormLabel>
                                <div
                                  role='group'
                                  aria-label={t('Expiration Time')}
                                >
                                  <DateTimePicker
                                    value={
                                      field.value
                                        ? new Date(field.value * 1000)
                                        : undefined
                                    }
                                    onChange={(date) =>
                                      field.onChange(
                                        date
                                          ? Math.floor(date.getTime() / 1000)
                                          : 0
                                      )
                                    }
                                    placeholder={t('Never expires')}
                                  />
                                </div>
                                <FormMessage />
                              </FormItem>
                            )}
                          />
                          <FormField
                            control={form.control}
                            name='schedulable'
                            render={({ field }) => (
                              <FormItem className='flex items-center justify-between gap-3'>
                                <FormLabel>{t('Schedulable')}</FormLabel>
                                <FormControl>
                                  <Switch
                                    checked={field.value}
                                    onCheckedChange={field.onChange}
                                  />
                                </FormControl>
                                <FormMessage />
                              </FormItem>
                            )}
                          />
                          <FormField
                            control={form.control}
                            name='extra_json'
                            render={({ field }) => (
                              <FormItem>
                                <FormLabel>{t('Metadata')}</FormLabel>
                                <FormControl>
                                  <Textarea
                                    {...field}
                                    rows={6}
                                    autoComplete='off'
                                    spellCheck={false}
                                    className='font-mono text-xs'
                                  />
                                </FormControl>
                                <p className='text-muted-foreground text-xs'>
                                  {t(
                                    'Metadata is saved only when edited. Replace the complete JSON object; masked values are not original secrets.'
                                  )}
                                </p>
                                <FormMessage />
                              </FormItem>
                            )}
                          />
                          <FormField
                            control={form.control}
                            name='auto_pause_on_expired'
                            render={({ field }) => (
                              <FormItem className='flex items-center justify-between gap-3'>
                                <FormLabel>
                                  {t('Pause on account expiry')}
                                </FormLabel>
                                <FormControl>
                                  <Switch
                                    checked={field.value}
                                    onCheckedChange={field.onChange}
                                  />
                                </FormControl>
                                <FormMessage />
                              </FormItem>
                            )}
                          />
                        </SideDrawerSection>
                      </CollapsibleContent>
                    </Collapsible>
                  )}
                </>
              )}
            </fieldset>
          </form>
        </Form>
        <SheetFooter className={sideDrawerFooterClassName()}>
          <Button
            variant='outline'
            disabled={mutation.isPending}
            onClick={close}
          >
            {t('Cancel')}
          </Button>
          {!props.account && step > 0 && (
            <Button
              variant='outline'
              disabled={mutation.isPending}
              onClick={() => setStep(step - 1)}
            >
              {t('Previous step')}
            </Button>
          )}
          {!props.account && step < 2 ? (
            <Button
              disabled={mutation.isPending}
              onClick={() => {
                void nextStep()
              }}
            >
              {t('Next step')}
            </Button>
          ) : null}
          {(props.account || step >= 2) && !onlineMethod && (
            <Button
              type='submit'
              form='account-form'
              disabled={mutation.isPending}
            >
              {mutation.isPending ? t('Saving...') : t('Save changes')}
            </Button>
          )}
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
