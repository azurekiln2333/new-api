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
import { Link } from '@tanstack/react-router'
import i18next from 'i18next'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Field, FieldError, FieldLabel } from '@/components/ui/field'
import { Textarea } from '@/components/ui/textarea'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { SettingsCard } from '../components/settings-card'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import {
  getPolicyConfig,
  saveUpstreamErrorMessages,
  UPSTREAM_ERROR_CATEGORIES,
  type UpstreamErrorCategory,
  type UpstreamErrorMessageDescriptor,
} from './api'

const MAX_ERROR_MESSAGE_CHARACTERS = 1024

type Draft = {
  ownerIdentity: string
  edits: Partial<Record<UpstreamErrorCategory, string | null>>
}

type EditorMessage = {
  category: UpstreamErrorCategory
  message: string
  defaultMessage: string
  usesDefault: boolean
  error?: string
}

function effectiveMessages(
  descriptors: readonly UpstreamErrorMessageDescriptor[]
): Record<UpstreamErrorCategory, string> {
  return Object.fromEntries(
    descriptors.map((descriptor) => [
      descriptor.category,
      descriptor.effective_message || descriptor.default_message,
    ])
  ) as Record<UpstreamErrorCategory, string>
}

export function UpstreamErrorsSection() {
  const { t, i18n } = useTranslation()
  const queryClient = useQueryClient()
  const userId = useAuthStore((state) => state.auth.user?.id ?? null)
  const role = useAuthStore((state) => state.auth.user?.role)
  const sessionId = useAuthStore((state) => state.auth.session?.sid ?? null)
  const canEdit = role === ROLE.SUPER_ADMIN
  const language = i18n.resolvedLanguage || i18n.language || 'en'
  const identity = `${userId ?? 'anonymous'}:${sessionId ?? 'no-session'}`
  const requestIdentity = `${identity}:${language}`
  const queryKey = [
    'request-policy',
    'upstream-error-messages',
    userId,
    sessionId,
    language,
  ] as const
  const query = useQuery({
    queryKey,
    queryFn: ({ signal }) => getPolicyConfig(language, signal),
    staleTime: 0,
    meta: { errorToast: false },
  })
  const [draft, setDraft] = useState<Draft | null>(null)
  useEffect(() => {
    setDraft((previous) =>
      previous?.ownerIdentity === identity ? previous : null
    )
  }, [identity])
  const mutation = useMutation({
    mutationFn: (variables: {
      messages: Partial<Record<UpstreamErrorCategory, string>>
      language: string
      identity: string
    }) => saveUpstreamErrorMessages(variables.messages, variables.language),
    onSuccess: (data, variables) => {
      const auth = useAuthStore.getState().auth
      const currentLanguage =
        i18next.resolvedLanguage || i18next.language || 'en'
      const currentIdentity = `${auth.user?.id ?? 'anonymous'}:${auth.session?.sid ?? 'no-session'}:${currentLanguage}`
      if (currentIdentity !== variables.identity) return

      queryClient.setQueryData(queryKey, data)
      queryClient.setQueryData(['request-policy'], data)
      setDraft(null)
      toast.success(i18next.t('Saved successfully'))
      void queryClient.invalidateQueries({ queryKey: ['system-options'] })
    },
    meta: { errorToast: false },
  })

  if (query.isPending) return <LoadingState />
  if (query.isError) {
    return (
      <ErrorState
        title={t('Failed to load settings')}
        onRetry={() => void query.refetch()}
      />
    )
  }

  const descriptors = query.data.upstream_error_messages
  const baseline = effectiveMessages(descriptors)
  const defaults = Object.fromEntries(
    descriptors.map((descriptor) => [
      descriptor.category,
      descriptor.default_message,
    ])
  ) as Record<UpstreamErrorCategory, string>
  const currentValues = Object.fromEntries(
    descriptors.map((descriptor) => {
      const hasDraft =
        draft?.ownerIdentity === identity &&
        Object.prototype.hasOwnProperty.call(draft.edits, descriptor.category)
      const edited = hasDraft ? draft.edits[descriptor.category] : undefined
      let value = baseline[descriptor.category]
      if (hasDraft) {
        value = edited ?? descriptor.default_message
      }
      return [descriptor.category, value]
    })
  ) as Record<UpstreamErrorCategory, string>
  const messages: EditorMessage[] = descriptors.map((descriptor) => {
    const category = descriptor.category
    const message = currentValues[category] ?? descriptor.default_message
    const hasDraft =
      draft?.ownerIdentity === identity &&
      Object.prototype.hasOwnProperty.call(draft.edits, category)
    const usesDefault = hasDraft
      ? !message || message === descriptor.default_message
      : !descriptor.overridden
    const characterCount = [...message].length
    return {
      category,
      message,
      defaultMessage: descriptor.default_message,
      usesDefault,
      error:
        characterCount > MAX_ERROR_MESSAGE_CHARACTERS
          ? t('Use at most 1024 characters for each error message.')
          : undefined,
    }
  })
  const hasChanges = messages.some((message) => {
    const descriptor = descriptors.find(
      (item) => item.category === message.category
    )
    if (!descriptor) return false
    const hasDraft =
      draft?.ownerIdentity === identity &&
      Object.prototype.hasOwnProperty.call(draft.edits, message.category)
    const shouldOverride = hasDraft
      ? draft.edits[message.category] !== null &&
        Boolean(message.message) &&
        message.message !== descriptor.default_message
      : descriptor.overridden
    return (
      shouldOverride !== descriptor.overridden ||
      (shouldOverride && message.message !== descriptor.effective_message)
    )
  })

  const changeMessage = (category: string, value: string) => {
    if (
      !UPSTREAM_ERROR_CATEGORIES.includes(category as UpstreamErrorCategory)
    ) {
      return
    }
    const messageCategory = category as UpstreamErrorCategory
    setDraft((previous) => {
      const edits: Partial<Record<UpstreamErrorCategory, string | null>> = {
        ...(previous?.ownerIdentity === identity ? previous.edits : {}),
      }
      if (value === baseline[messageCategory]) {
        delete edits[messageCategory]
      } else if (value === defaults[messageCategory]) {
        edits[messageCategory] = null
      } else {
        edits[messageCategory] = value
      }
      return { ownerIdentity: identity, edits }
    })
    mutation.reset()
  }

  const restoreDefaults = () => {
    setDraft({
      ownerIdentity: identity,
      edits: Object.fromEntries(
        descriptors.map((descriptor) => [descriptor.category, null])
      ) as Record<UpstreamErrorCategory, null>,
    })
    mutation.reset()
  }

  const save = async () => {
    if (messages.some((message) => Boolean(message.error))) return
    const overrides: Partial<Record<UpstreamErrorCategory, string>> = {}
    for (const message of messages) {
      const descriptor = descriptors.find(
        (item) => item.category === message.category
      )
      const hasDraft =
        draft?.ownerIdentity === identity &&
        Object.prototype.hasOwnProperty.call(draft.edits, message.category)
      if (hasDraft) {
        const edited = draft.edits[message.category]
        if (edited !== null && edited && edited !== message.defaultMessage) {
          overrides[message.category] = edited
        }
      } else if (descriptor?.overridden) {
        overrides[message.category] = message.message
      }
    }
    try {
      await mutation.mutateAsync({
        messages: overrides,
        language,
        identity: requestIdentity,
      })
    } catch {
      // The failed save remains visible without replacing the editable draft.
    }
  }

  return (
    <UpstreamErrorsEditor
      messages={messages}
      canEdit={canEdit}
      hasChanges={hasChanges}
      hasOverrides={descriptors.some((descriptor) => descriptor.overridden)}
      isSaving={
        mutation.isPending && mutation.variables?.identity === requestIdentity
      }
      saveFailed={
        mutation.isError && mutation.variables?.identity === requestIdentity
      }
      onMessageChange={changeMessage}
      onRestoreDefaults={restoreDefaults}
      onSave={() => void save()}
    />
  )
}

type UpstreamErrorsEditorProps = {
  messages: readonly EditorMessage[]
  canEdit: boolean
  hasChanges: boolean
  hasOverrides: boolean
  isSaving: boolean
  saveFailed: boolean
  onMessageChange: (category: string, message: string) => void
  onRestoreDefaults: () => void
  onSave: () => void
}

function UpstreamErrorsEditor(props: UpstreamErrorsEditorProps) {
  const { t } = useTranslation()
  const [previewCategory, setPreviewCategory] = useState<string | null>(null)
  const preview = props.messages.find(
    (message) => message.category === previewCategory
  )
  const disabled = !props.canEdit || props.isSaving

  return (
    <SettingsSection title={t('Upstream error responses')}>
      <SettingsPageFormActions
        onSave={props.onSave}
        onReset={props.onRestoreDefaults}
        resetLabel='Restore defaults'
        isSaving={props.isSaving}
        isSaveDisabled={
          !props.canEdit ||
          !props.hasChanges ||
          props.messages.some((message) => Boolean(message.error))
        }
        isResetDisabled={
          !props.canEdit ||
          (props.messages.every((message) => message.usesDefault) &&
            !props.hasOverrides)
        }
      />
      <div className='text-muted-foreground space-y-2 text-sm'>
        <p>
          {t(
            'Customize filtered error messages without changing the upstream HTTP status.'
          )}
        </p>
        <p>
          {t(
            'Built-in defaults follow the client language. Custom messages use the exact text saved.'
          )}
        </p>
        <p>
          {t('Restore defaults changes the draft. Save Changes applies it.')}
        </p>
      </div>
      <div className='min-w-0 space-y-4'>
        {props.messages.map((message) => {
          const id = `upstream-error-message-${message.category}`
          return (
            <Field key={message.category} data-invalid={Boolean(message.error)}>
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <div className='flex min-w-0 flex-wrap items-center gap-2'>
                  <FieldLabel htmlFor={id}>
                    {t('Message for {{category}}', {
                      category: message.category,
                    })}
                  </FieldLabel>
                  <Badge variant='outline'>
                    {message.usesDefault ? t('Default') : t('Custom')}
                  </Badge>
                </div>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  aria-label={t('Preview {{category}}', {
                    category: message.category,
                  })}
                  onClick={() => setPreviewCategory(message.category)}
                >
                  {t('Preview')}
                </Button>
              </div>
              <Textarea
                id={id}
                value={message.message}
                disabled={disabled}
                aria-invalid={Boolean(message.error)}
                aria-describedby={message.error ? `${id}-error` : undefined}
                onChange={(event) =>
                  props.onMessageChange(message.category, event.target.value)
                }
              />
              {message.error && (
                <FieldError id={`${id}-error`}>{message.error}</FieldError>
              )}
            </Field>
          )
        })}
      </div>
      {props.saveFailed && (
        <p role='alert' className='text-destructive text-sm'>
          {t(
            'Failed to save upstream error messages. Your draft is unchanged.'
          )}
        </p>
      )}
      <SettingsCard title={t('Normal reply filtering')} className='shadow-none'>
        <div className='space-y-3 text-sm'>
          <p className='text-muted-foreground'>
            {t(
              'Use Check replies and Rejection message in request-filter. request-redact masks matched reply text with ***.'
            )}
          </p>
          <Link
            to='/request-processing'
            className='text-primary underline underline-offset-4'
          >
            {t('Request processing')}
          </Link>
        </div>
      </SettingsCard>
      <Dialog
        open={Boolean(preview)}
        onOpenChange={(open) => {
          if (!open) setPreviewCategory(null)
        }}
        title={t('Upstream error preview')}
        description={t(
          'This example uses HTTP 429. The actual upstream status is preserved.'
        )}
      >
        {preview && (
          <div className='min-w-0 space-y-3'>
            <p className='text-sm font-medium'>{t('JSON example')}</p>
            <pre className='bg-muted max-h-80 overflow-auto rounded-md p-3 text-xs break-words whitespace-pre-wrap'>
              {`HTTP/1.1 429\n\n${JSON.stringify(
                {
                  error: {
                    message: preview.message || preview.defaultMessage,
                  },
                  upstream_status: 429,
                },
                null,
                2
              )}`}
            </pre>
            <p className='text-sm font-medium'>{t('SSE example')}</p>
            <pre className='bg-muted max-h-80 overflow-auto rounded-md p-3 text-xs break-words whitespace-pre-wrap'>
              {`data: ${JSON.stringify({
                error: {
                  message: preview.message || preview.defaultMessage,
                },
                upstream_status: 429,
              })}\n\ndata: [DONE]\n\n`}
            </pre>
            <p className='text-sm font-medium'>{t('WebSocket example')}</p>
            <pre className='bg-muted max-h-80 overflow-auto rounded-md p-3 text-xs break-words whitespace-pre-wrap'>
              {JSON.stringify(
                {
                  type: 'error',
                  status: 429,
                  error: { message: preview.message || preview.defaultMessage },
                },
                null,
                2
              )}
            </pre>
            <p className='text-muted-foreground text-sm'>
              {t(
                'For streams and WebSockets, headers already sent stay unchanged.'
              )}
            </p>
          </div>
        )}
      </Dialog>
    </SettingsSection>
  )
}
