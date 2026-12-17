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
import type { FileUIPart } from 'ai'
import { type ComponentProps, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  PromptInput,
  PromptInputAttachment,
  PromptInputAttachments,
  PromptInputHeader,
  PromptInputFooter,
  PromptInputTextarea,
  usePromptInputAttachments,
  type PromptInputMessage,
} from '@/components/ai-elements/prompt-input'
import type { ModelGroupSelectorProps } from '@/components/model-group-selector'
import {
  Alert,
  AlertDescription,
  AlertTitle,
} from '@/components/ui/alert'
import { Button } from '@/components/ui/button'

import {
  ATTACHMENT_ACCEPT,
  ATTACHMENT_IDLE_MS,
  ATTACHMENT_MAX_FILES,
  ATTACHMENT_MAX_FILE_BYTES,
  ATTACHMENT_MAX_SEND_BYTES,
  useAttachmentDraft,
  validateDraftCapacity,
  validateDraftSend,
} from '../../lib/input/playground-attachments'
import type {
  ModelOption,
  GroupOption,
  ParameterEnabled,
  PlaygroundConfig,
  Message,
} from '../../types'
import { PlaygroundInputControls } from './playground-input-controls'
import { PlaygroundInputTools } from './playground-input-tools'

interface PlaygroundInputProps {
  config: PlaygroundConfig
  messages?: Message[]
  getSendHistory?: () => Message[]
  onSubmit: (text: string, files?: FileUIPart[]) => Promise<boolean>
  onStop?: () => void
  disabled?: boolean
  isGenerating?: boolean
  models: ModelOption[]
  modelValue: string
  onModelChange: (value: string) => void
  isModelLoading?: boolean
  groups: GroupOption[]
  groupValue: string
  onGroupChange: (value: string) => void
  channels?: ModelGroupSelectorProps['channels']
  channelOptions?: ModelGroupSelectorProps['channelOptions']
  channelValue?: number
  onChannelChange?: ModelGroupSelectorProps['onChannelChange']
  canSend?: boolean
  channelUnavailable?: boolean
  hasMessages?: boolean
  onConfigChange: <K extends keyof PlaygroundConfig>(
    key: K,
    value: PlaygroundConfig[K]
  ) => void
  onClearMessages?: () => void
  onParameterEnabledChange: (
    key: keyof ParameterEnabled,
    value: boolean
  ) => void
  parameterEnabled: ParameterEnabled
}

export function PlaygroundInput({
  config,
  messages = [],
  getSendHistory,
  onSubmit,
  onStop,
  disabled,
  isGenerating,
  models,
  modelValue,
  onModelChange,
  isModelLoading = false,
  groups,
  groupValue,
  onGroupChange,
  channels,
  channelOptions,
  channelValue,
  onChannelChange,
  canSend = true,
  channelUnavailable = false,
  hasMessages = false,
  onConfigChange,
  onClearMessages,
  onParameterEnabledChange,
  parameterEnabled,
}: PlaygroundInputProps) {
  const { t } = useTranslation()
  const [text, setText] = useState('')
  const [expiredDraft, setExpiredDraft] = useState(false)
  const [isInputSubmitting, setIsInputSubmitting] = useState(false)
  const onFilesChange = useAttachmentDraft()

  const handleSubmit = async (
    message: PromptInputMessage
  ): Promise<boolean> => {
    if (
      disabled ||
      !canSend ||
      (!message.text?.trim() && !message.files?.length)
    ) {
      return false
    }
    if (expiredDraft && !message.files?.length) return false
    try {
      const accepted = await onSubmit(message.text ?? '', message.files ?? [])
      if (!accepted) return false
      setText((current) => (current === message.text ? '' : current))
      setExpiredDraft(false)
      return true
    } catch (error) {
      toast.error(
        t(error instanceof Error ? error.message : 'Operation failed')
      )
      return false
    }
  }

  return (
    <div
      className='grid shrink-0 gap-4 px-1 md:pb-4'
      data-testid='playground-input-area'
    >
      {channelUnavailable && (
        <p role='alert' className='text-destructive text-sm'>
          {t(
            'Selected channel is unavailable. Choose another channel or return to groups.'
          )}
        </p>
      )}
      <PlaygroundWebSearchNotice
        disabled={
          disabled || isGenerating || !canSend || isInputSubmitting
        }
        modelValue={modelValue}
        onConfigChange={onConfigChange}
        webSearchEnabled={config.web_search}
      />
      <PromptInput
        className='relative'
        groupClassName='bg-background/95 dark:bg-background/80 border-border/70 shadow-[0_18px_60px_-32px_rgba(0,0,0,0.65)] ring-1 ring-foreground/5 rounded-xl overflow-hidden transition-all duration-200 focus-within:border-primary/45 focus-within:ring-primary/15 focus-within:shadow-[0_22px_70px_-34px_rgba(0,0,0,0.75)]'
        onSubmit={handleSubmit}
        accept={ATTACHMENT_ACCEPT}
        multiple
        disabled={disabled}
        attachmentsDisabled={!canSend}
        maxFiles={ATTACHMENT_MAX_FILES}
        maxFileSize={ATTACHMENT_MAX_FILE_BYTES}
        maxTotalFileSize={ATTACHMENT_MAX_SEND_BYTES}
        attachmentIdleMs={ATTACHMENT_IDLE_MS}
        validateFiles={validateDraftCapacity}
        onFilesChange={onFilesChange}
        onSubmittingChange={setIsInputSubmitting}
        beforeSubmit={(files) => {
          if (disabled || !canSend || (expiredDraft && files.length === 0)) {
            return false
          }
          try {
            validateDraftSend(getSendHistory?.() ?? messages, files)
            return true
          } catch (error) {
            toast.error(
              t(error instanceof Error ? error.message : 'Operation failed')
            )
            return false
          }
        }}
        onError={(error) => {
          if (error.code === 'expired') setExpiredDraft(true)
          toast.error(t(error.message))
        }}
      >
        <PromptInputHeader>
          <PromptInputAttachments>
            {(attachment) => <PromptInputAttachment data={attachment} />}
          </PromptInputAttachments>
          <AttachmentDraftNotice />
        </PromptInputHeader>
        {expiredDraft && (
          <div
            role='alert'
            className='flex flex-wrap items-center gap-2 px-4 py-2 text-sm'
          >
            {t('Draft attachments expired. Reselect them before sending.')}
            <Button
              variant='outline'
              size='sm'
              type='button'
              disabled={disabled}
              onClick={() => setExpiredDraft(false)}
            >
              {t('Remove expired attachments')}
            </Button>
          </div>
        )}
        <PromptInputTextarea
          autoComplete='off'
          autoCorrect='off'
          autoCapitalize='off'
          spellCheck={false}
          className='min-h-20 px-5 pt-4 pb-3 leading-7 md:min-h-24 md:text-base'
          disabled={disabled}
          onChange={(event) => setText(event.target.value)}
          placeholder={t('Ask anything')}
          value={text}
        />

        <PromptInputFooter className='border-border/60 bg-muted/20 dark:bg-muted/10 border-t px-3 py-2.5 backdrop-blur'>
          <PlaygroundInputControls
            channels={channels}
            channelOptions={channelOptions}
            channelValue={channelValue}
            onChannelChange={onChannelChange}
            canSend={canSend}
            disabled={disabled}
            groups={groups}
            groupValue={groupValue}
            isGenerating={isGenerating}
            isModelLoading={isModelLoading}
            models={models}
            modelValue={modelValue}
            onGroupChange={onGroupChange}
            onModelChange={onModelChange}
            onStop={onStop}
            text={text}
            tools={
              <AttachmentInputTools
                config={config}
                disabled={disabled || isGenerating || !canSend}
                hasMessages={hasMessages}
                onConfigChange={onConfigChange}
                onClearMessages={onClearMessages}
                onParameterEnabledChange={onParameterEnabledChange}
                parameterEnabled={parameterEnabled}
              />
            }
          />
        </PromptInputFooter>
      </PromptInput>
    </div>
  )
}

function AttachmentInputTools(
  props: ComponentProps<typeof PlaygroundInputTools>
) {
  const attachments = usePromptInputAttachments()
  return (
    <PlaygroundInputTools
      {...props}
      disabled={props.disabled || attachments.disabled}
      onAttach={attachments.openFileDialog}
    />
  )
}

function PlaygroundWebSearchNotice(props: {
  disabled: boolean
  modelValue: string
  onConfigChange: PlaygroundInputProps['onConfigChange']
  webSearchEnabled: boolean
}) {
  const { t } = useTranslation()
  if (!props.webSearchEnabled || !props.modelValue.trim()) return null

  return (
    <Alert
      aria-live='polite'
      className='flex flex-wrap items-center justify-between gap-2'
      role='status'
    >
      <div className='min-w-0 flex-1'>
        <AlertTitle>
          {t('Native Web Search support has not been verified for {{model}}.', {
            model: props.modelValue,
          })}
        </AlertTitle>
        <AlertDescription>
          {t('The upstream may reject a request with Web Search enabled.')}
        </AlertDescription>
      </div>
      <Button
        disabled={props.disabled}
        onClick={() => props.onConfigChange('web_search', false)}
        size='sm'
        type='button'
        variant='outline'
      >
        {t('Turn off Web Search')}
      </Button>
    </Alert>
  )
}

function AttachmentDraftNotice() {
  const { t } = useTranslation()
  const attachments = usePromptInputAttachments()
  if (attachments.files.length === 0) return null
  return (
    <p className='text-muted-foreground px-4 pb-2 text-xs'>
      {t(
        'Attachments stay in this tab for 30 idle minutes. Reloading requires reselecting them.'
      )}
    </p>
  )
}
