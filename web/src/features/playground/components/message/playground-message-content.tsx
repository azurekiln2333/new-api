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
import { type ReactNode, useContext, useSyncExternalStore } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  CodeBlock,
  CodeBlockCopyButton,
} from '@/components/ai-elements/code-block'
import { Loader } from '@/components/ai-elements/loader'
import { MessageContent } from '@/components/ai-elements/message'
import {
  PromptInput,
  PromptInputActionAddAttachments,
  PromptInputAttachment,
  PromptInputAttachments,
  PromptInputHeader,
  PromptInputSubmit,
} from '@/components/ai-elements/prompt-input'
import {
  Reasoning,
  ReasoningContent,
  ReasoningTrigger,
} from '@/components/ai-elements/reasoning'
import { Response } from '@/components/ai-elements/response'
import { Shimmer } from '@/components/ai-elements/shimmer'
import {
  Source,
  Sources,
  SourcesContent,
  SourcesTrigger,
} from '@/components/ai-elements/sources'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { cn } from '@/lib/utils'

import { MESSAGE_ROLES, MESSAGE_STATUS } from '../../constants'
import {
  getAssistantContentClass,
  getMessageAlignmentClass,
  getMessageContentState,
  getMessageContentStyles,
  getUserContentClass,
  isErrorMessage,
  type MessageAlignment,
} from '../../lib'
import {
  ATTACHMENT_ACCEPT,
  ATTACHMENT_IDLE_MS,
  ATTACHMENT_MAX_FILES,
  ATTACHMENT_MAX_FILE_BYTES,
  ATTACHMENT_MAX_SEND_BYTES,
  ATTACHMENT_UNAVAILABLE,
  AttachmentActionsContext,
  attachmentRevision,
  resolveAttachment,
  subscribeAttachments,
  useAttachmentDraft,
  validateDraftCapacity,
} from '../../lib/input/playground-attachments'
import type { Message } from '../../types'
import { MessageError } from './message-error'
import { MessageMetadata } from './message-metadata'

type PlaygroundMessageContentProps = {
  actions: ReactNode
  alignment: MessageAlignment
  errorActions?: ReactNode
  isSourceVisible?: boolean
  message: Message
  versionContent: string
}

export function PlaygroundMessageContent({
  actions,
  alignment,
  errorActions,
  isSourceVisible = false,
  message,
  versionContent,
}: PlaygroundMessageContentProps) {
  const { t } = useTranslation()
  const attachmentActions = useContext(AttachmentActionsContext)
  useSyncExternalStore(
    subscribeAttachments,
    attachmentRevision,
    attachmentRevision
  )
  const onFilesChange = useAttachmentDraft()
  const attachments = message.versions[0]?.attachments ?? []
  const hasMissingAttachments = attachments.some(
    (attachment) => !resolveAttachment(attachment)
  )
  const {
    displayContent,
    hasReasoning,
    hasSources,
    reasoningContent,
    showLoader,
    showMessageContent,
    sources,
  } = getMessageContentState(message, versionContent)
  const isError = isErrorMessage(message)
  const isMessageFinal =
    message.status !== MESSAGE_STATUS.LOADING &&
    message.status !== MESSAGE_STATUS.STREAMING
  // Assistant blocks keep a reading measure; user bubbles shrink to fit.
  const contentWidthClass =
    message.from === MESSAGE_ROLES.USER
      ? getUserContentClass()
      : getAssistantContentClass()

  return (
    <div
      className={cn(
        'flex min-w-0 flex-col',
        contentWidthClass,
        getMessageAlignmentClass(alignment)
      )}
    >
      {attachments.length > 0 && (
        <div className='flex max-w-full flex-col gap-2 py-2'>
          {attachments.map((attachment) => {
            const url = resolveAttachment(attachment)
            return (
              <PromptInputAttachment
                key={attachment.id}
                data={{
                  id: attachment.id,
                  type: 'file',
                  filename: attachment.filename,
                  mediaType: attachment.mediaType,
                  url: url ?? '',
                }}
                disabled={!isMessageFinal || !attachmentActions}
                onRemove={
                  attachmentActions
                    ? () => attachmentActions.remove(message.key, attachment.id)
                    : undefined
                }
              />
            )
          })}
          {hasMissingAttachments && (
            <>
              <p role='alert' className='text-destructive text-sm'>
                {t(ATTACHMENT_UNAVAILABLE)}
              </p>
              {attachmentActions && (
                <PromptInput
                  disabled={!isMessageFinal}
                  accept={ATTACHMENT_ACCEPT}
                  multiple
                  maxFiles={ATTACHMENT_MAX_FILES}
                  maxFileSize={ATTACHMENT_MAX_FILE_BYTES}
                  maxTotalFileSize={ATTACHMENT_MAX_SEND_BYTES}
                  attachmentIdleMs={ATTACHMENT_IDLE_MS}
                  validateFiles={validateDraftCapacity}
                  onFilesChange={onFilesChange}
                  onError={(error) => toast.error(t(error.message))}
                  onSubmit={(draft) => {
                    if (!draft.files?.length) return false
                    return attachmentActions.replace(message.key, draft.files)
                  }}
                >
                  <PromptInputHeader>
                    <PromptInputAttachments>
                      {(attachment) => (
                        <PromptInputAttachment data={attachment} />
                      )}
                    </PromptInputAttachments>
                  </PromptInputHeader>
                  <DropdownMenu>
                    <DropdownMenuTrigger
                      render={
                        <Button type='button' variant='outline' size='sm' />
                      }
                    >
                      {t('Reselect attachments')}
                    </DropdownMenuTrigger>
                    <DropdownMenuContent>
                      <PromptInputActionAddAttachments
                        label={t('Add photos or files')}
                      />
                    </DropdownMenuContent>
                  </DropdownMenu>
                  <PromptInputSubmit aria-label={t('Replace attachments')} />
                </PromptInput>
              )}
            </>
          )}
        </div>
      )}
      {hasSources && (
        <Sources>
          <SourcesTrigger count={sources.length} />
          <SourcesContent>
            {sources.map((source) => (
              <Source
                href={source.href}
                key={`${source.href}-${source.title}`}
                title={source.title}
              />
            ))}
          </SourcesContent>
        </Sources>
      )}

      {hasReasoning && (
        <Reasoning
          className='max-w-full'
          defaultOpen
          duration={message.reasoning?.duration}
          isStreaming={message.isReasoningStreaming}
        >
          <ReasoningTrigger />
          <ReasoningContent>{reasoningContent}</ReasoningContent>
        </Reasoning>
      )}

      {showLoader && (
        <div className='flex items-center gap-2 py-2'>
          <Loader />
          <Shimmer className='text-sm' duration={1}>
            {t('Responding...')}
          </Shimmer>
        </div>
      )}

      {isError && (
        <>
          <MessageError message={message} className='mb-2' />
          <MessageMetadata alignment={alignment} message={message} />
          {errorActions}
        </>
      )}

      {!isError && (showMessageContent || attachments.length > 0) && (
        <>
          {isSourceVisible ? (
            <CodeBlock
              code={versionContent}
              className='my-0'
              collapsedLines={24}
              defaultCollapsed={false}
              language='markdown'
              maxExpandedLines={48}
              showLineNumbers
              showToolbar
              title={t('Raw response')}
            >
              <CodeBlockCopyButton />
            </CodeBlock>
          ) : (
            <MessageContent
              variant='flat'
              className={cn('max-w-full', getMessageContentStyles())}
            >
              <Response final={isMessageFinal}>{displayContent}</Response>
            </MessageContent>
          )}
          <MessageMetadata alignment={alignment} message={message} />
          {actions}
        </>
      )}
    </div>
  )
}
