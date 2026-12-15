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
import { useEffect, useRef } from 'react'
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
import { Switch } from '@/components/ui/switch'
import { useStatus } from '@/hooks/use-status'
import { STATUS_QUERY_KEY, type StatusData } from '@/lib/status-query'

import { FormNavigationGuard } from '../components/form-navigation-guard'
import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'

const botProtectionSchema = z.object({
  TurnstileCheckEnabled: z.boolean(),
  TurnstileSiteKey: z.string().optional(),
  TurnstileSecretKey: z.string().optional(),
})

type BotProtectionFormValues = z.infer<typeof botProtectionSchema>

type BotProtectionSectionProps = {
  defaultValues: BotProtectionFormValues
}

export function BotProtectionSection({
  defaultValues,
}: BotProtectionSectionProps) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const queryClient = useQueryClient()
  const confirmedSiteKey = useRef<string | undefined>(undefined)
  const { status } = useStatus()
  // The options endpoint redacts *Key values, including the public site key.
  // Read that public value from status without changing unrelated Security
  // sections or replacing fields the administrator has already edited.
  const siteKey = status?.turnstile_site_key
  const savedEnabled = defaultValues.TurnstileCheckEnabled
  const savedSiteKey = typeof siteKey === 'string' ? siteKey : defaultValues.TurnstileSiteKey
  const savedSecretKey = defaultValues.TurnstileSecretKey
  const form = useForm<BotProtectionFormValues>({
    resolver: zodResolver(botProtectionSchema),
    defaultValues: { ...defaultValues, TurnstileSiteKey: savedSiteKey },
  })
  // Subscribe to dirty fields so react-hook-form can preserve them when a
  // delayed status response supplies the public key.
  const isDirty = Object.keys(form.formState.dirtyFields).length > 0

  useEffect(() => {
    let publicSiteKey = savedSiteKey
    if (confirmedSiteKey.current !== undefined) {
      if (savedSiteKey === confirmedSiteKey.current) {
        confirmedSiteKey.current = undefined
      } else {
        // A read started before the successful PUT is not an acknowledgment of
        // that save. Retain its confirmed value until status catches up.
        publicSiteKey = confirmedSiteKey.current
      }
    }
    form.reset({
      TurnstileCheckEnabled: savedEnabled,
      TurnstileSiteKey: publicSiteKey,
      TurnstileSecretKey: savedSecretKey,
    }, { keepDirtyValues: true })
  }, [savedEnabled, savedSiteKey, savedSecretKey, form])

  const onSubmit = async (data: BotProtectionFormValues) => {
    const updates = Object.entries(data).filter(
      ([key, value]) =>
        value !== form.formState.defaultValues?.[key as keyof BotProtectionFormValues]
    )
    const turnstileEnableUpdate = updates.find(
      ([key, value]) => key === 'TurnstileCheckEnabled' && value === true
    )
    const orderedUpdates = turnstileEnableUpdate
      ? [
          ...updates.filter(([key]) => key !== 'TurnstileCheckEnabled'),
          turnstileEnableUpdate,
        ]
      : updates

    try {
      await updateOption.mutateAsync(
        orderedUpdates.map(([key, value]) => ({ key, value: value ?? '' }))
      )
      const savedKey = updates.find(([key]) => key === 'TurnstileSiteKey')
      if (savedKey) {
        const confirmed = String(savedKey[1] ?? '')
        confirmedSiteKey.current = queryClient.getQueryData<StatusData>(STATUS_QUERY_KEY)?.turnstile_site_key === confirmed
          ? undefined
          : confirmed
      }
      // Status can finish loading while this PUT is pending. Preserve its
      // public-key hydration rather than resetting to the submit-time snapshot.
      form.reset(form.getValues())
    } catch {
      // The mutation reports the failure. Retain the draft for retry.
    }
  }

  return (
    <SettingsSection title={t('Bot Protection')}>
      <FormNavigationGuard when={isDirty} />
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)} autoComplete='off'>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={form.formState.isSubmitting || updateOption.isPending}
          />
          <FormField
            control={form.control}
            name='TurnstileCheckEnabled'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>{t('Enable Turnstile')}</FormLabel>
                  <FormDescription>
                    {t(
                      'Protect login and registration with Cloudflare Turnstile'
                    )}
                  </FormDescription>
                </SettingsSwitchContent>
                <FormControl>
                  <Switch
                    checked={field.value}
                    onCheckedChange={field.onChange}
                    disabled={form.formState.isSubmitting}
                  />
                </FormControl>
              </SettingsSwitchItem>
            )}
          />

          <FormField
            control={form.control}
            name='TurnstileSiteKey'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Site Key')}</FormLabel>
                <FormControl>
                  <Input
                    placeholder={t('Your Turnstile site key')}
                    autoComplete='off'
                    disabled={form.formState.isSubmitting}
                    {...field}
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='TurnstileSecretKey'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Secret Key')}</FormLabel>
                <FormControl>
                  <Input
                    type='password'
                    placeholder={t('Your Turnstile secret key')}
                    autoComplete='new-password'
                    disabled={form.formState.isSubmitting}
                    {...field}
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
