import { zodResolver } from '@hookform/resolvers/zod'
/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import * as z from 'zod'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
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
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import {
  useSecureVerification,
  SecureVerificationDialog,
} from '@/features/auth/secure-verification'
import { SettingsCard } from '@/features/system-settings/components/settings-card'
import { SettingsForm } from '@/features/system-settings/components/settings-form-layout'
import { SettingsPageFormActions } from '@/features/system-settings/components/settings-page-context'
import { SettingsSection } from '@/features/system-settings/components/settings-section'
import { useResetForm } from '@/features/system-settings/hooks/use-reset-form'
import { handleServerError } from '@/lib/handle-server-error'

import { listSystemInstances } from '../../system-info/api'
import {
  digestInstanceDNSBody,
  getCloudflareSettings,
  saveCloudflareSettings,
  testCloudflareConnection,
  type CloudflareSettings,
  type InstanceProbeMode,
} from '../../system-info/instance-dns-api'
import {
  getInstanceName,
  isInstanceOnline,
  sortSystemInstances,
} from '../../system-info/lib/instance-order'
import { IP_SOURCE_TEXT } from '../../system-info/lib/ip-source'

const CLOUDFLARE_QUERY_KEY = ['system-info', 'cloudflare'] as const
const DEFAULT_TRACE_URL = 'https://1.1.1.1/cdn-cgi/trace'

/**
 * Where every online instance's public IPv4 came from. Rotation publishes an
 * address per online node, so the settings page flags the nodes whose source
 * needs attention instead of reporting only the master. A node counts as
 * discovered only when it reported a non-empty public IPv4; nodes that
 * reported nothing are grouped into one line keyed off whether rotation is
 * on, because the backend only probes while rotation is enabled.
 */
function PublicIpSource(props: {
  enabled: boolean
  instances: Awaited<ReturnType<typeof listSystemInstances>>['data']
}) {
  const { t } = useTranslation()
  const online = sortSystemInstances(
    (Array.isArray(props.instances) ? props.instances : []).filter(
      isInstanceOnline
    )
  )
  if (online.length === 0) return null
  const sourceOf = (instance: (typeof online)[number]) =>
    instance.info?.host?.ip_source?.trim() ?? ''
  const hasIp = (instance: (typeof online)[number]) =>
    Boolean(instance.info?.host?.public_ip?.trim())
  const discovered = online.filter(hasIp)
  const problems = online.filter(
    (instance) =>
      sourceOf(instance) === 'unavailable' ||
      sourceOf(instance) === 'invalid_override'
  )
  const unreported = online.filter(
    (instance) => !hasIp(instance) && sourceOf(instance) === ''
  )
  return (
    <div
      role='status'
      className='rounded-md border px-3 py-2 text-xs lg:col-span-2'
    >
      {problems.length === 0 && unreported.length === 0 ? (
        <p className='text-muted-foreground'>
          {t('All {{count}} online instances have a public IPv4.', {
            count: discovered.length,
          })}
        </p>
      ) : (
        <ul className='space-y-1.5'>
          {problems.map((instance) => (
            <li key={instance.node_name} className='space-y-0.5'>
              <div className='flex flex-wrap items-baseline gap-x-2'>
                <span className='font-medium'>{getInstanceName(instance)}</span>
                <span className='text-muted-foreground'>
                  {t(sourceOf(instance))}
                </span>
              </div>
              <p className='text-muted-foreground'>
                {t(IP_SOURCE_TEXT[sourceOf(instance)])}
              </p>
            </li>
          ))}
          {unreported.length > 0 ? (
            <li className='text-muted-foreground'>
              {props.enabled
                ? t(
                    'No public IPv4 reported yet: {{names}}. Check back later.',
                    {
                      names: unreported.map(getInstanceName).join(', '),
                    }
                  )
                : t(
                    'The public IPv4 is only discovered after DNS rotation is enabled and saved.'
                  )}
            </li>
          ) : null}
        </ul>
      )}
    </div>
  )
}

const settingsSchema = z.object({
  enabled: z.boolean(),
  zone_id: z.string(),
  record_name: z.string(),
  trace_url: z.string(),
  probe_mode: z.enum(['origin_ca', 'public', 'direct']),
  port: z.number().int().min(1).max(65535),
  token_configured: z.boolean(),
  revision: z.string(),
  token: z.string(),
  unbind: z.boolean(),
})

type CloudflareFormValues = z.infer<typeof settingsSchema>

function settingsToForm(settings: CloudflareSettings): CloudflareFormValues {
  return {
    enabled: settings.enabled,
    zone_id: settings.zone_id,
    record_name: settings.record_name,
    trace_url: settings.trace_url || DEFAULT_TRACE_URL,
    probe_mode: settings.probe_mode,
    port: settings.port || 443,
    token_configured: settings.token_configured,
    revision: settings.revision,
    token: '',
    unbind: false,
  }
}

export function CloudflareDNSSection() {
  const { t } = useTranslation()
  const translatedSettingsSchema = useMemo(
    () =>
      settingsSchema.superRefine((values, context) => {
        if (values.unbind) {
          if (values.enabled) {
            context.addIssue({
              code: 'custom',
              path: ['enabled'],
              message: t('Disable DNS rotation before unbinding the token.'),
            })
          }
          if (!values.token_configured) {
            context.addIssue({
              code: 'custom',
              path: ['token'],
              message: t('No Cloudflare token is configured.'),
            })
          }
          return
        }
        if (!/^[a-f0-9]{32}$/i.test(values.zone_id)) {
          context.addIssue({
            code: 'custom',
            path: ['zone_id'],
            message: t('Enter a valid Cloudflare zone ID.'),
          })
        }
        const name = values.record_name.trim().replace(/\.$/, '')
        const labels = name.split('.')
        if (
          name.length > 253 ||
          labels.length < 2 ||
          labels.some(
            (label) =>
              !/^(?=.{1,63}$)[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/i.test(label)
          )
        ) {
          context.addIssue({
            code: 'custom',
            path: ['record_name'],
            message: t('Enter a valid fully qualified domain name.'),
          })
        }
        try {
          const trace = new URL(values.trace_url)
          if (
            trace.protocol !== 'https:' ||
            trace.username ||
            trace.password ||
            trace.hash
          ) {
            throw new Error()
          }
        } catch {
          context.addIssue({
            code: 'custom',
            path: ['trace_url'],
            message: t('Enter a valid HTTPS URL.'),
          })
        }
        if (values.token.length > 2048 || /[^!-~]/.test(values.token)) {
          context.addIssue({
            code: 'custom',
            path: ['token'],
            message: t('Cloudflare token contains unsupported characters.'),
          })
        }
      }),
    [t]
  )
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [unbindConfirmationOpen, setUnbindConfirmationOpen] = useState(false)
  const settingsQuery = useQuery({
    queryKey: CLOUDFLARE_QUERY_KEY,
    queryFn: getCloudflareSettings,
    retry: false,
    staleTime: 0,
  })
  // Reuse the system-info instance directory: it already reports each node's
  // public IPv4 and where that address came from (INSTANCE_PUBLIC_IP or the
  // trace URL). The settings page flags the online nodes that still need a
  // working source without opening System Info.
  const instancesQuery = useQuery({
    queryKey: ['system-info', 'instances'],
    queryFn: async () => {
      const res = await listSystemInstances()
      if (!res.success || !Array.isArray(res.data)) return []
      return res.data
    },
    retry: false,
    staleTime: 30_000,
    meta: { errorToast: false },
  })
  const defaults = useMemo(
    () => (settingsQuery.data ? settingsToForm(settingsQuery.data) : undefined),
    [settingsQuery.data]
  )
  const form = useForm<CloudflareFormValues>({
    resolver: zodResolver(translatedSettingsSchema),
    defaultValues: defaults ?? {
      enabled: false,
      zone_id: '',
      record_name: '',
      trace_url: DEFAULT_TRACE_URL,
      probe_mode: 'origin_ca',
      port: 443,
      token_configured: false,
      revision: '',
      token: '',
      unbind: false,
    },
  })
  useResetForm(form, defaults)

  const saveMutation = useMutation({
    mutationFn: saveCloudflareSettings,
    onSuccess: async (settings) => {
      queryClient.setQueryData(CLOUDFLARE_QUERY_KEY, settings)
      form.reset(settingsToForm(settings))
      toast.success(t('Cloudflare settings saved'))
    },
    onError: (error) => handleServerError(error, t('Operation failed')),
  })
  const testMutation = useMutation({
    mutationFn: testCloudflareConnection,
    onSuccess: () => toast.success(t('Cloudflare DNS records are readable.')),
    onError: (error) => handleServerError(error, t('Connection failed')),
  })

  const buildRequestBody = (
    values: CloudflareFormValues,
    includeToken: boolean,
    includeUnbind: boolean
  ): string => {
    const body = {
      enabled: values.enabled,
      zone_id: values.zone_id.trim(),
      record_name: values.record_name.trim().replace(/\.$/, '').toLowerCase(),
      trace_url: values.trace_url.trim() || DEFAULT_TRACE_URL,
      probe_mode: values.probe_mode,
      port: values.port,
      token_configured: values.token_configured,
      revision: values.revision,
      ...(includeToken && values.token.trim() ? { token: values.token } : {}),
      ...(includeUnbind && values.unbind ? { unbind: true as const } : {}),
    }
    return JSON.stringify(body)
  }

  const verifyThen = async (
    values: CloudflareFormValues,
    scope: 'instance_dns.update' | 'instance_dns.test',
    operation: (bodyText: string, proofToken: string) => void
  ) => {
    const bodyText = buildRequestBody(
      values,
      true,
      scope === 'instance_dns.update'
    )
    let proof
    try {
      const digest = await digestInstanceDNSBody(bodyText)
      proof = await verification.requestVerification({
        scope,
        context: { digest },
        title: t(
          scope === 'instance_dns.update'
            ? 'Verify Cloudflare settings'
            : 'Verify Cloudflare connection test'
        ),
      })
    } catch (error) {
      handleServerError(
        error,
        t(
          scope === 'instance_dns.test'
            ? 'Connection failed'
            : 'Operation failed'
        )
      )
      return
    }
    if (!proof) return
    operation(bodyText, proof.proof_token)
  }

  const handleSave = form.handleSubmit(async (values) => {
    await verifyThen(values, 'instance_dns.update', (bodyText, proofToken) =>
      saveMutation.mutate({ bodyText, proofToken })
    )
  })

  const handleTest = form.handleSubmit(async (values) => {
    await verifyThen(values, 'instance_dns.test', (bodyText, proofToken) =>
      testMutation.mutate({ bodyText, proofToken })
    )
  })

  if (settingsQuery.isPending) {
    return (
      <div role='status' className='text-muted-foreground text-sm'>
        {t('Loading Cloudflare settings...')}
      </div>
    )
  }
  if (settingsQuery.isError || !settingsQuery.data) {
    return (
      <ErrorState
        title={t('Failed to load settings')}
        description={
          settingsQuery.error instanceof Error &&
          settingsQuery.error.message !== t('Failed to load settings')
            ? settingsQuery.error.message
            : undefined
        }
        onRetry={() => void settingsQuery.refetch()}
      />
    )
  }

  const settings = settingsQuery.data
  const isBusy =
    saveMutation.isPending || testMutation.isPending || verification.isActive

  return (
    <>
      <SettingsSection title={t('Cloudflare DNS rotation')}>
        <SettingsCard
          title={t('Cloudflare DNS rotation')}
          description={t(
            'Manage the Cloudflare A record used to distribute new connections across verified instances.'
          )}
        >
          <Form {...form}>
            <SettingsForm
              onSubmit={(event) => {
                event.preventDefault()
                void handleSave()
              }}
              autoComplete='off'
            >
              <SettingsPageFormActions
                onSave={() => void handleSave()}
                isSaving={saveMutation.isPending}
                isSaveDisabled={isBusy && !saveMutation.isPending}
                saveLabel='Save Cloudflare settings'
              />
              <PublicIpSource
                enabled={settings.enabled}
                instances={instancesQuery.data}
              />
              <FormField
                control={form.control}
                name='enabled'
                render={({ field }) => (
                  <FormItem className='flex flex-row items-center justify-between gap-4 rounded-lg border p-3 lg:col-span-2'>
                    <div className='space-y-1'>
                      <FormLabel>
                        {t('Enable Cloudflare DNS rotation')}
                      </FormLabel>
                      <FormDescription>
                        {t(
                          'When disabled, instance health checks do not change DNS records.'
                        )}
                      </FormDescription>
                    </div>
                    <FormControl>
                      <Switch
                        checked={field.value}
                        onCheckedChange={field.onChange}
                        aria-label={t('Enable Cloudflare DNS rotation')}
                      />
                    </FormControl>
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='zone_id'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Cloudflare Zone ID')}</FormLabel>
                    <FormControl>
                      <Input autoComplete='off' {...field} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='record_name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Proxy record name')}</FormLabel>
                    <FormControl>
                      <Input
                        autoComplete='off'
                        placeholder='api.example.com'
                        {...field}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='probe_mode'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Instance probe mode')}</FormLabel>
                    <Select
                      items={{
                        origin_ca: t('Cloudflare Origin CA'),
                        public: t('Publicly trusted certificate'),
                        direct: t('Direct HTTP probe'),
                      }}
                      value={field.value}
                      onValueChange={(value) => {
                        if (value) field.onChange(value as InstanceProbeMode)
                      }}
                    >
                      <FormControl>
                        <SelectTrigger aria-label={t('Instance probe mode')}>
                          <SelectValue />
                        </SelectTrigger>
                      </FormControl>
                      <SelectContent>
                        <SelectGroup>
                          <SelectItem value='origin_ca'>
                            {t('Cloudflare Origin CA')}
                          </SelectItem>
                          <SelectItem value='public'>
                            {t('Publicly trusted certificate')}
                          </SelectItem>
                          <SelectItem value='direct'>
                            {t('Direct HTTP probe')}
                          </SelectItem>
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                    <FormDescription>
                      {t(
                        'Direct HTTP connects to the instance IPv4 on the specified port.'
                      )}
                    </FormDescription>
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='port'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Probe port')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={1}
                        max={65535}
                        inputMode='numeric'
                        {...field}
                        onChange={(event) =>
                          field.onChange(Number(event.target.value))
                        }
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Used for direct HTTP probes; HTTPS probe modes use port 443.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='trace_url'
                render={({ field }) => (
                  <FormItem className='lg:col-span-2'>
                    <FormLabel>{t('Public IPv4 discovery URL')}</FormLabel>
                    <FormControl>
                      <Input
                        type='url'
                        inputMode='url'
                        autoComplete='url'
                        {...field}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'HTTPS endpoint used only when rotation is enabled and INSTANCE_PUBLIC_IP is not set.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='token'
                render={({ field }) => (
                  <FormItem className='lg:col-span-2'>
                    <FormLabel>{t('Cloudflare API token')}</FormLabel>
                    <FormControl>
                      <Input
                        type='password'
                        autoComplete='new-password'
                        placeholder={
                          settings.token_configured
                            ? t('Token is configured; leave blank to keep it')
                            : t('Enter a zone-scoped DNS token')
                        }
                        {...field}
                        onChange={(event) => {
                          field.onChange(event.target.value)
                          if (event.target.value) form.setValue('unbind', false)
                        }}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'The token is never returned by the API. Use a token limited to DNS read and write for this zone.'
                      )}
                    </FormDescription>
                    <FormMessage />
                    {settings.token_configured && !settings.enabled && (
                      <Button
                        type='button'
                        variant='outline'
                        size='sm'
                        onClick={() => setUnbindConfirmationOpen(true)}
                        disabled={isBusy || form.watch('enabled')}
                      >
                        {t('Unbind Cloudflare token')}
                      </Button>
                    )}
                  </FormItem>
                )}
              />
              <div className='flex flex-wrap items-center gap-2 lg:col-span-2'>
                <Button
                  type='button'
                  variant='outline'
                  onClick={() => void handleTest()}
                  disabled={isBusy}
                >
                  {testMutation.isPending
                    ? t('Testing connection...')
                    : t('Test connection')}
                </Button>
                <span className='text-muted-foreground text-xs'>
                  {settings.token_configured
                    ? t('A Cloudflare token is configured.')
                    : t('No Cloudflare token is configured.')}
                </span>
              </div>
            </SettingsForm>
          </Form>
        </SettingsCard>
      </SettingsSection>
      <ConfirmDialog
        open={unbindConfirmationOpen}
        onOpenChange={setUnbindConfirmationOpen}
        title={t('Unbind Cloudflare token')}
        desc={t(
          'Remove the stored Cloudflare token? DNS updates will stop until a new token is saved.'
        )}
        destructive
        handleConfirm={() => {
          form.setValue('token', '')
          form.setValue('unbind', true)
          setUnbindConfirmationOpen(false)
          void handleSave()
        }}
      />
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
