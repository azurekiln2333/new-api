import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { handleServerError } from '@/lib/handle-server-error'

import { savePolicyConfig } from './api'

export function useSavePolicy() {
  const client = useQueryClient()
  const { t, i18n } = useTranslation()
  return useMutation({
    mutationFn: (options: Record<string, string>) =>
      savePolicyConfig(
        options,
        i18n.resolvedLanguage || i18n.language || 'en'
      ),
    onSuccess: (data, options) => {
      client.setQueryData(['request-policy'], data)
      void client.invalidateQueries({ queryKey: ['system-options'] })
      void client.invalidateQueries({ queryKey: ['channel-ops'] })
      if ('channel_affinity_setting.rules' in options) {
        void client.invalidateQueries({ queryKey: ['channel-affinity-cache'] })
      }
      toast.success(t('Saved successfully'))
    },
    onError: (error) => handleServerError(error),
    meta: { errorToast: false },
  })
}
