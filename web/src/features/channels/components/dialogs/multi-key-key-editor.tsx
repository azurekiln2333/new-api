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
/* eslint-disable react/only-export-components */
import { Loader2 } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { getServerErrorSources } from '@/lib/server-error-message'

import { supportsChannelUpstreamPool } from '../../lib'
import type { ChannelUpstreamProtocol, KeyStatus } from '../../types'
import { MultiKeyModelsEditor } from './multi-key-models-editor'

export type KeyConfigurationChange = {
  name?: string
  remark?: string
  reason?: string
  secret?: string
  upstreamProtocol?: ChannelUpstreamProtocol
  maxConcurrentRequests?: number | null
  models?: string[]
  scopeMode?: 'all' | 'allowlist'
}

export type KeyConfigurationField =
  | 'name'
  | 'secret'
  | 'remark'
  | 'reason'
  | 'upstream_protocol'
  | 'concurrency'
  | 'models'

const keyConfigurationErrorFields = new Set<KeyConfigurationField>([
  'name',
  'secret',
  'remark',
  'reason',
  'upstream_protocol',
  'concurrency',
  'models',
])

// The API answers 400 with error_field; the Axios interceptor re-throws it.
export function keyConfigurationErrorFieldFrom(
  value: unknown
): KeyConfigurationField | null {
  for (const source of getServerErrorSources(value)) {
    const rawField = source.error_field
    if (
      rawField === 'max_concurrent_requests' ||
      rawField === 'concurrency_group_id'
    ) {
      return 'concurrency'
    }
    if (
      typeof rawField === 'string' &&
      keyConfigurationErrorFields.has(rawField as KeyConfigurationField)
    ) {
      return rawField as KeyConfigurationField
    }
  }
  return null
}

export function MultiKeyKeyEditor(props: {
  channelId: number
  channelType: number
  vertexKeyType?: 'json' | 'api_key'
  channelModels: string[]
  channelModelMapping?: string
  keyStatus: KeyStatus
  initialModels?: string[]
  isSaving: boolean
  // The key list is refreshing or failed to load; saving is blocked until it
  // recovers so a click is never silently dropped.
  statusBlocked?: boolean
  onRetryLoad?: () => void
  serverErrorField?: KeyConfigurationField | null
  mappingModelAdditions?: { revision: number; models: string[] }
  onUpstreamModelsChange?: (models: string[]) => void
  onEditMapping?: (models: string[]) => void
  onHintClick?: (value: string, target: string, models: string[]) => void
  onSave: (change: KeyConfigurationChange) => Promise<boolean>
  onConflict: () => void
  onCancel?: () => void
}) {
  const { t } = useTranslation()
  const { keyStatus } = props
  const protocolSupported = supportsChannelUpstreamPool(props.channelType)
  const initialLimit = keyStatus.max_concurrent_requests ?? null

  const [name, setName] = useState(keyStatus.name ?? '')
  const [secret, setSecret] = useState('')
  const [remark, setRemark] = useState(keyStatus.remark ?? '')
  const [reason, setReason] = useState(keyStatus.reason ?? '')
  const [protocol, setProtocol] = useState<ChannelUpstreamProtocol>(
    keyStatus.upstream_protocol ?? 'inherit'
  )
  const [inheritConcurrency, setInheritConcurrency] = useState(
    initialLimit === null
  )
  const [limitText, setLimitText] = useState(String(initialLimit ?? 0))
  const [modelListInvalid, setModelListInvalid] = useState(false)
  const [invalidField, setInvalidField] =
    useState<KeyConfigurationField | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const submitRef = useRef(false)
  // The models editor owns its own draft; this ref always holds its latest
  // state so the single Save button submits the current selection.
  const modelsDraftRef = useRef<{
    models: string[]
    scopeMode: 'all' | 'allowlist'
  }>({
    models: props.initialModels ?? keyStatus.models ?? [],
    scopeMode:
      (props.initialModels ?? keyStatus.models ?? []).length === 0 &&
      keyStatus.scope_mode === 'all'
        ? 'all'
        : 'allowlist',
  })

  const reasonEditable = keyStatus.status !== 1
  const nameValid = [...name].length <= 255 && !name.includes('\0')
  const remarkValid = [...remark].length <= 255 && !remark.includes('\0')
  const reasonValid =
    !reasonEditable ||
    (new TextEncoder().encode(reason).length <= 65535 && !reason.includes('\0'))
  const secretValid = (() => {
    if (secret === '') return true
    const value = secret.trim()
    if (value === '' || value.includes('\0')) return false
    if (props.channelType === 41) {
      // Vertex AI accepts either a service-account JSON object or, when the
      // channel is configured for API Key mode, any single-line key value.
      if (props.vertexKeyType === 'api_key') {
        return !/[\r\n]/.test(value) && !value.startsWith('[')
      }
      try {
        const parsed: unknown = JSON.parse(value)
        return !!parsed && typeof parsed === 'object' && !Array.isArray(parsed)
      } catch {
        return false
      }
    }
    return !/[\r\n]/.test(value) && !value.startsWith('[')
  })()
  const parsedLimit = Number(limitText)
  const limitValid =
    inheritConcurrency ||
    (/^\d+$/.test(limitText) &&
      Number.isSafeInteger(parsedLimit) &&
      parsedLimit >= 0 &&
      parsedLimit <= 1000000)
  const saving = props.isSaving || submitting
  const statusBlocked = !!props.statusBlocked
  const canSave =
    !!keyStatus.id &&
    keyStatus.rev != null &&
    Number.isSafeInteger(keyStatus.rev) &&
    keyStatus.rev >= 1 &&
    nameValid &&
    remarkValid &&
    reasonValid &&
    secretValid &&
    limitValid &&
    !modelListInvalid &&
    !saving &&
    !statusBlocked

  const errorFor = (field: KeyConfigurationField) => {
    const active = invalidField ?? props.serverErrorField ?? null
    if (active !== field || field === 'models') return null
    return (
      <p role='alert' className='text-destructive text-sm'>
        {t('Invalid parameters')}
      </p>
    )
  }

  const save = async () => {
    if (!canSave || submitRef.current) return
    let invalid: KeyConfigurationField | null = null
    if (!nameValid) invalid = 'name'
    else if (!secretValid) invalid = 'secret'
    else if (!remarkValid) invalid = 'remark'
    else if (!reasonValid) invalid = 'reason'
    else if (!limitValid) invalid = 'concurrency'
    else if (modelListInvalid) invalid = 'models'
    if (invalid) {
      setInvalidField(invalid)
      return
    }
    submitRef.current = true
    setSubmitting(true)
    setInvalidField(null)
    try {
      await props.onSave({
        name,
        secret: secret.trim(),
        remark,
        reason,
        ...(protocolSupported ? { upstreamProtocol: protocol } : {}),
        maxConcurrentRequests: inheritConcurrency ? null : parsedLimit,
        models: modelsDraftRef.current.models,
        scopeMode: modelsDraftRef.current.scopeMode,
      })
    } finally {
      submitRef.current = false
      setSubmitting(false)
    }
  }

  return (
    <div className='space-y-4'>
      <div className='space-y-2'>
        <Label htmlFor='key-config-name'>{t('Name')}</Label>
        <Input
          id='key-config-name'
          value={name}
          disabled={saving}
          aria-invalid={!nameValid}
          onChange={(event) => {
            setName(event.target.value)
            setInvalidField(null)
          }}
        />
        {errorFor('name')}
      </div>

      <div className='space-y-2'>
        <Label htmlFor='key-config-secret'>{t('Key')}</Label>
        <Input
          id='key-config-secret'
          type='password'
          autoComplete='off'
          value={secret}
          placeholder={t('Leave blank to keep the saved key.')}
          disabled={saving}
          aria-invalid={!secretValid}
          onChange={(event) => {
            setSecret(event.target.value)
            setInvalidField(null)
          }}
        />
        {errorFor('secret')}
      </div>

      <div className='space-y-2'>
        <Label htmlFor='key-config-remark'>{t('Remark')}</Label>
        <Textarea
          id='key-config-remark'
          value={remark}
          disabled={saving}
          aria-invalid={!remarkValid}
          onChange={(event) => {
            setRemark(event.target.value)
            setInvalidField(null)
          }}
        />
        {errorFor('remark')}
      </div>

      <div className='space-y-2'>
        <Label htmlFor='key-config-reason'>{t('Disabled Reason')}</Label>
        <Textarea
          id='key-config-reason'
          value={reason}
          disabled={saving || !reasonEditable}
          aria-invalid={!reasonValid}
          onChange={(event) => {
            setReason(event.target.value)
            setInvalidField(null)
          }}
        />
        {!reasonEditable && (
          <p className='text-muted-foreground text-xs'>
            {t('Disable this key before editing its disabled reason.')}
          </p>
        )}
        {errorFor('reason')}
      </div>

      {protocolSupported && (
        <div className='space-y-2'>
          <Label htmlFor='key-config-protocol'>{t('Upstream protocol')}</Label>
          <Select
            items={[
              { value: 'inherit', label: t('Inherit existing routing') },
              {
                value: 'messages',
                label: t('Anthropic Messages (/v1/messages)'),
              },
              { value: 'chat', label: t('Chat Completions only') },
              { value: 'responses', label: t('Responses only') },
            ]}
            value={protocol}
            disabled={saving}
            onValueChange={(value) => {
              if (value === null) return
              setProtocol(value as ChannelUpstreamProtocol)
              setInvalidField(null)
            }}
          >
            <SelectTrigger id='key-config-protocol' className='w-full'>
              <SelectValue />
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                <SelectItem value='inherit'>
                  {t('Inherit existing routing')}
                </SelectItem>
                <SelectItem value='messages'>
                  {t('Anthropic Messages (/v1/messages)')}
                </SelectItem>
                <SelectItem value='chat'>
                  {t('Chat Completions only')}
                </SelectItem>
                <SelectItem value='responses'>{t('Responses only')}</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
          {errorFor('upstream_protocol')}
        </div>
      )}

      <div className='space-y-2'>
        <Label htmlFor='key-config-concurrency'>{t('Concurrency limit')}</Label>
        <div className='flex items-center justify-between gap-3'>
          <Label htmlFor='key-config-inherit' className='font-normal'>
            {t('Inherit channel concurrency')}
          </Label>
          <Switch
            id='key-config-inherit'
            checked={inheritConcurrency}
            disabled={saving}
            onCheckedChange={(checked) => {
              setInheritConcurrency(checked)
              setInvalidField(null)
            }}
          />
        </div>
        <Input
          id='key-config-concurrency'
          inputMode='numeric'
          value={limitText}
          disabled={inheritConcurrency || saving}
          aria-invalid={!limitValid}
          onChange={(event) => {
            setLimitText(event.target.value)
            setInvalidField(null)
          }}
        />
        {errorFor('concurrency')}
      </div>

      <div className='space-y-2'>
        <Label className='text-sm font-medium'>{t('Allowed Models')}</Label>
        <MultiKeyModelsEditor
          key={`${keyStatus.id}:${(props.initialModels ?? keyStatus.models ?? []).join(',')}`}
          channelId={props.channelId}
          keyEntryId={keyStatus.id}
          expectedRev={keyStatus.rev}
          channelModels={props.channelModels}
          initialModels={props.initialModels ?? keyStatus.models ?? []}
          initialScopeMode={keyStatus.scope_mode}
          channelModelMapping={props.channelModelMapping}
          keyModelMapping={keyStatus.model_mapping}
          keyModelMappingMode={keyStatus.model_mapping_mode}
          effectiveModelMapping={keyStatus.effective_model_mapping}
          isSaving={saving}
          hideSaveActions
          mappingModelAdditions={props.mappingModelAdditions}
          onUpstreamModelsChange={props.onUpstreamModelsChange}
          onEditMapping={props.onEditMapping}
          onHintClick={props.onHintClick}
          onConflict={props.onConflict}
          onCancel={() => undefined}
          onInvalidChange={setModelListInvalid}
          onDraftChange={(nextModels, nextScopeMode) => {
            modelsDraftRef.current = {
              models: nextModels,
              scopeMode: nextScopeMode,
            }
          }}
          onSave={(nextModels, nextScopeMode) => {
            modelsDraftRef.current = {
              models: nextModels,
              scopeMode: nextScopeMode,
            }
            setInvalidField(null)
          }}
        />
        {(invalidField ?? props.serverErrorField) === 'models' && (
          <p role='alert' className='text-destructive text-sm'>
            {t('Invalid parameters')}
          </p>
        )}
      </div>

      <div className='flex items-center justify-between gap-2'>
        <div className='min-w-0 flex-1'>
          {statusBlocked &&
            (props.onRetryLoad ? (
              <p role='alert' className='text-destructive text-sm'>
                {t('Failed to load key status')}{' '}
                <Button
                  type='button'
                  variant='link'
                  className='h-auto p-0'
                  onClick={props.onRetryLoad}
                >
                  {t('Retry')}
                </Button>
              </p>
            ) : (
              <p role='status' className='text-muted-foreground text-sm'>
                {t('Loading...')}
              </p>
            ))}
        </div>
        <div className='flex justify-end gap-2'>
          {props.onCancel && (
            <Button
              type='button'
              variant='outline'
              disabled={saving}
              onClick={props.onCancel}
            >
              {t('Cancel')}
            </Button>
          )}
          <Button type='button' disabled={!canSave} onClick={() => void save()}>
            {saving && (
              <Loader2 className='mr-2 size-4 animate-spin' aria-hidden />
            )}
            {t('Save')}
          </Button>
        </div>
      </div>
    </div>
  )
}
