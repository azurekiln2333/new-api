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
import { useEffect, useMemo, useRef } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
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
import { STATUS_QUERY_KEY, STATUS_STORAGE_KEY } from '@/lib/status-query'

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

type BotProtectionDefaults = {
  TurnstileCheckEnabled: boolean
  TurnstileSiteKey?: string
  TurnstileSecretKey?: string
}

type BotProtectionSectionProps = {
  defaultValues: BotProtectionDefaults
}

// Field keys the user can edit; the secret is never echoed or cached.
const editableFields = ['TurnstileCheckEnabled', 'TurnstileSiteKey'] as const

const withoutSecret = (values: BotProtectionFormValues) => ({
  TurnstileCheckEnabled: Boolean(values.TurnstileCheckEnabled),
  TurnstileSiteKey: values.TurnstileSiteKey ?? '',
})

export function BotProtectionSection({
  defaultValues,
}: BotProtectionSectionProps) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const queryClient = useQueryClient()
  // The options endpoint redacts keys ending in "Key" (including the public
  // Turnstile site key), so the saved public value comes from /api/status and
  // is patched locally after a successful save. The secret stays write-only.
  const { status } = useStatus()
  const statusSiteKey =
    typeof status?.turnstile_site_key === 'string'
      ? status.turnstile_site_key
      : undefined
  const resolvedDefaults = useMemo(
    () => ({
      TurnstileCheckEnabled: defaultValues.TurnstileCheckEnabled,
      TurnstileSiteKey: defaultValues.TurnstileSiteKey || statusSiteKey || '',
      // The options echo never returns the secret; the input stays empty.
      TurnstileSecretKey: '',
    }),
    [defaultValues, statusSiteKey]
  )

  const form = useForm<BotProtectionFormValues>({
    resolver: zodResolver(botProtectionSchema),
    defaultValues: resolvedDefaults,
  })
  // The saved values the form is compared against. It follows the options
  // echo and the public status key, and after a save holds exactly what was
  // submitted so a late status response cannot revert it.
  const baselineRef = useRef<BotProtectionFormValues>(resolvedDefaults)
  const baselineSerializedRef = useRef(
    JSON.stringify(withoutSecret(resolvedDefaults))
  )
  // The last submitted values, kept until their echo arrives.
  const submittedRef = useRef<BotProtectionFormValues | null>(null)
  const dirtyRef = useRef(false)
  dirtyRef.current = form.formState.isDirty

  const onSubmit = async (data: BotProtectionFormValues) => {
    const submitted = withoutSecret(data)
    const updates: Array<readonly [string, string | boolean]> = editableFields
      .filter((key) => submitted[key] !== baselineRef.current[key])
      .map((key) => [key, submitted[key]] as const)
    if (data.TurnstileSecretKey) {
      updates.push(['TurnstileSecretKey', data.TurnstileSecretKey])
    }
    if (updates.length === 0) {
      // Re-entering the same secret after the baseline still saves it.
      toast.info(t('No changes to save'))
      return
    }
    // Enabling Turnstile goes last so both keys are stored first.
    const orderedUpdates = [
      ...updates.filter(([key]) => key !== 'TurnstileCheckEnabled'),
      ...updates.filter(([key]) => key === 'TurnstileCheckEnabled'),
    ]

    try {
      await updateOption.mutateAsync(
        orderedUpdates.map(([key, value]) => ({
          key,
          value: typeof value === 'boolean' ? value : (value ?? ''),
        }))
      )
    } catch {
      // The mutation reports the error; the draft stays available for retry.
      return
    }
    const saved: BotProtectionFormValues = {
      ...submitted,
      // Keep what was submitted so a redacted echo or a stale status response
      // cannot revert the saved values; the secret is never echoed or kept in
      // the form after it is submitted.
      TurnstileSecretKey: '',
    }
    baselineRef.current = saved
    submittedRef.current = saved
    baselineSerializedRef.current = JSON.stringify(submitted)
    form.reset(saved)
    // The echo keeps the site key redacted. Patch the shared status so the
    // saved public value is shown again without refetching the options,
    // even when no status snapshot was cached yet.
    queryClient.setQueryData<Record<string, unknown> | null>(
      STATUS_QUERY_KEY,
      (previous) => ({
        ...(previous ?? {}),
        turnstile_site_key: submitted.TurnstileSiteKey,
      })
    )
    const cached =
      queryClient.getQueryData<Record<string, unknown>>(STATUS_QUERY_KEY)
    if (cached) {
      try {
        window.localStorage.setItem(STATUS_STORAGE_KEY, JSON.stringify(cached))
      } catch {
        /* Storage may be disabled. */
      }
    }
  }

  // A saved value stays pinned until the server echoes a different one.
  useEffect(() => {
    const serialized = JSON.stringify(withoutSecret(resolvedDefaults))
    if (serialized === baselineSerializedRef.current) return
    const pinned = submittedRef.current
    submittedRef.current = null
    if (pinned && serialized === baselineSerializedRef.current) {
      // Our own save (or a redacted echo of it, which omits the same public
      // fields) keeps the secret that was submitted with it.
      return
    }
    baselineRef.current = resolvedDefaults
    baselineSerializedRef.current = serialized
    // A late echo only refills a clean form; unsaved edits stay intact.
    if (dirtyRef.current) return
    form.reset(resolvedDefaults)
  }, [resolvedDefaults, form])
  return (
    <SettingsSection title={t('Bot Protection')}>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)} autoComplete='off'>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={updateOption.isPending}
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
