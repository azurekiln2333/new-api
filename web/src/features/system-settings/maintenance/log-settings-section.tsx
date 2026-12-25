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
import { zodResolver } from '@hookform/resolvers/zod'
import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useMemo } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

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
import { Separator } from '@/components/ui/separator'
import { Switch } from '@/components/ui/switch'

import {
  SettingsForm,
  SettingsFormGrid,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'
import { safeNumberFieldProps } from '../utils/numeric-field'
import { HistoryLogCleanup } from './history-log-cleanup'
import { LogStorageSummary } from './log-storage-summary'
import { ServerLogFiles } from './server-log-files'

const logSettingsSchema = z.object({
  LogConsumeEnabled: z.boolean(),
  log_setting: z.object({
    user_export_enabled: z.boolean(),
    max_range_days: z.number().int().min(1),
    retention_days: z.number().int().min(0).max(36500),
    usage_event_retention_days: z.number().int().min(0).max(36500),
    usage_event_cleanup_batch: z.number().int().min(1).max(2000),
    request_content_retention_days: z.number().int().min(0).max(36500),
    request_content_enabled: z.boolean(),
    request_content_capacity_bytes: z
      .number()
      .int()
      .min(0)
      .max(Number.MAX_SAFE_INTEGER),
    total_capacity_bytes: z.number().int().min(0).max(Number.MAX_SAFE_INTEGER),
    request_content_max_bytes: z.number().int().min(256).max(134217728),
    record_ip_enabled: z.boolean(),
  }),
  system_task_setting: z.object({
    retention_days: z.number().int().min(1),
  }),
})

type LogSettingsFormValues = z.infer<typeof logSettingsSchema>

type LogSettingsSectionProps = {
  defaultValues: {
    LogConsumeEnabled: boolean
    'log_setting.user_export_enabled': boolean
    'log_setting.max_range_days': number
    'log_setting.retention_days': number
    'log_setting.usage_event_retention_days': number
    'log_setting.usage_event_cleanup_batch': number
    'log_setting.request_content_retention_days': number
    'log_setting.request_content_enabled': boolean
    'log_setting.request_content_capacity_bytes': number
    'log_setting.total_capacity_bytes': number
    'log_setting.request_content_max_bytes': number
    'log_setting.record_ip_enabled': boolean
    'system_task_setting.retention_days': number
  }
  /**
   * Render only the modules the caller asks for. The security audit center
   * shows the IP-recording policy alone, so the admin policy lives in one
   * component instead of a second save path, while the maintenance page keeps
   * its full module list.
   */
  sections?: readonly LogSettingsSectionName[]
  /** Called after a non-empty option batch has been saved successfully. */
  onSaved?: () => void
}

type LogSettingsSectionName =
  | 'recording'
  | 'ip-recording'
  | 'search'
  | 'retention'
  | 'task-records'

// The full module list keeps the maintenance page's order and separators.
export function LogSettingsSection(props: LogSettingsSectionProps) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const queryClient = useQueryClient()
  const recordingTitleId = useId()
  const ipRecordingTitleId = useId()
  const searchTitleId = useId()
  const taskHistoryTitleId = useId()
  const retentionTitleId = useId()
  const sections = props.sections
  const show = (name: LogSettingsSectionName) =>
    !sections || sections.includes(name)
  const fullPage = !sections
  const formDefaults = useMemo<LogSettingsFormValues>(
    () => ({
      LogConsumeEnabled: props.defaultValues.LogConsumeEnabled,
      log_setting: {
        user_export_enabled:
          props.defaultValues['log_setting.user_export_enabled'],
        max_range_days: props.defaultValues['log_setting.max_range_days'],
        retention_days: props.defaultValues['log_setting.retention_days'],
        usage_event_retention_days:
          props.defaultValues['log_setting.usage_event_retention_days'],
        usage_event_cleanup_batch:
          props.defaultValues['log_setting.usage_event_cleanup_batch'],
        request_content_retention_days:
          props.defaultValues['log_setting.request_content_retention_days'],
        request_content_enabled:
          props.defaultValues['log_setting.request_content_enabled'],
        request_content_capacity_bytes:
          props.defaultValues['log_setting.request_content_capacity_bytes'],
        total_capacity_bytes:
          props.defaultValues['log_setting.total_capacity_bytes'],
        request_content_max_bytes:
          props.defaultValues['log_setting.request_content_max_bytes'],
        record_ip_enabled: props.defaultValues['log_setting.record_ip_enabled'],
      },
      system_task_setting: {
        retention_days:
          props.defaultValues['system_task_setting.retention_days'],
      },
    }),
    [props.defaultValues]
  )
  const form = useForm<LogSettingsFormValues>({
    resolver: zodResolver(logSettingsSchema),
    defaultValues: formDefaults,
  })

  useEffect(() => {
    form.reset(formDefaults)
  }, [formDefaults, form])

  const onSubmit = async (values: LogSettingsFormValues) => {
    const changes: [
      keyof LogSettingsSectionProps['defaultValues'],
      boolean | number,
    ][] = []
    if (show('recording')) {
      changes.push(['LogConsumeEnabled', values.LogConsumeEnabled])
    }
    if (show('search')) {
      changes.push(
        [
          'log_setting.user_export_enabled',
          values.log_setting.user_export_enabled,
        ],
        ['log_setting.max_range_days', values.log_setting.max_range_days]
      )
    }
    if (show('retention')) {
      changes.push(
        ['log_setting.retention_days', values.log_setting.retention_days],
        [
          'log_setting.usage_event_retention_days',
          values.log_setting.usage_event_retention_days,
        ],
        [
          'log_setting.usage_event_cleanup_batch',
          values.log_setting.usage_event_cleanup_batch,
        ],
        [
          'log_setting.request_content_retention_days',
          values.log_setting.request_content_retention_days,
        ],
        [
          'log_setting.request_content_enabled',
          values.log_setting.request_content_enabled,
        ],
        [
          'log_setting.request_content_capacity_bytes',
          values.log_setting.request_content_capacity_bytes,
        ],
        [
          'log_setting.total_capacity_bytes',
          values.log_setting.total_capacity_bytes,
        ],
        [
          'log_setting.request_content_max_bytes',
          values.log_setting.request_content_max_bytes,
        ]
      )
    }
    if (show('ip-recording')) {
      changes.push([
        'log_setting.record_ip_enabled',
        values.log_setting.record_ip_enabled,
      ])
    }
    if (show('task-records')) {
      changes.push([
        'system_task_setting.retention_days',
        values.system_task_setting.retention_days,
      ])
    }
    const updates = changes
      .filter(([key, value]) => value !== props.defaultValues[key])
      .map(([key, value]) => ({ key, value }))
    if (updates.length > 0) {
      await updateOption.mutateAsync(updates)
      props.onSaved?.()
    }
    void queryClient.invalidateQueries({ queryKey: ['log-storage-summary'] })
  }

  return (
    <SettingsSection title={t('Log Maintenance')} className='gap-6'>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={updateOption.isPending}
            saveLabel='Save log settings'
          />
          {show('recording') && (
            <div
              role='group'
              aria-labelledby={recordingTitleId}
              className='flex min-w-0 flex-col gap-4'
            >
              <h4 id={recordingTitleId} className='font-medium'>
                {t('Log recording')}
              </h4>
              <FormField
                control={form.control}
                name='LogConsumeEnabled'
                render={({ field }) => (
                  <SettingsSwitchItem>
                    <SettingsSwitchContent>
                      <FormLabel>{t('Record quota usage')}</FormLabel>
                      <FormDescription>
                        {t(
                          'Track per-request consumption to power usage analytics. Keeping this on increases database writes.'
                        )}
                      </FormDescription>
                    </SettingsSwitchContent>
                    <FormControl>
                      <Switch
                        checked={field.value}
                        onCheckedChange={field.onChange}
                      />
                    </FormControl>
                    <FormMessage />
                  </SettingsSwitchItem>
                )}
              />
            </div>
          )}

          {show('ip-recording') && (
            <>
              {show('recording') && <Separator />}
              <div
                role='group'
                aria-labelledby={ipRecordingTitleId}
                className='flex min-w-0 flex-col gap-4'
              >
                <h4 id={ipRecordingTitleId} className='font-medium'>
                  {t('IP recording')}
                </h4>
                <FormField
                  control={form.control}
                  name='log_setting.record_ip_enabled'
                  render={({ field }) => (
                    <SettingsSwitchItem>
                      <SettingsSwitchContent>
                        <FormLabel>{t('Record client IP address')}</FormLabel>
                        <FormDescription>
                          {t(
                            'Usage and error logs store the caller IP of every request. Users cannot turn this off.'
                          )}
                        </FormDescription>
                      </SettingsSwitchContent>
                      <FormControl>
                        <Switch
                          checked={field.value}
                          onCheckedChange={field.onChange}
                        />
                      </FormControl>
                      <FormMessage />
                    </SettingsSwitchItem>
                  )}
                />
              </div>
            </>
          )}

          {show('search') && (
            <>
              <Separator />
              <div
                role='group'
                aria-labelledby={searchTitleId}
                className='flex min-w-0 flex-col gap-4'
              >
                <h4 id={searchTitleId} className='font-medium'>
                  {t('Log search and export')}
                </h4>
                <SettingsFormGrid>
                  <FormField
                    control={form.control}
                    name='log_setting.user_export_enabled'
                    render={({ field }) => (
                      <SettingsSwitchItem>
                        <SettingsSwitchContent>
                          <FormLabel>
                            {t('Allow users to export logs')}
                          </FormLabel>
                          <FormDescription>
                            {t(
                              'Users can download their own logs from the usage log page. Administrators can always export.'
                            )}
                          </FormDescription>
                        </SettingsSwitchContent>
                        <FormControl>
                          <Switch
                            checked={field.value}
                            onCheckedChange={field.onChange}
                          />
                        </FormControl>
                        <FormMessage />
                      </SettingsSwitchItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='log_setting.max_range_days'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>
                          {t('Longest log time range (days)')}
                        </FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={1}
                            step={1}
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t(
                            'The longest time range a user can view at once in the logs and on the dashboard, and the longest range any export can cover.'
                          )}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                </SettingsFormGrid>
              </div>
            </>
          )}

          {show('retention') && (
            <>
              <Separator />
              <div
                role='group'
                aria-labelledby={retentionTitleId}
                className='flex min-w-0 flex-col gap-4'
              >
                <h4 id={retentionTitleId} className='font-medium'>
                  {t('Storage retention')}
                </h4>
                <p className='text-muted-foreground text-sm'>
                  {t(
                    'Zero keeps data forever. Request content expires independently; usage logs remain. Active tasks keep their content until finished. Shorter retention permanently deletes older data.'
                  )}
                </p>
                <SettingsFormGrid>
                  <FormField
                    control={form.control}
                    name='log_setting.retention_days'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Usage log retention (days)')}</FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={0}
                            max={36500}
                            step={1}
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='log_setting.usage_event_retention_days'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>
                          {t('Usage event detail retention (days)')}
                        </FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={0}
                            max={36500}
                            step={1}
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t(
                            'Usage events older than this are rolled into hourly totals and removed. Zero keeps every event. Totals remain unchanged; archived ranges keep hour granularity.'
                          )}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='log_setting.usage_event_cleanup_batch'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Usage event cleanup batch')}</FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={1}
                            max={2000}
                            step={1}
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t(
                            'Rows processed per short transaction while archiving. Smaller batches avoid long table locks.'
                          )}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='log_setting.request_content_retention_days'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>
                          {t('Request content retention (days)')}
                        </FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={0}
                            max={36500}
                            step={1}
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='log_setting.request_content_enabled'
                    render={({ field }) => (
                      <SettingsSwitchItem>
                        <SettingsSwitchContent>
                          <FormLabel>{t('Capture request content')}</FormLabel>
                        </SettingsSwitchContent>
                        <FormControl>
                          <Switch
                            checked={field.value}
                            onCheckedChange={field.onChange}
                          />
                        </FormControl>
                        <FormMessage />
                      </SettingsSwitchItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='log_setting.request_content_max_bytes'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>
                          {t('Request content limit (bytes)')}
                        </FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={256}
                            max={134217728}
                            step={1}
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                </SettingsFormGrid>
                <FormField
                  control={form.control}
                  name='log_setting.request_content_capacity_bytes'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>
                        {t('Request content capacity (GB)')}
                      </FormLabel>
                      <FormControl>
                        <Input
                          type='number'
                          min={0}
                          max={Number.MAX_SAFE_INTEGER / 1e9}
                          step='any'
                          name={field.name}
                          ref={field.ref}
                          onBlur={field.onBlur}
                          value={field.value / 1e9}
                          onChange={(event) => {
                            const gb = event.target.valueAsNumber
                            if (Number.isFinite(gb)) {
                              field.onChange(gb < 0 ? -1 : Math.round(gb * 1e9))
                            }
                          }}
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'Zero disables the capacity limit. 1 GB is 1,000,000,000 captured bytes. Capacity and day retention remove the oldest eligible content independently.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <FormField
                  control={form.control}
                  name='log_setting.total_capacity_bytes'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Total log capacity (GB)')}</FormLabel>
                      <FormControl>
                        <Input
                          type='number'
                          min={0}
                          max={Number.MAX_SAFE_INTEGER / 1e9}
                          step='any'
                          name={field.name}
                          ref={field.ref}
                          onBlur={field.onBlur}
                          value={field.value / 1e9}
                          onChange={(event) => {
                            const gb = event.target.valueAsNumber
                            if (Number.isFinite(gb)) {
                              field.onChange(gb < 0 ? -1 : Math.round(gb * 1e9))
                            }
                          }}
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'Zero disables the total limit. 1 GB is 1,000,000,000 bytes. When estimated usage is over the limit, the oldest original request content, then usage logs and usage event detail are removed until usage falls below 90% of the limit.'
                        )}{' '}
                        {t(
                          'Usage event detail from the last 7 days always stays. A longer usage event retention setting takes precedence.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <LogStorageSummary />
              </div>
            </>
          )}

          {show('task-records') && (
            <>
              <Separator />
              <div
                role='group'
                aria-labelledby={taskHistoryTitleId}
                className='flex min-w-0 flex-col gap-4'
              >
                <h4 id={taskHistoryTitleId} className='font-medium'>
                  {t('System task records')}
                </h4>
                <SettingsFormGrid>
                  <FormField
                    control={form.control}
                    name='system_task_setting.retention_days'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>
                          {t('Keep finished tasks for (days)')}
                        </FormLabel>
                        <FormControl>
                          <Input
                            type='number'
                            min={1}
                            step={1}
                            placeholder='30'
                            {...safeNumberFieldProps(field)}
                          />
                        </FormControl>
                        <FormDescription>
                          {t(
                            'Finished system tasks older than this are deleted automatically every day.'
                          )}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                </SettingsFormGrid>
              </div>
            </>
          )}
        </SettingsForm>
      </Form>

      {fullPage && (
        <>
          <Separator />

          <HistoryLogCleanup />

          <Separator />

          <ServerLogFiles />
        </>
      )}
    </SettingsSection>
  )
}
