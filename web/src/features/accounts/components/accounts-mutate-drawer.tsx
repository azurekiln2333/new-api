import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  SideDrawerSection, sideDrawerContentClassName, sideDrawerFooterClassName,
  sideDrawerFormClassName, sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Combobox } from '@/components/ui/combobox'
import { Form, FormControl, FormField, FormItem, FormLabel, FormMessage } from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { handleServerError } from '@/lib/handle-server-error'

import { saveAccount } from '../api'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import { accountFormDefaults, accountFormPayload, accountFormSchema, type AccountForm } from '../lib/account-form'
import type { Account } from '../types'
import { useAccounts } from './accounts-provider'

export function AccountsMutateDrawer(props: { account?: Account; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const { authorize, verificationActive } = useAccounts()
  const scope = useAccountRequestScope()
  const form = useForm<AccountForm>({ resolver: zodResolver(accountFormSchema(t)), defaultValues: accountFormDefaults(props.account) })
  const { dirtyFields } = form.formState
  const mutation = useMutation({
    mutationFn: async () => {
      const values = accountFormSchema(t).parse(form.getValues())
      const input = accountFormPayload(values, Boolean(dirtyFields.extra_json))
      if (!props.account && Object.keys(input.credentials ?? {}).length === 0) {
        form.setError('credentials.access_token', { message: t('Account credentials are required') })
        return null
      }
      if (props.account) {
        // The view masks metadata and credential echoes. An unrelated edit must
        // not save that projection or overwrite concurrent account settings.
        for (const key of ['name', 'notes', 'platform', 'type', 'concurrency', 'priority', 'rate_multiplier', 'status', 'expires_at', 'auto_pause_on_expired', 'schedulable'] as const) {
          if (!dirtyFields[key]) delete input[key]
        }
        if (Object.keys(input.credentials ?? {}).length === 0) delete input.credentials
        if (!input.clear_credentials?.length) delete input.clear_credentials
      }
      const owner = scope.begin()
      try {
        const proof = await authorize(props.account ? 'update' : 'create', props.account ? [props.account.id] : [])
        if (!proof || !owner.isCurrent()) return null
        const saved = await saveAccount(input, proof, props.account?.id, owner.signal)
        return { saved, owner }
      } catch (error) {
        if (owner.isCurrent()) handleServerError(error)
        return null
      } finally { owner.finish() }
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
  const platform = form.watch('platform')
  const type = form.watch('type')
  let fields = ['access_token', 'refresh_token', 'expires_at']
  if (platform === 'openai') fields = ['access_token', 'refresh_token', 'id_token', 'account_id', 'expires_at']
  if (type === 'setup-token') fields = ['token']
  if (type === 'apikey' || type === 'upstream') fields = ['api_key']
  const labels: Record<string, string> = {
    access_token: t('Access token'), refresh_token: t('Refresh token'), id_token: t('ID token'),
    account_id: t('Account ID'), expires_at: t('Token expiration'), token: t('Setup token'), api_key: t('API Key'),
  }
  const numericLabels = { concurrency: t('Concurrency'), priority: t('Priority'), rate_multiplier: t('Rate multiplier') }

  return (
    <Sheet open modal={!verificationActive} onOpenChange={(open) => { if (!open && !mutation.isPending) props.onClose() }}>
      <SheetContent className={sideDrawerContentClassName('sm:max-w-[600px]')}>
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle>{props.account ? t('Edit account') : t('Create account')}</SheetTitle>
          <SheetDescription>{t('Credentials are write-only. Leave a field empty to keep its saved value.')}</SheetDescription>
        </SheetHeader>
        <Form {...form}>
          <form id='account-form' className={sideDrawerFormClassName()} onSubmit={form.handleSubmit(() => mutation.mutate())}>
            <fieldset disabled={mutation.isPending} className='contents'>
              <SideDrawerSection>
                <FormField control={form.control} name='name' render={({ field }) => <FormItem><FormLabel>{t('Name')}</FormLabel><FormControl><Input {...field} maxLength={100} /></FormControl><FormMessage /></FormItem>} />
                <FormField control={form.control} name='platform' render={({ field }) => <FormItem><FormLabel>{t('Platform')}</FormLabel><FormControl><Combobox aria-label={t('Platform')} options={[{ value: 'anthropic', label: 'Claude' }, { value: 'openai', label: 'Codex' }, ...(props.account && !['anthropic', 'openai'].includes(props.account.platform) ? [{ value: props.account.platform, label: props.account.platform }] : [])]} value={field.value} onValueChange={(value) => { if (value) field.onChange(value) }} disabled={!!props.account} /></FormControl><FormMessage /></FormItem>} />
                <FormField control={form.control} name='type' render={({ field }) => <FormItem><FormLabel>{t('Type')}</FormLabel><FormControl><Combobox aria-label={t('Type')} options={[{ value: 'oauth', label: 'OAuth' }, { value: 'setup-token', label: t('Setup token') }, { value: 'apikey', label: t('API Key') }, { value: 'upstream', label: t('Upstream') }]} value={field.value} onValueChange={(value) => { if (value) field.onChange(value) }} disabled={!!props.account} /></FormControl><FormMessage /></FormItem>} />
                {fields.map((name) => <div key={name} className='space-y-2'>
                  <FormField control={form.control} name={`credentials.${name}`} render={({ field }) => <FormItem><FormLabel>{labels[name]}</FormLabel><FormControl><Input {...field} type='password' autoComplete='new-password' placeholder={props.account?.credentials_masked[name] ? t('Configured') : ''} /></FormControl><FormMessage /></FormItem>} />
                  {props.account?.credentials_masked[name] && <label className='flex items-center gap-2 text-xs'><Checkbox checked={form.watch('clear_credentials').includes(name)} onCheckedChange={(checked) => form.setValue('clear_credentials', checked ? [...form.getValues('clear_credentials'), name] : form.getValues('clear_credentials').filter((key) => key !== name))} />{t('Clear saved {{field}}', { field: labels[name] })}</label>}
                </div>)}
                <FormField control={form.control} name='notes' render={({ field }) => <FormItem><FormLabel>{t('Notes')}</FormLabel><FormControl><Textarea {...field} rows={3} /></FormControl><FormMessage /></FormItem>} />
              </SideDrawerSection>
              <SideDrawerSection>
                <div className='grid grid-cols-1 gap-4 sm:grid-cols-2'>
                  {(['concurrency', 'priority', 'rate_multiplier'] as const).map((name) => <FormField key={name} control={form.control} name={name} render={({ field }) => <FormItem><FormLabel>{numericLabels[name]}</FormLabel><FormControl><Input {...field} type='number' min={0} step={name === 'rate_multiplier' ? 'any' : 1} onChange={(event) => field.onChange(event.target.valueAsNumber)} /></FormControl><FormMessage /></FormItem>} />)}
                </div>
                <FormField control={form.control} name='status' render={({ field }) => <FormItem><FormLabel>{t('Status')}</FormLabel><FormControl><Combobox aria-label={t('Status')} options={[{ value: 'active', label: t('Active') }, { value: 'disabled', label: t('Disabled') }, { value: 'error', label: t('Error') }]} value={field.value} onValueChange={(value) => { if (value) field.onChange(value) }} /></FormControl><FormMessage /></FormItem>} />
                <FormField control={form.control} name='expires_at' render={({ field }) => <FormItem><FormLabel>{t('Expiration Time')}</FormLabel><FormControl><DateTimePicker value={field.value ? new Date(field.value * 1000) : undefined} onChange={(date) => field.onChange(date ? Math.floor(date.getTime() / 1000) : 0)} placeholder={t('Never expires')} /></FormControl><FormMessage /></FormItem>} />
                <FormField control={form.control} name='schedulable' render={({ field }) => <FormItem className='flex items-center justify-between gap-3'><FormLabel>{t('Schedulable')}</FormLabel><FormControl><Switch checked={field.value} onCheckedChange={field.onChange} /></FormControl><FormMessage /></FormItem>} />
                <FormField control={form.control} name='extra_json' render={({ field }) => <FormItem><FormLabel>{t('Metadata')}</FormLabel><FormControl><Textarea {...field} rows={6} autoComplete='off' spellCheck={false} className='font-mono text-xs' /></FormControl><p className='text-muted-foreground text-xs'>{t('Metadata is saved only when edited. Replace the complete JSON object; masked values are not original secrets.')}</p><FormMessage /></FormItem>} />
                <FormField control={form.control} name='auto_pause_on_expired' render={({ field }) => <FormItem className='flex items-center justify-between gap-3'><FormLabel>{t('Pause on account expiry')}</FormLabel><FormControl><Switch checked={field.value} onCheckedChange={field.onChange} /></FormControl><FormMessage /></FormItem>} />
              </SideDrawerSection>
            </fieldset>
          </form>
        </Form>
        <SheetFooter className={sideDrawerFooterClassName()}>
          <Button variant='outline' disabled={mutation.isPending} onClick={props.onClose}>{t('Cancel')}</Button>
          <Button type='submit' form='account-form' disabled={mutation.isPending}>{mutation.isPending ? t('Saving...') : t('Save changes')}</Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
