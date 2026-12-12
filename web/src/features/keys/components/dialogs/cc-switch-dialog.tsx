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
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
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
import { useChatPresets } from '@/features/chat/hooks/use-chat-presets'
import { resolveChatUrl } from '@/features/chat/lib/chat-links'
import { sendToFluent } from '@/features/chat/lib/send-to-fluent'
import { useStatus } from '@/hooks/use-status'
import { getUserModels } from '@/lib/api'
import { DEFAULT_SYSTEM_NAME } from '@/lib/constants'
import { compareModelOptions } from '@/lib/model-options'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  buildCCSwitchURL,
  CC_SWITCH_APPS,
  requiresCCSwitchModel,
  type CCSwitchApp,
  type CCSwitchApiFormat,
} from '../../lib/key-import'

interface Props {
  open: boolean
  onOpenChange: (open: boolean) => void
  tokenKey: string
  apiKeyName?: string
  apiKeyId?: number
  siteName?: string
  isCurrentSession?: () => boolean
}

const CLAUDE_MODEL_FIELDS = [
  { key: 'haikuModel', labelKey: 'Haiku Model' },
  { key: 'sonnetModel', labelKey: 'Sonnet Model' },
  { key: 'opusModel', labelKey: 'Opus Model' },
]

const PRESET_TARGET_PREFIX = 'preset:'

// Preset IDs are array positions, so a configured recipient is identified by
// its name and URL instead. Decode that identity for display after Chats drops
// the recipient while this dialog stays open.
function presetRecipientName(value: string): string {
  if (!value.startsWith(PRESET_TARGET_PREFIX)) return ''
  try {
    const encoded = value.slice(PRESET_TARGET_PREFIX.length)
    const parsed: unknown = JSON.parse(encoded)
    if (!Array.isArray(parsed)) return ''
    const [name] = parsed
    return typeof name === 'string' ? name : ''
  } catch {
    return ''
  }
}

export function CCSwitchDialog(props: Props) {
  const userId = useAuthStore((state) => state.auth.user?.id)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  return props.open ? (
    <KeyImportDialog
      key={`${userId ?? 'anonymous'}:${sessionId ?? ''}:${props.apiKeyId ?? ''}`}
      {...props}
      userId={userId}
      sessionId={sessionId}
    />
  ) : null
}

function KeyImportDialog(
  props: Props & {
    userId: number | undefined
    sessionId: string | undefined
  }
) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const { chatPresets, serverAddress } = useChatPresets()
  const siteName = (props.siteName ?? status?.system_name ?? '').trim()
  const defaultName =
    [siteName, props.apiKeyName?.trim()].filter(Boolean).join('_') ||
    DEFAULT_SYSTEM_NAME
  const [target, setTarget] = useState('cc-switch')
  const [app, setApp] = useState<CCSwitchApp>('claude')
  const [apiFormat, setApiFormat] = useState<CCSwitchApiFormat>('anthropic')
  const [nameDraft, setNameDraft] = useState<string | null>(null)
  const name = nameDraft ?? defaultName
  const [models, setModels] = useState<Record<string, string>>({})
  // Chats includes a legacy CC Switch sentinel by default. Its existing
  // configuration now belongs to the canonical CC Switch target, not a second
  // preset whose value is not a launchable URL.
  const importPresets = chatPresets
    .filter((item) => item.url.toLowerCase() !== 'ccswitch')
    .map((item) => ({
      ...item,
      // Preset IDs are array positions. Keep the chosen recipient stable when
      // Chats is reordered or refreshed while this credential dialog is open.
      value: `${PRESET_TARGET_PREFIX}${JSON.stringify([item.name, item.url])}`,
    }))
  const preset = importPresets.find((item) => item.value === target)
  const isCCSwitch = target === 'cc-switch'
  const currentConfig = CC_SWITCH_APPS[app]
  const fields = [
    {
      key: 'model',
      labelKey: 'Primary Model',
      required: requiresCCSwitchModel(app, apiFormat, models),
    },
    ...(app === 'claude' || app === 'claude-desktop'
      ? CLAUDE_MODEL_FIELDS.map((field) => ({ ...field, required: false }))
      : []),
  ]
  const targetOptions = [
    { value: 'cc-switch', label: t('CC Switch'), disabled: false },
    ...importPresets.map((item) => ({
      value: item.value,
      label: item.name,
      disabled: false,
    })),
  ]
  // A recipient removed from Chats stays selected but not selectable. Base UI
  // falls back to the initial option when the selected one disappears, which
  // would silently send this Key to CC Switch instead of the recipient shown.
  // Keeping it mounted holds the selection; Import stays disabled because no
  // configured preset matches the retained identity anymore.
  if (!isCCSwitch && !preset) {
    targetOptions.push({
      value: target,
      label: presetRecipientName(target),
      disabled: true,
    })
  }
  const selectedTargetLabel =
    targetOptions.find((option) => option.value === target)?.label ?? ''
  const appOptions = Object.entries(CC_SWITCH_APPS).map(([value, config]) => ({
    value,
    label: t(config.label),
  }))
  const formatLabels: Record<CCSwitchApiFormat, string> = {
    anthropic: t('Anthropic Messages'),
    openai_chat: t('OpenAI Chat Completions'),
    openai_responses: t('OpenAI Responses'),
    gemini_native: t('Gemini Native'),
  }
  const formatOptions = currentConfig.apiFormats.map((value) => ({
    value,
    label: formatLabels[value],
  }))

  const modelsQuery = useQuery({
    queryKey:
      props.userId === undefined && props.sessionId === undefined
        ? ['user-models-ccswitch']
        : ['user-models-ccswitch', props.userId, props.sessionId],
    queryFn: async () => requireServerSuccess(await getUserModels()),
    enabled: isCCSwitch,
    staleTime: 5 * 60 * 1000,
  })
  const modelOptions = useMemo(() => {
    const items = modelsQuery.data?.data ?? []
    return items
      .map((model) => ({ value: model, label: model }))
      .sort(compareModelOptions)
  }, [modelsQuery.data?.data])

  const handleSubmit = () => {
    const auth = useAuthStore.getState().auth
    if (
      auth.user?.id !== props.userId ||
      auth.session?.sid !== props.sessionId ||
      (props.isCurrentSession && !props.isCurrentSession())
    ) {
      return
    }
    const key = props.tokenKey.trim()
    if (!key) return
    if (isCCSwitch) {
      if (!name.trim()) {
        toast.warning(t('Please enter a name'))
        return
      }
      if (
        requiresCCSwitchModel(app, apiFormat, models) &&
        !models.model?.trim()
      ) {
        toast.warning(t('Please select a primary model'))
        return
      }
      try {
        const url = buildCCSwitchURL({
          app,
          apiFormat,
          name,
          models,
          apiKey: key,
          serverAddress,
        })
        window.open(url, '_blank', 'noopener,noreferrer')
        props.onOpenChange(false)
      } catch {
        toast.error(t('Invalid chat link. Please contact your administrator.'))
      }
      return
    }
    if (!preset) return
    if (preset.type === 'fluent') {
      // sendToFluent adds the transport prefix; resolveRealKey already includes it.
      const success = sendToFluent(key.replace(/^sk-/, ''), serverAddress)
      if (success) {
        toast.success(t('Sent the API key to FluentRead.'))
        props.onOpenChange(false)
      } else {
        toast.info(
          t(
            'FluentRead extension not detected. Please ensure it is installed and active.'
          )
        )
      }
      return
    }
    try {
      const resolved = resolveChatUrl({
        template: preset.url,
        apiKey: key,
        serverAddress,
      })
      const destination = new URL(resolved, window.location.href)
      if (
        [
          'javascript:',
          'data:',
          'vbscript:',
          'file:',
          'filesystem:',
          'blob:',
          'about:',
        ].includes(destination.protocol)
      ) {
        toast.error(t('Invalid chat link. Please contact your administrator.'))
        return
      }
      window.open(resolved, '_blank', 'noopener,noreferrer')
      props.onOpenChange(false)
    } catch {
      toast.error(t('Invalid chat link. Please contact your administrator.'))
    }
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Import configuration')}
      contentClassName='sm:max-w-md'
      contentHeight='auto'
      bodyClassName='space-y-4'
      footer={
        <>
          <Button variant='outline' onClick={() => props.onOpenChange(false)}>
            {t('Cancel')}
          </Button>
          <Button
            onClick={handleSubmit}
            disabled={!props.tokenKey.trim() || (!isCCSwitch && !preset)}
          >
            {isCCSwitch ? t('Open CC Switch') : t('Import')}
          </Button>
        </>
      }
    >
      <div className='space-y-4'>
        <div className='space-y-2'>
          <Label htmlFor='key-import-target'>{t('Import target')}</Label>
          <Select
            items={targetOptions}
            value={target}
            onValueChange={(value) => {
              if (value === null) return
              const option = targetOptions.find(
                (candidate) => candidate.value === value
              )
              if (!option || option.disabled) return
              setTarget(value)
            }}
          >
            <SelectTrigger id='key-import-target' className='w-full'>
              <SelectValue>{selectedTargetLabel}</SelectValue>
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                {targetOptions.map((option) => (
                  <SelectItem
                    key={option.value}
                    value={option.value}
                    disabled={option.disabled}
                  >
                    {option.label}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        </div>
        {isCCSwitch && (
          <>
            <div className='space-y-2'>
              <Label htmlFor='key-import-app'>{t('Target application')}</Label>
              <Select
                items={appOptions}
                value={app}
                onValueChange={(value) => {
                  if (!value || !Object.hasOwn(CC_SWITCH_APPS, value)) return
                  const selectedApp = value as CCSwitchApp
                  setApp(selectedApp)
                  setApiFormat(CC_SWITCH_APPS[selectedApp].apiFormat)
                  setModels({})
                }}
              >
                <SelectTrigger id='key-import-app' className='w-full'>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent alignItemWithTrigger={false}>
                  <SelectGroup>
                    {appOptions.map((option) => (
                      <SelectItem key={option.value} value={option.value}>
                        {option.label}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            </div>
            <div className='space-y-2'>
              <Label htmlFor='key-import-format'>{t('API format')}</Label>
              <Select
                items={formatOptions}
                value={apiFormat}
                onValueChange={(value) => {
                  if (
                    !value ||
                    !currentConfig.apiFormats.some((format) => format === value)
                  ) {
                    return
                  }
                  setApiFormat(value as CCSwitchApiFormat)
                }}
              >
                <SelectTrigger id='key-import-format' className='w-full'>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent alignItemWithTrigger={false}>
                  <SelectGroup>
                    {formatOptions.map((option) => (
                      <SelectItem key={option.value} value={option.value}>
                        {option.label}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            </div>
            <div className='space-y-2'>
              <Label htmlFor='cc-switch-name'>{t('Name')}</Label>
              <Input
                id='cc-switch-name'
                value={name}
                onChange={(event) => setNameDraft(event.target.value)}
                placeholder={defaultName}
              />
            </div>
            {modelsQuery.isLoading && (
              <LoadingState inline size='sm' message={t('Loading...')} />
            )}
            {modelsQuery.isError && (
              <ErrorState
                className='min-h-0 py-2'
                title={t('Failed to load models')}
                onRetry={() => void modelsQuery.refetch()}
              />
            )}
            {fields.map((field) => (
              <div key={field.key} className='space-y-2'>
                <Label
                  htmlFor={`cc-switch-${field.key}`}
                  required={field.required}
                >
                  {t(field.labelKey)}
                </Label>
                <Combobox
                  id={`cc-switch-${field.key}`}
                  aria-label={t(field.labelKey)}
                  options={modelOptions}
                  value={models[field.key] || ''}
                  onValueChange={(value) =>
                    setModels((previous) => ({
                      ...previous,
                      [field.key]: value ?? '',
                    }))
                  }
                  placeholder={t('Select or enter model name')}
                  emptyText={t('No models found')}
                />
              </div>
            ))}
          </>
        )}
      </div>
    </Dialog>
  )
}
