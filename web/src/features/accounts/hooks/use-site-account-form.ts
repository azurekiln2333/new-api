import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useForm, type UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { handleServerError } from '@/lib/handle-server-error'

import { saveAccount } from '../api'
import {
  siteAccountDefaults,
  siteAccountMissingCredential,
  siteAccountPayload,
  siteAccountSavedSecrets,
  siteAccountSchema,
  type SiteAccountForm,
  type SiteAccountPlatform,
} from '../lib/site-account'
import type { Account } from '../types'
import { useAccountRequestScope } from './use-account-request-scope'

export type SiteAccountController = {
  t: ReturnType<typeof useTranslation>['t']
  form: UseFormReturn<SiteAccountForm>
  platform: SiteAccountPlatform
  type: string
  step: number
  setStep: (step: number) => void
  pending: boolean
  onNext: () => void
  onChangeConnection: (value: string) => void
  onSubmit: () => void
}

/**
 * Three-step site account form controller: platform, connection method,
 * details. Shared by the accounts drawer and the channel check-in panel.
 */
export function useSiteAccountForm(props: {
  platform: SiteAccountPlatform
  siteUrl?: string
  account?: Account
  onSaved: () => void
}): SiteAccountController {
  const { t } = useTranslation()
  const client = useQueryClient()
  const scope = useAccountRequestScope()
  const [step, setStep] = useState(props.account ? 2 : 0)
  const [seed] = useState(() => props)
  const editing = Boolean(seed.account)
  const savedSecrets = siteAccountSavedSecrets(seed.account)
  const schema = siteAccountSchema(t, { editing, saved: savedSecrets })
  const form = useForm<SiteAccountForm>({
    resolver: zodResolver(schema),
    defaultValues: siteAccountDefaults(
      seed.platform,
      seed.account,
      seed.siteUrl ?? ''
    ),
  })
  const platform = form.watch('platform')
  const type = form.watch('type')

  const mutation = useMutation({
    mutationFn: async () => {
      const values = schema.parse(form.getValues())
      const owner = scope.begin()
      try {
        if (!owner.isCurrent()) return null
        const saved = await saveAccount(
          siteAccountPayload(values, {
            editing,
            account: seed.account,
          }),
          seed.account?.id,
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
      void client.invalidateQueries({ queryKey: scope.queryKey })
      void client.invalidateQueries({
        queryKey: ['channel-checkin', 'accounts'],
      })
      seed.onSaved()
    },
    retry: false,
    meta: { errorToast: false },
  })

  function changeConnection(value: string): void {
    form.setValue('type', value as SiteAccountForm['type'], {
      shouldDirty: true,
    })
    form.setValue('password', '')
    form.setValue('username', '')
    form.setValue('email', '')
    form.setValue('user_id', '')
    form.setValue('access_token', '')
    form.setValue('refresh_token', '')
    form.setValue('totp', '')
    form.clearErrors()
  }

  async function nextStep(): Promise<void> {
    if (step === 0) {
      if (await form.trigger('platform')) setStep(1)
      return
    }
    const values = form.getValues()
    const missing = siteAccountMissingCredential(
      values.platform,
      values.type,
      values,
      editing ? { editing: true, saved: savedSecrets } : undefined
    )
    if (missing) {
      form.setError(missing as keyof SiteAccountForm, {
        message: t('Account credentials are required'),
      })
      return
    }
    if (!(await form.trigger('name'))) return
    setStep(2)
  }

  return {
    t,
    form,
    platform,
    type,
    step,
    setStep,
    pending: mutation.isPending,
    onChangeConnection: changeConnection,
    onNext: () => {
      void nextStep()
    },
    onSubmit: () => {
      void form.handleSubmit(() => {
        const missing = siteAccountMissingCredential(
          form.getValues('platform'),
          form.getValues('type'),
          form.getValues(),
          editing ? { editing: true, saved: savedSecrets } : undefined
        )
        if (missing) {
          form.setError(missing as keyof SiteAccountForm, {
            message: t('Account credentials are required'),
          })
          return
        }
        mutation.mutate()
      })()
    },
  }
}
