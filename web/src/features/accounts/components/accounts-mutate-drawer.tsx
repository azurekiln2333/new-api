import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import type { TFunction } from 'i18next'
import { ChevronDown } from 'lucide-react'
import { useState } from 'react'
import { useForm, type UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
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
import { useProxyDisplayLabel } from '@/features/proxies/hooks/use-proxy-display-label'
import { handleServerError } from '@/lib/handle-server-error'

import { saveAccount } from '../api'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import { useSiteAccountForm } from '../hooks/use-site-account-form'
import {
  accountFormDefaults,
  accountFormMissingRequiredCredential,
  accountFormPayload,
  accountFormSchema,
  type AccountForm,
} from '../lib/account-form'
import {
  isSiteAccountPlatform,
  type SiteAccountPlatform,
} from '../lib/site-account'
import type { Account } from '../types'
import { CREATABLE_PLATFORMS } from './account-platform'
import {
  SiteAccountFormFields,
  SiteAccountFormFooter,
} from './site-account-form'

// Random tokens are drawn from the platform Web Crypto source so a generated
// registration token is never derived from Math.random.
function generateRegistrationToken(): string {
  const alphabet =
    'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789'
  const bytes = new Uint8Array(48)
  globalThis.crypto.getRandomValues(bytes)
  let token = ''
  for (const byte of bytes) token += alphabet[byte % alphabet.length]
  return token
}

export function AccountsMutateDrawer(props: {
  account?: Account
  onClose: () => void
  /** Preset platform and site address when opened from the check-in panel. */
  initialPlatform?: SiteAccountPlatform
  initialSiteUrl?: string
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const scope = useAccountRequestScope()
  const accountProxyLabel = useProxyDisplayLabel(props.account?.proxy_id)
  const [step, setStep] = useState(props.account ? 2 : 0)
  const [advanced, setAdvanced] = useState(false)
  const seedSiteAccount = props.account?.platform
  const [siteAccount, setSiteAccount] = useState<SiteAccountPlatform | null>(
    isSiteAccountPlatform(seedSiteAccount)
      ? seedSiteAccount
      : (props.initialPlatform ?? null)
  )
  const siteProps = {
    platform: props.initialPlatform ?? 'sub2api',
    siteUrl: props.initialSiteUrl,
    account: props.account,
    initialStep: props.initialPlatform ? 1 : 0,
    onSaved: () => props.onClose(),
  }
  const siteForm = useSiteAccountForm(siteProps)
  const form = useForm<AccountForm>({
    resolver: zodResolver(accountFormSchema(t)),
    defaultValues: {
      ...accountFormDefaults(props.account),
      ...(props.initialPlatform ? { platform: props.initialPlatform } : {}),
    },
  })
  const { dirtyFields } = form.formState
  const platform = form.watch('platform')
  const type = form.watch('type')
  // A CNB organization is always an API-key credential: its connection method
  // is fixed, and its identity lives in the org/repo metadata below.
  const cnb = platform === 'cnb'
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
  const shownSteps = [
    t('Platform'),
    t('Connection method'),
    t('Account details'),
  ]
  const sitePlatformOptions = [
    { value: 'sub2api', label: t('Sub2API site') },
    { value: 'newapi', label: t('New API site') },
  ]
  const methods = cnb
    ? [{ value: 'apikey', label: t('API Key') }]
    : [
        { value: 'oauth', label: t('OAuth credentials') },
        ...(platform === 'anthropic'
          ? [{ value: 'setup-token', label: t('Setup token') }]
          : []),
        { value: 'apikey', label: t('API Key') },
        { value: 'upstream', label: t('Upstream') },
      ]
  const cnbUpstreamOptions: {
    value: AccountForm['cnb_upstream_mode']
    label: string
  }[] = [
    { value: 'inherit', label: t('Inherit') },
    { value: 'auto', label: t('Auto') },
    { value: 'ide', label: t('IDE') },
    { value: 'classic', label: t('Classic') },
  ]

  const mutation = useMutation({
    mutationFn: async () => {
      const values = accountFormSchema(t).parse(form.getValues())
      // Organization identity lives in the account metadata document, so any
      // edited CNB field must rewrite that document alongside the credentials.
      const extraChanged = Boolean(
        dirtyFields.extra_json ||
        dirtyFields.cnb_org ||
        dirtyFields.cnb_repo ||
        dirtyFields.cnb_upstream_mode
      )
      const input = accountFormPayload(values, extraChanged, !!props.account)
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
        if (!owner.isCurrent()) return null
        const saved = await saveAccount(input, props.account?.id, owner.signal)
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
      props.onClose()
    },
    retry: false,
    meta: { errorToast: false },
  })

  function changeConnection(value: string): void {
    // Returning to a different platform/method starts a fresh credential draft.
    // Hidden tokens and clear-field intents must never travel with that choice.
    form.setValue('type', value as AccountForm['type'], { shouldDirty: true })
    form.setValue('credentials', accountFormDefaults().credentials)
    form.setValue('clear_credentials', [])
    form.clearErrors('credentials')
  }
  const siteEditing = isSiteAccountPlatform(props.account?.platform)
  // The platform step is shared: the site form takes over from the connection
  // step, and going back returns to the full platform list.
  const siteActive = siteAccount !== null && (siteEditing || siteForm.step > 0)
  const shownStep = siteActive ? siteForm.step : step
  async function nextStep(): Promise<void> {
    if (step === 0) {
      if (siteAccount) {
        siteForm.onStart(siteAccount)
        return
      }
      if (await form.trigger('platform')) setStep(1)
      return
    }
    const values = form.getValues()
    const missingCredential = accountFormMissingRequiredCredential(values)
    if (missingCredential) {
      form.setError(`credentials.${missingCredential}`, {
        message: t('Account credentials are required'),
      })
      return
    }
    if (values.platform === 'cnb' && !(await form.trigger('cnb_org'))) return
    if (await form.trigger('type')) setStep(2)
  }

  function close(): void {
    if (mutation.isPending) return
    form.reset(accountFormDefaults())
    props.onClose()
  }

  return (
    <Sheet
      open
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
              {shownSteps.map((label, index) => (
                <li
                  key={label}
                  aria-current={shownStep === index ? 'step' : undefined}
                  className={
                    shownStep === index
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
        {siteActive ? (
          <div className={sideDrawerFormClassName()}>
            <SiteAccountFormFields
              controller={siteForm}
              editing={siteEditing}
              masked={props.account?.credentials_masked ?? {}}
              pending={siteForm.pending}
            />
          </div>
        ) : (
          <Form {...form}>
            <form
              id='account-form'
              className={sideDrawerFormClassName()}
              onSubmit={(event) => {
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
                                ...CREATABLE_PLATFORMS.map((item) => ({
                                  value: item.value,
                                  label: item.label,
                                })),
                                ...sitePlatformOptions,
                                ...(props.account &&
                                !['anthropic', 'openai', 'cnb'].includes(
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
                                  const site =
                                    value === 'sub2api' || value === 'newapi'
                                  setSiteAccount(site ? value : null)
                                  let nextType = 'oauth'
                                  if (site) nextType = 'password'
                                  else if (value === 'cnb') nextType = 'apikey'
                                  changeConnection(nextType)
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
                              value={field.value}
                              onValueChange={(value: string | null) => {
                                if (value && value !== field.value) {
                                  changeConnection(value)
                                }
                              }}
                              disabled={!!props.account || cnb}
                            />
                          </FormControl>
                          <FormMessage />
                          {cnb && (
                            <p className='text-muted-foreground text-xs'>
                              {t(
                                'CNB organizations always connect with an API Key'
                              )}
                            </p>
                          )}
                        </FormItem>
                      )}
                    />
                    {cnb ? (
                      <CNBOrganizationFields
                        form={form}
                        t={t}
                        editing={!!props.account}
                        masked={props.account?.credentials_masked ?? {}}
                        upstreamOptions={cnbUpstreamOptions}
                      />
                    ) : (
                      <>
                        {fields.map((name) => (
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
                                            ...form.getValues(
                                              'clear_credentials'
                                            ),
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
                      </>
                    )}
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
                              <Input {...field} maxLength={100} />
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
                                    label:
                                      accountProxyLabel.label ||
                                      `#${props.account.proxy_id}`,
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
                  </>
                )}
              </fieldset>
            </form>
          </Form>
        )}
        <SheetFooter className={sideDrawerFooterClassName()}>
          {siteActive ? (
            <SiteAccountFormFooter
              controller={siteForm}
              editing={siteEditing}
              pending={siteForm.pending}
              onClose={close}
            />
          ) : (
            <>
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
              ) : (
                <Button
                  type='submit'
                  form='account-form'
                  disabled={mutation.isPending}
                >
                  {mutation.isPending ? t('Saving...') : t('Save changes')}
                </Button>
              )}
            </>
          )}
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}

/** Structured CNB organization identity, credentials and registration token. */
function CNBOrganizationFields(props: {
  form: UseFormReturn<AccountForm>
  t: TFunction
  editing: boolean
  masked: Record<string, string>
  upstreamOptions: {
    value: AccountForm['cnb_upstream_mode']
    label: string
  }[]
}) {
  const { form, t, editing, masked, upstreamOptions } = props
  // Server masking is keyed by the stored credential names, which differ from
  // the form fields so the wizard can hold both platforms side by side.
  const maskedKey: Record<string, string> = {
    cnb_api_key: 'apiKey',
    cnb_token: 'cnbToken',
  }
  const occluded = (key: string) =>
    masked[maskedKey[key] ?? key] ? t('Configured') : ''
  const fields: { name: string; label: string }[] = [
    { name: 'cnb_api_key', label: t('CNB API key') },
    { name: 'cnb_token', label: t('CNB token') },
  ]

  return (
    <>
      <FormField
        control={form.control}
        name='cnb_org'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Organization')}</FormLabel>
            <FormControl>
              <Input {...field} maxLength={200} autoComplete='off' />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='cnb_repo'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Repository')}</FormLabel>
            <FormControl>
              <Input
                {...field}
                maxLength={512}
                autoComplete='off'
                placeholder='owner/repo'
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='cnb_upstream_mode'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Upstream mode')}</FormLabel>
            <FormControl>
              <Combobox
                aria-label={t('Upstream mode')}
                options={upstreamOptions}
                value={field.value}
                onValueChange={(value: string | null) => {
                  if (value) field.onChange(value)
                }}
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />
      {fields.map((item) => (
        <FormField
          key={item.name}
          control={form.control}
          name={`credentials.${item.name}`}
          render={({ field }) => (
            <FormItem>
              <FormLabel>{item.label}</FormLabel>
              <FormControl>
                <Input
                  {...field}
                  type='password'
                  autoComplete='new-password'
                  placeholder={occluded(item.name)}
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
      ))}
      {editing ? (
        <p className='text-muted-foreground text-xs'>
          {t('Leave the CNB API key empty to keep the saved value')}
        </p>
      ) : (
        <FormField
          control={form.control}
          name='credentials.registration_token'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Registration token')}</FormLabel>
              <div className='flex items-start gap-2'>
                <FormControl>
                  <Input
                    {...field}
                    type='text'
                    autoComplete='off'
                    spellCheck={false}
                    className='font-mono'
                  />
                </FormControl>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={() =>
                    form.setValue(
                      'credentials.registration_token',
                      generateRegistrationToken()
                    )
                  }
                >
                  {t('Generate registration token')}
                </Button>
                <CopyButton
                  value={field.value}
                  variant='outline'
                  size='sm'
                  aria-label={t('Copy registration token')}
                />
              </div>
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Optional: the workspace enrols itself at POST /api/account/cnb/register with the X-Reg-Token header.'
                )}
              </p>
              <FormMessage />
            </FormItem>
          )}
        />
      )}
    </>
  )
}
