import { PanelLeftIcon } from 'lucide-react'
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
import { useState, useRef, useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { useAuthStore } from '@/stores/auth-store'

import { PlaygroundChat } from './components/chat/playground-chat'
import {
  ConversationPanel,
  StorageWarningBanner,
} from './components/conversations'
import { PlaygroundInput } from './components/input/playground-input'
import {
  useChatHandler,
  usePlaygroundConversation,
  usePlaygroundOptions,
  usePlaygroundState,
} from './hooks'
import type { SessionImportErrorCode } from './hooks/use-playground-state'
import {
  AttachmentActionsContext,
  releaseConversationAttachments,
  releaseRemovedMessageAttachments,
} from './lib/input/playground-attachments'

export function Playground() {
  const userId = useAuthStore((state) => state.auth.user?.id)
  return <PlaygroundSession key={userId ?? 'anonymous'} />
}

function PlaygroundSession() {
  const { t } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const {
    config,
    parameterEnabled,
    conversations,
    projects,
    activeConversationId,
    messages,
    isLoadingMessages,
    storageFailure,
    updateMessages,
    setModels,
    setGroups,
    updateConfig,
    updateParameterEnabled,
    clearMessages,
    createConversation,
    switchConversation,
    renameConversation,
    deleteConversation,
    archiveConversation,
    createProject,
    renameProject,
    deleteProject,
    moveConversationToProject,
    exportConversations,
    importConversations,
    dismissStorageFailure,
  } = usePlaygroundState()
  const [isHistoryOpen, setIsHistoryOpen] = useState(false)
  const composerRef = useRef<HTMLDivElement>(null)
  const focusComposerAfterHistoryRef = useRef(false)
  const mountedRef = useRef(false)
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  const { sendChat, stopGeneration, isGenerating } = useChatHandler({
    config,
    parameterEnabled,
    onMessageUpdate: updateMessages,
  })

  const {
    attachmentActions,
    getSendHistory,
    editingMessageKey,
    handleSendMessage,
    handleRegenerateMessage,
    handleEditMessage,
    handleEditOpenChange,
    applyEdit,
    handleDeleteMessage,
  } = usePlaygroundConversation({
    messages,
    conversationId: activeConversationId,
    updateMessages,
    sendChat,
  })

  const handleClearMessages = () => {
    handleEditOpenChange(false)
    releaseRemovedMessageAttachments(messages, [])
    clearMessages()
  }

  const {
    models,
    groups,
    isLoadingModels,
    channels,
    channelOptions,
    channelUnavailable,
    canSend,
  } = usePlaygroundOptions({
    currentGroup: config.group,
    currentModel: config.model,
    currentChannel: config.channel_id,
    setGroups,
    setModels,
    updateConfig,
  })

  // A reply streams into the conversation that is active when it starts, so a
  // conversation switch stops the generation instead of mixing the two chats.
  const runConversationAction = (action: () => void) => {
    if (isGenerating) stopGeneration()
    handleEditOpenChange(false)
    action()
    setIsHistoryOpen(false)
  }

  const handleSelectConversation = (conversationId: string) => {
    if (conversationId === activeConversationId) {
      setIsHistoryOpen(false)
      return
    }

    runConversationAction(() => switchConversation(conversationId))
  }

  const handleCreateConversation = (projectId?: string) => {
    focusComposerAfterHistoryRef.current = isHistoryOpen
    runConversationAction(() => {
      createConversation(projectId ?? null)
    })
    // Desktop creation has no Sheet to close. Mobile focuses after the modal
    // releases its focus trap, rather than racing its return-focus behavior.
    if (!isHistoryOpen) {
      requestAnimationFrame(() => {
        composerRef.current?.querySelector('textarea')?.focus()
      })
    }
  }

  const handleDeleteConversation = (conversationId: string) => {
    runConversationAction(() => {
      releaseConversationAttachments(conversationId)
      deleteConversation(conversationId)
    })
  }

  const handleArchiveConversation = (
    conversationId: string,
    archived: boolean
  ) => {
    runConversationAction(() => archiveConversation(conversationId, archived))
  }

  const handleImportConversations = async (file: File) => {
    const owner = useAuthStore.getState().auth.user?.id
    const sessionId = useAuthStore.getState().auth.session?.sid
    const result = await importConversations(file)
    if (
      !mountedRef.current ||
      useAuthStore.getState().auth.user?.id !== owner ||
      useAuthStore.getState().auth.session?.sid !== sessionId
    ) {
      return
    }
    if (result.status === 'cancelled') return
    if (result.status === 'ok') {
      toast.success(t('Imported {{count}} chats', { count: result.imported }))
      return
    }
    const importErrors: Record<SessionImportErrorCode, string> = {
      loading: 'Playground is still loading. Try again in a moment.',
      'unreadable-file': 'Choose a playground .zip or .json export.',
      'too-large': 'This export is too large to import.',
      'unsupported-version': 'This export was created by a newer version.',
      'unsupported-compression':
        'This export uses a compression this browser cannot read.',
      'invalid-archive': 'This file is not a valid playground export.',
      storage: 'There is not enough browser storage to import this export.',
    }
    toast.error(t(importErrors[result.code]))
  }

  const activeConversation = conversations.find(
    (conversation) => conversation.id === activeConversationId
  )
  const activeTitle = activeConversation?.title || t('New chat')

  const conversationPanel = (
    <ConversationPanel
      activeConversationId={activeConversationId}
      conversations={conversations}
      onCreate={handleCreateConversation}
      onCreateInProject={handleCreateConversation}
      onCreateProject={createProject}
      onDelete={handleDeleteConversation}
      onDeleteProject={deleteProject}
      onExport={exportConversations}
      onImport={handleImportConversations}
      onMoveToProject={moveConversationToProject}
      onArchive={handleArchiveConversation}
      onRename={renameConversation}
      onRenameProject={renameProject}
      onSelect={handleSelectConversation}
      projects={projects}
    />
  )

  const content = (
    <div className='flex size-full min-h-0 overflow-hidden'>
      <aside className='hidden w-64 shrink-0 flex-col border-e lg:flex'>
        {conversationPanel}
      </aside>

      <div className='flex min-w-0 flex-1 flex-col overflow-hidden'>
        <div className='flex items-center gap-2 border-b px-3 py-1.5 lg:hidden'>
          <Button
            aria-label={t('Open chat list')}
            size='icon'
            type='button'
            variant='ghost'
            onClick={() => setIsHistoryOpen(true)}
          >
            <PanelLeftIcon className='size-4' />
          </Button>
          <span className='min-w-0 flex-1 truncate text-sm font-medium'>
            {activeTitle}
          </span>
        </div>

        <StorageWarningBanner
          failure={storageFailure}
          onDismiss={dismissStorageFailure}
        />

        {/* Full-width scroll container: scrolling works even over side whitespace */}
        <div className='flex min-h-0 flex-1 flex-col overflow-hidden'>
          <PlaygroundChat
            messages={messages}
            isLoadingMessages={isLoadingMessages}
            onRegenerateMessage={(...args) => {
              if (canSend) handleRegenerateMessage(...args)
            }}
            onEditMessage={handleEditMessage}
            onDeleteMessage={handleDeleteMessage}
            onSelectPrompt={(text) => {
              if (canSend) void handleSendMessage(text)
            }}
            isGenerating={isGenerating}
            editingKey={editingMessageKey}
            onCancelEdit={handleEditOpenChange}
            onSaveEdit={(newContent) => applyEdit(newContent, false)}
            onSaveEditAndSubmit={(newContent) => {
              if (canSend) applyEdit(newContent, true)
            }}
          />
        </div>

        {/* Input area: center content and constrain to the same container width */}
        <div className='mx-auto w-full max-w-4xl' ref={composerRef}>
          <PlaygroundInput
            key={`${userId}:${activeConversationId}`}
            messages={messages}
            getSendHistory={getSendHistory}
            channels={channels}
            channelOptions={channelOptions}
            channelValue={config.channel_id}
            onChannelChange={(value) => updateConfig('channel_id', value)}
            channelUnavailable={channelUnavailable}
            canSend={canSend}
            config={config}
            disabled={isGenerating}
            groups={groups}
            groupValue={config.group}
            isGenerating={isGenerating}
            isModelLoading={isLoadingModels}
            modelValue={config.model}
            models={models}
            onGroupChange={(value) => updateConfig('group', value)}
            onConfigChange={updateConfig}
            onClearMessages={handleClearMessages}
            onModelChange={(value) => updateConfig('model', value)}
            onParameterEnabledChange={updateParameterEnabled}
            onStop={stopGeneration}
            onSubmit={handleSendMessage}
            parameterEnabled={parameterEnabled}
            hasMessages={messages.length > 0}
          />
        </div>
      </div>

      <Sheet open={isHistoryOpen} onOpenChange={setIsHistoryOpen}>
        <SheetContent
          side='left'
          className='w-72 gap-0 sm:max-w-xs'
          finalFocus={() => {
            if (focusComposerAfterHistoryRef.current) {
              focusComposerAfterHistoryRef.current = false
              return composerRef.current?.querySelector('textarea') ?? false
            }
            return true
          }}
        >
          <SheetHeader className='px-3 pt-3'>
            <SheetTitle>{t('Chat history')}</SheetTitle>
          </SheetHeader>
          <div className='flex min-h-0 flex-1 flex-col'>
            {conversationPanel}
          </div>
        </SheetContent>
      </Sheet>
    </div>
  )

  return (
    <AttachmentActionsContext.Provider
      value={isGenerating ? null : (attachmentActions ?? null)}
    >
      {content}
    </AttachmentActionsContext.Provider>
  )
}
