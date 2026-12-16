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
import { useQuery } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Field, FieldDescription, FieldLabel } from '@/components/ui/field'
import { Textarea } from '@/components/ui/textarea'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { SettingsCard } from '../components/settings-card'
import { SettingsSwitchField } from '../components/settings-form-layout'
import { SettingsSection } from '../components/settings-section'
import { getPolicyConfig } from './api'
import { useSavePolicy } from './use-save-policy'

const MAX_DISABLED_MESSAGE_CHARACTERS = 1024
const RELAY_API_ENABLED_OPTION = 'RelayApiEnabled'
const RELAY_API_DISABLED_MESSAGE_OPTION = 'RelayApiDisabledMessage'

export function ExternalApiSection() {
  const { t, i18n } = useTranslation()
  const role = useAuthStore((state) => state.auth.user?.role)
  const canEdit = role === ROLE.SUPER_ADMIN
  const language = i18n.resolvedLanguage || i18n.language || 'en'
  const query = useQuery({
    queryKey: ['request-policy'],
    queryFn: ({ signal }) => getPolicyConfig(language, signal),
    staleTime: 0,
    meta: { errorToast: false },
  })
  const save = useSavePolicy()
  const [messageDraft, setMessageDraft] = useState<string | null>(null)
  const [confirmOpen, setConfirmOpen] = useState(false)

  useEffect(() => {
    setMessageDraft(null)
  }, [language])

  if (query.isPending) return <LoadingState />
  if (query.isError) {
    return (
      <ErrorState
        title={t('Failed to load settings')}
        onRetry={() => void query.refetch()}
      />
    )
  }

  const options = query.data.options
  const enabled = options[RELAY_API_ENABLED_OPTION] !== 'false'
  const savedMessage = options[RELAY_API_DISABLED_MESSAGE_OPTION] ?? ''
  const message = messageDraft ?? savedMessage
  const messageCharacters = [...message].length
  const messageTooLong = messageCharacters > MAX_DISABLED_MESSAGE_CHARACTERS
  const messageChanged = messageDraft !== null && message !== savedMessage
  const saving = save.isPending

  const applyEnabled = (next: boolean) => {
    save.mutate({ [RELAY_API_ENABLED_OPTION]: next ? 'true' : 'false' })
  }

  const handleSwitch = (checked: boolean) => {
    if (!canEdit || saving) return
    if (checked) {
      applyEnabled(true)
      return
    }
    save.reset()
    setConfirmOpen(true)
  }

  const saveMessage = () => {
    if (messageTooLong) return
    save.mutate({ [RELAY_API_DISABLED_MESSAGE_OPTION]: message.trim() })
  }

  return (
    <SettingsSection title={t('External API')}>
      <div className='text-muted-foreground space-y-2 text-sm'>
        <p>
          {t(
            'When turned off, every external relay endpoint returns HTTP 503 with the message below. The admin console and Playground stay available, and administrators can still call the external API.'
          )}
        </p>
        <p>
          {t(
            'The switch takes effect on all nodes within one option sync cycle.'
          )}
        </p>
      </div>
      <SettingsCard title={t('External API access')} className='shadow-none'>
        <SettingsSwitchField
          controlId='relay-api-enabled'
          checked={enabled}
          onCheckedChange={handleSwitch}
          disabled={!canEdit || saving}
          label={
            enabled
              ? t('External API is open')
              : t('External API is turned off')
          }
        />
        <Field data-invalid={messageTooLong}>
          <FieldLabel htmlFor='relay-api-disabled-message'>
            {t('Message shown when the external API is turned off')}
          </FieldLabel>
          <Textarea
            id='relay-api-disabled-message'
            value={message}
            disabled={!canEdit || saving}
            aria-invalid={messageTooLong}
            onChange={(event) => {
              setMessageDraft(event.target.value)
              save.reset()
            }}
          />
          <FieldDescription>
            {t('Leave empty to use the built-in default message.')} (
            {messageCharacters}/{MAX_DISABLED_MESSAGE_CHARACTERS})
          </FieldDescription>
          {messageTooLong && (
            <p role='alert' className='text-destructive text-sm'>
              {t('Use at most 1024 characters.')}
            </p>
          )}
        </Field>
        <div className='flex justify-end'>
          <Button
            type='button'
            disabled={!canEdit || saving || !messageChanged || messageTooLong}
            onClick={saveMessage}
          >
            {t('Save Changes')}
          </Button>
        </div>
      </SettingsCard>
      <ConfirmDialog
        open={confirmOpen}
        onOpenChange={setConfirmOpen}
        title={t('Turn off the external API?')}
        desc={t(
          'All external relay requests will immediately receive HTTP 503 until you turn it back on. Administrators can still call the external API.'
        )}
        confirmText={t('Turn off')}
        destructive
        isLoading={saving}
        handleConfirm={() => {
          setConfirmOpen(false)
          applyEnabled(false)
        }}
      />
    </SettingsSection>
  )
}
