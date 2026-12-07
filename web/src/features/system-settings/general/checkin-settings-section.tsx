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
import i18next from 'i18next'
import type { Resolver } from 'react-hook-form'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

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
import { Switch } from '@/components/ui/switch'
import { getCurrencyLabel } from '@/lib/currency'
import {
  formatNumber,
  getEditableQuotaStep,
  parseQuotaFromDollars,
  quotaUnitsToEditableAmount,
} from '@/lib/format'

import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'

// The option values stay raw quota integers; the inputs edit them as balance
// amounts in the configured display currency, like the redemption-code form.
const schema = z
  .object({
    enabled: z.boolean(),
    minAmount: z.coerce.number().min(0),
    maxAmount: z.coerce.number().min(0),
  })
  .refine((values) => values.minAmount <= values.maxAmount, {
    error: () => i18next.t('The minimum must not exceed the maximum'),
    path: ['minAmount'],
  })

type Values = z.infer<typeof schema>

export function CheckinSettingsSection({
  defaultValues,
}: {
  defaultValues: {
    enabled: boolean
    minQuota: number
    maxQuota: number
  }
}) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const currencyLabel = getCurrencyLabel()
  const quotaStep = getEditableQuotaStep()

  const form = useForm<Values>({
    resolver: zodResolver(schema) as unknown as Resolver<Values>,
    defaultValues: {
      enabled: defaultValues.enabled,
      minAmount: quotaUnitsToEditableAmount(defaultValues.minQuota),
      maxAmount: quotaUnitsToEditableAmount(defaultValues.maxQuota),
    },
  })

  const { isDirty, isSubmitting } = form.formState
  const enabled = useWatch({ control: form.control, name: 'enabled' })
  const minAmount = useWatch({ control: form.control, name: 'minAmount' })
  const maxAmount = useWatch({ control: form.control, name: 'maxAmount' })
  // Both directions go through the shared helpers so the stored quota is the
  // same integer the backend already reads (`checkin_setting.min_quota`).
  const minQuota = parseQuotaFromDollars(Number(minAmount) || 0)
  const maxQuota = parseQuotaFromDollars(Number(maxAmount) || 0)

  async function onSubmit(values: Values) {
    const updates: Array<{ key: string; value: string }> = []
    const nextMinQuota = parseQuotaFromDollars(values.minAmount)
    const nextMaxQuota = parseQuotaFromDollars(values.maxAmount)

    if (values.enabled !== defaultValues.enabled) {
      updates.push({
        key: 'checkin_setting.enabled',
        value: String(values.enabled),
      })
    }

    if (nextMinQuota !== defaultValues.minQuota) {
      updates.push({
        key: 'checkin_setting.min_quota',
        value: String(nextMinQuota),
      })
    }

    if (nextMaxQuota !== defaultValues.maxQuota) {
      updates.push({
        key: 'checkin_setting.max_quota',
        value: String(nextMaxQuota),
      })
    }

    if (updates.length === 0) {
      toast.info(t('No changes to save'))
      return
    }

    await updateOption.mutateAsync(updates)

    form.reset(values)
  }

  return (
    <SettingsSection title={t('Check-in Settings')}>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)} autoComplete='off'>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={updateOption.isPending || isSubmitting}
            isSaveDisabled={!isDirty}
            saveLabel='Save check-in settings'
          />
          <FormField
            control={form.control}
            name='enabled'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>{t('Enable check-in feature')}</FormLabel>
                  <FormDescription>
                    {t(
                      'Allow users to check in daily for random quota rewards'
                    )}
                  </FormDescription>
                </SettingsSwitchContent>
                <FormControl>
                  <Switch
                    checked={field.value}
                    onCheckedChange={field.onChange}
                    disabled={updateOption.isPending || isSubmitting}
                  />
                </FormControl>
              </SettingsSwitchItem>
            )}
          />

          {enabled && (
            <div className='grid gap-6 sm:grid-cols-2'>
              <FormField
                control={form.control}
                name='minAmount'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Minimum check-in reward')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={0}
                        step={quotaStep}
                        placeholder={t('Enter the reward in {{currency}}', {
                          currency: currencyLabel,
                        })}
                        value={field.value ?? ''}
                        onChange={(event) =>
                          field.onChange(
                            Number.parseFloat(event.target.value) || 0
                          )
                        }
                        name={field.name}
                        onBlur={field.onBlur}
                        ref={field.ref}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Smallest random reward per check-in, in {{currency}}. Equivalent to {{quota}}.',
                        {
                          currency: currencyLabel,
                          quota: formatNumber(minQuota),
                        }
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='maxAmount'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Maximum check-in reward')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={0}
                        step={quotaStep}
                        placeholder={t('Enter the reward in {{currency}}', {
                          currency: currencyLabel,
                        })}
                        value={field.value ?? ''}
                        onChange={(event) =>
                          field.onChange(
                            Number.parseFloat(event.target.value) || 0
                          )
                        }
                        name={field.name}
                        onBlur={field.onBlur}
                        ref={field.ref}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Largest random reward per check-in, in {{currency}}. Equivalent to {{quota}}.',
                        {
                          currency: currencyLabel,
                          quota: formatNumber(maxQuota),
                        }
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </div>
          )}
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
