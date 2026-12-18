import { zodResolver } from '@hookform/resolvers/zod'
import { useEffect, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { PasswordInput } from '@/components/password-input'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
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
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { saveProxy } from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import { engineHostLabel } from '../lib/proxy-display'
import { proxyFormSchema, type ProxyFormValues } from '../lib/proxy-form'
import type { ProxyInput, ProxyView } from '../types'

export function ProxyMutateDrawer(props: {
  open: boolean
  proxy?: ProxyView
  onOpenChange: (open: boolean) => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState('')
  const form = useForm<ProxyFormValues>({
    resolver: zodResolver(proxyFormSchema),
    defaultValues: {
      name: props.proxy?.name ?? '',
      protocol: props.proxy?.protocol ?? 'http',
      // The stored default listener host is shown by its loopback address;
      // an unchanged save sends the value the admin sees.
      host: props.proxy?.host ? engineHostLabel(props.proxy.host) : '',
      port: props.proxy?.port ?? 8080,
      username: '',
      password: '',
      clear_username: false,
      clear_password: false,
      status: props.proxy?.status ?? 'active',
      expires_at: props.proxy?.expires_at
        ? new Date(props.proxy.expires_at * 1000)
        : undefined,
      expiry_warn_days: props.proxy?.expiry_warn_days ?? 7,
      fallback_mode: props.proxy?.fallback_mode ?? 'none',
      backup_proxy_id: props.proxy?.backup_proxy_id ?? 0,
    },
  })
  const fallback = form.watch('fallback_mode')
  const clearPassword = form.watch('clear_password')
  const clearUsername = form.watch('clear_username')
  useEffect(
    () => () => {
      form.resetField('password')
      form.resetField('username')
    },
    [form]
  )
  const submit = async (values: ProxyFormValues) => {
    if (submitting) return
    setSubmitting(true)
    setError('')
    const input: ProxyInput = {
      name: values.name,
      protocol: values.protocol,
      // Keep the stored connection values when the neutral display value was
      // not meaningfully edited.
      host:
        props.proxy?.host && engineHostLabel(props.proxy.host) === values.host
          ? props.proxy.host
          : values.host,
      port: values.port,
      status: values.status,
      expires_at: values.expires_at
        ? Math.floor(values.expires_at.getTime() / 1000)
        : 0,
      expiry_warn_days: values.expiry_warn_days,
      fallback_mode: values.fallback_mode,
      backup_proxy_id:
        values.fallback_mode === 'proxy' ? values.backup_proxy_id : 0,
      ...(!props.proxy || values.username !== '' || values.clear_username
        ? {
            username: values.clear_username ? '' : values.username,
            ...(values.clear_username ? { clear_username: true } : {}),
          }
        : {}),
      ...(values.password !== '' && !values.clear_password
        ? { password: values.password }
        : {}),
      ...(values.clear_password ? { clear_password: true } : {}),
    }
    try {
      const authorized = await session.authorize(
        props.proxy ? 'update' : 'create',
        props.proxy ? [props.proxy.id] : []
      )
      if (!authorized) return
      try {
        if (!session.isCurrent()) return
        await saveProxy(
          props.proxy?.id,
          input,
          authorized.proof,
          authorized.request.signal
        )
        if (session.isCurrent()) {
          form.resetField('password')
          form.resetField('username')
          props.onSaved()
        }
      } finally {
        authorized.request.finish()
      }
    } catch (failure) {
      if (session.isCurrent()) {
        markServerErrorHandled(failure)
        setError(getServerErrorMessage(failure, t('Failed to save proxy')))
      }
    } finally {
      if (session.isCurrent()) setSubmitting(false)
    }
  }
  return (
    <Sheet
      open={props.open}
      onOpenChange={(open) => {
        if (!submitting) props.onOpenChange(open)
      }}
    >
      <SheetContent className={sideDrawerContentClassName('sm:max-w-[560px]')}>
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle>
            {t(props.proxy ? 'Edit proxy' : 'Create proxy')}
          </SheetTitle>
          <SheetDescription>
            {t(
              'The proxy password is write-only. Leave it blank to keep the saved password.'
            )}
          </SheetDescription>
        </SheetHeader>
        <Form {...form}>
          <form
            id='proxy-mutate-form'
            onSubmit={form.handleSubmit(submit)}
            className={sideDrawerFormClassName()}
          >
            <fieldset
              disabled={submitting}
              className='grid gap-4 sm:grid-cols-2'
            >
              <FormField
                control={form.control}
                name='name'
                render={({ field }) => (
                  <FormItem className='sm:col-span-2'>
                    <FormLabel>{t('Name')}</FormLabel>
                    <FormControl>
                      <Input {...field} autoComplete='off' />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='protocol'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Protocol')}</FormLabel>
                    <FormControl>
                      <Combobox
                        value={field.value}
                        onValueChange={field.onChange}
                        options={[
                          { value: 'http', label: 'HTTP' },
                          { value: 'https', label: 'HTTPS' },
                          { value: 'socks5', label: 'SOCKS5' },
                          {
                            value: 'socks5h',
                            label: t('SOCKS5 with remote DNS'),
                          },
                        ]}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='status'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Status')}</FormLabel>
                    <FormControl>
                      <Combobox
                        value={field.value}
                        onValueChange={field.onChange}
                        options={[
                          { value: 'active', label: t('Active') },
                          { value: 'disabled', label: t('Disabled') },
                        ]}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='host'
                render={({ field }) => (
                  <FormItem className='sm:col-span-2'>
                    <FormLabel>{t('Host')}</FormLabel>
                    <FormControl>
                      <Input {...field} autoComplete='off' />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='port'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Port')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        type='number'
                        min={1}
                        max={65535}
                        step={1}
                        onChange={(event) =>
                          field.onChange(Number(event.target.value))
                        }
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='expiry_warn_days'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Expiry warning days')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        type='number'
                        min={0}
                        max={36500}
                        step={1}
                        onChange={(event) =>
                          field.onChange(Number(event.target.value))
                        }
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='username'
                render={({ field }) => (
                  <FormItem className='sm:col-span-2'>
                    <FormLabel>{t('Proxy username')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        disabled={clearUsername}
                        autoComplete='off'
                        placeholder={
                          props.proxy?.username_configured
                            ? t('Configured')
                            : ''
                        }
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              {props.proxy?.username_configured && (
                <FormField
                  control={form.control}
                  name='clear_username'
                  render={({ field }) => (
                    <FormItem className='flex items-center gap-2 sm:col-span-2'>
                      <FormControl>
                        <Checkbox
                          checked={field.value}
                          onCheckedChange={field.onChange}
                        />
                      </FormControl>
                      <FormLabel>{t('Clear saved username')}</FormLabel>
                    </FormItem>
                  )}
                />
              )}
              <FormField
                control={form.control}
                name='password'
                render={({ field }) => (
                  <FormItem className='sm:col-span-2'>
                    <FormLabel>{t('Proxy password')}</FormLabel>
                    <FormControl>
                      <PasswordInput
                        {...field}
                        disabled={clearPassword}
                        autoComplete='new-password'
                        placeholder={
                          props.proxy?.password_configured
                            ? t('Configured')
                            : ''
                        }
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              {props.proxy?.password_configured && (
                <FormField
                  control={form.control}
                  name='clear_password'
                  render={({ field }) => (
                    <FormItem className='flex items-center gap-2 sm:col-span-2'>
                      <FormControl>
                        <Checkbox
                          checked={field.value}
                          onCheckedChange={field.onChange}
                        />
                      </FormControl>
                      <FormLabel>{t('Clear saved password')}</FormLabel>
                    </FormItem>
                  )}
                />
              )}
              <FormField
                control={form.control}
                name='expires_at'
                render={({ field }) => (
                  <FormItem className='sm:col-span-2'>
                    <FormLabel>{t('Expiration time')}</FormLabel>
                    <DateTimePicker
                      value={field.value}
                      onChange={field.onChange}
                      placeholder={t('Never expires')}
                    />
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='fallback_mode'
                render={({ field }) => (
                  <FormItem className='sm:col-span-2'>
                    <FormLabel>{t('Fallback mode')}</FormLabel>
                    <FormControl>
                      <Combobox
                        value={field.value}
                        onValueChange={field.onChange}
                        options={[
                          { value: 'none', label: t('None') },
                          { value: 'direct', label: t('Direct') },
                          { value: 'proxy', label: t('Backup proxy') },
                        ]}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              {fallback === 'proxy' && (
                <FormField
                  control={form.control}
                  name='backup_proxy_id'
                  render={({ field }) => (
                    <FormItem className='sm:col-span-2'>
                      <FormLabel>{t('Backup proxy ID')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='number'
                          min={1}
                          step={1}
                          onChange={(event) =>
                            field.onChange(Number(event.target.value))
                          }
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
            </fieldset>
            {error && (
              <p role='alert' className='text-destructive text-sm'>
                {error}
              </p>
            )}
          </form>
        </Form>
        <SheetFooter className={sideDrawerFooterClassName()}>
          <Button
            type='button'
            variant='outline'
            disabled={submitting}
            onClick={() => props.onOpenChange(false)}
          >
            {t('Cancel')}
          </Button>
          <Button form='proxy-mutate-form' type='submit' disabled={submitting}>
            {t(submitting ? 'Saving...' : 'Save changes')}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
