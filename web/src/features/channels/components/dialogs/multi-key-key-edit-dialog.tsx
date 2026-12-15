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
import { Loader2 } from 'lucide-react'
import { useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { handleServerError } from '@/lib/handle-server-error'
import {
  getServerErrorMessage,
  getServerErrorSources,
} from '@/lib/server-error-message'

import type {
  KeyConcurrencyGroup,
  KeyStatus,
  MultiKeyConfigurationDraft,
} from '../../types'
import { MultiKeyConcurrencyEditor } from './multi-key-concurrency-editor'
import { MultiKeyModelsEditor } from './multi-key-models-editor'

const metadata = z
  .string()
  .refine((value) => [...value].length <= 255 && !value.includes('\0'))
const keyConfigurationSchema = z.object({
  name: metadata,
  secret: z
    .string()
    .refine(
      (value) =>
        !value.includes('\0') &&
        new TextEncoder().encode(value).length <= 65535 &&
        (value === '' || value.trim() !== '')
    ),
  remark: metadata,
  reason: z
    .string()
    .refine(
      (value) =>
        !value.includes('\0') && new TextEncoder().encode(value).length <= 65535
    ),
  upstream_protocol: z.enum(['inherit', 'messages', 'chat', 'responses']),
  max_concurrent_requests: z.number().int().min(0).max(1000000).nullable(),
  concurrency_group_id: z.string(),
  scope_mode: z.enum(['all', 'allowlist']),
  models: z.array(
    z
      .string()
      .refine((value) => [...value].length <= 255 && !/[\r\n\0,]/.test(value))
  ),
})
type KeyConfigurationForm = z.infer<typeof keyConfigurationSchema>

type MultiKeyKeyEditDialogProps = {
  channelId: number
  keyStatus: KeyStatus
  channelModels: string[]
  channelModelMapping?: string
  groups: KeyConcurrencyGroup[]
  protocolSupported: boolean
  isSaving: boolean
  disabled: boolean
  mappingOpen: boolean
  mappingContent: ReactNode
  mappingModelAdditions?: {
    revision: number
    models: string[]
    replace?: boolean
  }
  onEditMapping: (models: string[]) => void
  onHintClick: (from: string, to: string, models: string[]) => void
  onUpstreamModelsChange: (models: string[]) => void
  onCloseMapping: () => void
  onCancel: () => void
  onClosed: () => void
  onConflict: () => void
  onSave: (draft: MultiKeyConfigurationDraft) => Promise<void>
}

/** One draft and one submit boundary; child editors only report draft changes. */
export function MultiKeyKeyEditDialog(props: MultiKeyKeyEditDialogProps) {
  const { t } = useTranslation()
  const formId = useId()
  const mappingPaneRef = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    if (props.mappingOpen) mappingPaneRef.current?.focus()
  }, [props.mappingOpen])
  const form = useForm<KeyConfigurationForm>({
    resolver: zodResolver(keyConfigurationSchema),
    mode: 'onChange',
    defaultValues: {
      name: props.keyStatus.name ?? '',
      secret: '',
      remark: props.keyStatus.remark ?? '',
      reason: props.keyStatus.reason ?? '',
      upstream_protocol: props.keyStatus.upstream_protocol ?? 'inherit',
      max_concurrent_requests: props.keyStatus.max_concurrent_requests ?? null,
      concurrency_group_id: props.keyStatus.concurrency_group_id ?? '',
      scope_mode: props.keyStatus.models?.length
        ? 'allowlist'
        : (props.keyStatus.scope_mode ?? 'allowlist'),
      models: props.keyStatus.models ?? [],
    },
  })
  const values = form.watch()
  const [modelsInvalid, setModelsInvalid] = useState(false)
  const [modelsFetching, setModelsFetching] = useState(false)
  const [concurrencyValid, setConcurrencyValid] = useState(true)
  const busy = props.isSaving || form.formState.isSubmitting
  const disabled = busy || props.disabled
  const labels: Record<keyof KeyConfigurationForm, string> = {
    name: t('Name'),
    secret: t('Key'),
    remark: t('Remark'),
    reason: t('Disabled Reason'),
    upstream_protocol: t('Upstream protocol'),
    max_concurrent_requests: t('Concurrency limit'),
    concurrency_group_id: t('Concurrency group'),
    scope_mode: t('Allowed Models'),
    models: t('Models'),
  }
  const protocolOptions = [
    { value: 'inherit', label: t('Inherit existing routing') },
    { value: 'messages', label: t('Anthropic Messages (/v1/messages)') },
    { value: 'chat', label: t('Chat Completions only') },
    { value: 'responses', label: t('Responses only') },
  ]
  const errors = form.formState.errors
  const valid =
    keyConfigurationSchema.safeParse(values).success &&
    concurrencyValid &&
    !modelsInvalid &&
    Object.keys(errors).length === 0
  let concurrencyError: string | undefined
  if (errors.max_concurrent_requests) {
    concurrencyError = 'max_concurrent_requests'
  } else if (errors.concurrency_group_id) {
    concurrencyError = 'concurrency_group_id'
  }

  const submit = form.handleSubmit(async (draft) => {
    if (disabled || !concurrencyValid || modelsInvalid || modelsFetching) return
    try {
      await props.onSave({
        ...draft,
        ...(props.keyStatus.status === 1 ||
        draft.reason === (props.keyStatus.reason ?? '')
          ? { reason: undefined }
          : {}),
      })
    } catch (error: unknown) {
      const field = getServerErrorSources(error)
        .map((source) => source.error_field)
        .find((value) => typeof value === 'string')
      if (typeof field === 'string' && Object.hasOwn(labels, field)) {
        form.setError(field as keyof KeyConfigurationForm, {
          type: 'server',
          message: getServerErrorMessage(error, t('Invalid parameters')),
        })
      } else {
        handleServerError(error, t('Operation failed'))
      }
    }
  })

  return (
    <Dialog
      open
      onOpenChange={(next) => {
        if (next || busy) return
        if (props.mappingOpen) props.onCloseMapping()
        else props.onCancel()
      }}
      onOpenChangeComplete={(next) => {
        if (!next) props.onClosed()
      }}
      title={props.mappingOpen ? t('Model Mapping') : t('Edit Key')}
      description={`${t('Key ID')}: ${props.keyStatus.id ?? '-'}`}
      contentClassName='max-h-[min(90dvh,var(--dialog-available-height))] min-h-0 max-w-[calc(100%-2rem)] overflow-hidden sm:max-w-3xl'
      bodyClassName='min-w-0'
      footer={
        !props.mappingOpen && (
          <>
            <Button
              type='button'
              variant='outline'
              disabled={busy}
              onClick={props.onCancel}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='submit'
              form={formId}
              disabled={disabled || !valid || modelsFetching}
            >
              {busy && (
                <Loader2 className='mr-2 size-4 animate-spin' aria-hidden />
              )}
              {t('Save')}
            </Button>
          </>
        )
      }
    >
      <>
        <form
          id={formId}
          onSubmit={(event) => void submit(event)}
          hidden={props.mappingOpen}
          className='min-w-0'
        >
          <FieldGroup>
            <Field data-invalid={!!errors.name}>
              <FieldLabel htmlFor={`${formId}-name`}>{t('Name')}</FieldLabel>
              <Input
                id={`${formId}-name`}
                disabled={disabled}
                aria-invalid={!!errors.name}
                {...form.register('name')}
              />
            </Field>
            <Field data-invalid={!!errors.secret}>
              <FieldLabel htmlFor={`${formId}-secret`}>{t('Key')}</FieldLabel>
              <Input
                id={`${formId}-secret`}
                type='password'
                autoComplete='new-password'
                disabled={disabled}
                aria-invalid={!!errors.secret}
                {...form.register('secret')}
              />
              <FieldDescription>
                {t('Leave blank to keep the saved key.')}
              </FieldDescription>
            </Field>
            <Field data-invalid={!!errors.remark}>
              <FieldLabel htmlFor={`${formId}-remark`}>
                {t('Remark')}
              </FieldLabel>
              <Textarea
                id={`${formId}-remark`}
                rows={2}
                disabled={disabled}
                aria-invalid={!!errors.remark}
                {...form.register('remark')}
              />
            </Field>
            <Field
              data-invalid={!!errors.reason}
              data-disabled={props.keyStatus.status === 1 || disabled}
            >
              <FieldLabel htmlFor={`${formId}-reason`}>
                {t('Disabled Reason')}
              </FieldLabel>
              <Textarea
                id={`${formId}-reason`}
                rows={2}
                disabled={props.keyStatus.status === 1 || disabled}
                aria-invalid={!!errors.reason}
                {...form.register('reason')}
              />
              {props.keyStatus.status === 1 && (
                <FieldDescription>
                  {t('Disable this key before editing its disabled reason.')}
                </FieldDescription>
              )}
            </Field>
            {props.protocolSupported && (
              <Field data-invalid={!!errors.upstream_protocol}>
                <FieldLabel htmlFor={`${formId}-protocol`}>
                  {t('Upstream protocol')}
                </FieldLabel>
                <Select
                  items={protocolOptions}
                  value={values.upstream_protocol}
                  disabled={disabled}
                  onValueChange={(value) => {
                    if (
                      value === 'inherit' ||
                      value === 'messages' ||
                      value === 'chat' ||
                      value === 'responses'
                    ) {
                      form.setValue('upstream_protocol', value, {
                        shouldValidate: true,
                      })
                    }
                  }}
                >
                  <SelectTrigger
                    id={`${formId}-protocol`}
                    className='w-full min-w-0'
                    aria-invalid={!!errors.upstream_protocol}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent alignItemWithTrigger={false}>
                    <SelectGroup>
                      {protocolOptions.map((option) => (
                        <SelectItem key={option.value} value={option.value}>
                          {option.label}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
              </Field>
            )}
            <MultiKeyConcurrencyEditor
              embedded
              keyStatus={props.keyStatus}
              groups={props.groups}
              isSaving={disabled}
              invalidField={concurrencyError}
              onCancel={props.onCancel}
              onSave={() => {}}
              onDraftChange={(limit, groupId, nextValid) => {
                if (limit !== form.getValues('max_concurrent_requests')) {
                  form.setValue('max_concurrent_requests', limit, {
                    shouldValidate: true,
                  })
                }
                if (groupId !== form.getValues('concurrency_group_id')) {
                  form.setValue('concurrency_group_id', groupId, {
                    shouldValidate: true,
                  })
                }
                setConcurrencyValid(nextValid)
              }}
            />
            <MultiKeyModelsEditor
              embedded
              channelId={props.channelId}
              keyIndex={props.keyStatus.index}
              keyEntryId={props.keyStatus.id}
              expectedRev={props.keyStatus.rev}
              initialScopeMode={props.keyStatus.scope_mode}
              initialModels={props.keyStatus.models ?? []}
              channelModels={props.channelModels}
              channelModelMapping={props.channelModelMapping}
              mappingModelAdditions={props.mappingModelAdditions}
              onEditMapping={props.onEditMapping}
              onHintClick={props.onHintClick}
              onUpstreamModelsChange={props.onUpstreamModelsChange}
              keyModelMapping={props.keyStatus.model_mapping}
              keyModelMappingMode={props.keyStatus.model_mapping_mode}
              effectiveModelMapping={props.keyStatus.effective_model_mapping}
              isSaving={disabled}
              invalid={!!errors.models || !!errors.scope_mode}
              onCancel={props.onCancel}
              onSave={() => {}}
              onConflict={props.onConflict}
              onDraftChange={(models, scopeMode, invalid, fetching) => {
                if (
                  JSON.stringify(models) !==
                  JSON.stringify(form.getValues('models'))
                ) {
                  form.setValue('models', models, { shouldValidate: true })
                }
                if (scopeMode !== form.getValues('scope_mode')) {
                  form.setValue('scope_mode', scopeMode, {
                    shouldValidate: true,
                  })
                }
                setModelsInvalid(invalid)
                setModelsFetching(fetching)
              }}
            />
            {Object.entries(errors).map(([field, error]) => (
              <p key={field} role='alert' className='text-destructive text-sm'>
                {labels[field as keyof KeyConfigurationForm]}:{' '}
                {error?.type === 'server'
                  ? error.message
                  : t('Invalid parameters')}
              </p>
            ))}
          </FieldGroup>
        </form>
        <div
          ref={mappingPaneRef}
          tabIndex={-1}
          hidden={!props.mappingOpen}
          className={
            props.mappingOpen
              ? 'flex min-h-[24rem] min-w-0 flex-col outline-none'
              : 'hidden'
          }
        >
          {props.mappingContent}
        </div>
      </>
    </Dialog>
  )
}
