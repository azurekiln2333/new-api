import type { UseFormReturn } from 'react-hook-form'
import type { useTranslation } from 'react-i18next'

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

import type { SiteAccountController } from '../hooks/use-site-account-form'
import {
  siteAccountCredentialLabels,
  siteAccountFields,
  type SiteAccountForm,
} from '../lib/site-account'

/** Connection and detail steps of the site account form. */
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
        className='contents'
        onSubmit={(event) => {
          event.preventDefault()
          if (!props.editing && controller.step < 2) {
            controller.onNext()
            return
          }
          controller.onSubmit()
        }}
      >
        {props.editing ? (
          <p className='text-muted-foreground text-sm'>
            {t('Leave a secret empty to keep its saved value.')}
          </p>
        ) : null}
        <fieldset disabled={props.pending} className='min-w-0 space-y-4'>
          {props.editing && (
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
          {(props.editing || controller.step === 1) && (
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
          {(props.editing || controller.step === 1) &&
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
        <Button
          type='button'
          disabled={props.pending}
          onClick={controller.onNext}
        >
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
