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
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { useAuthStore } from '@/stores/auth-store'

import {
  appendUserMessagePair,
  applyMessageEdit,
  createRegeneratedMessages,
  removeMessageByKey,
} from '../lib'
import {
  releaseAttachments,
  releaseRemovedMessageAttachments,
  retainAttachments,
  validateMessageAttachments,
} from '../lib/input/playground-attachments'
import type { Message } from '../types'

type UsePlaygroundConversationOptions = {
  messages: Message[]
  conversationId?: string | null
  updateMessages: (
    updater: Message[] | ((prev: Message[]) => Message[])
  ) => void
  sendChat: (messages: Message[]) => Promise<boolean>
}

export function usePlaygroundConversation({
  messages,
  conversationId,
  updateMessages,
  sendChat,
}: UsePlaygroundConversationOptions) {
  const { t } = useTranslation()
  const mounted = useRef(true)
  const sessionOwner = useRef(useAuthStore.getState().auth.user?.id)
  const activeConversation = useRef(conversationId)
  activeConversation.current = conversationId
  const rejectedDraft = useRef<{ userKey: string; assistantKey: string; text: string; ids: string[] } | null>(null)
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])
  const [editingMessageKey, setEditingMessageKey] = useState<string | null>(
    null
  )

  const handleSendMessage = useCallback(
    async (text: string, files: (FileUIPart & { id?: string })[] = []): Promise<boolean> => {
      if (!mounted.current || sessionOwner.current !== useAuthStore.getState().auth.user?.id) return false
      const previousDraft = rejectedDraft.current
      const retryingDraft = previousDraft && previousDraft.text === text &&
        previousDraft.userKey === messages.at(-2)?.key &&
        previousDraft.assistantKey === messages.at(-1)?.key &&
        files.length === previousDraft.ids.length &&
        files.every((file, index) => file.id === previousDraft.ids[index])
      const history = retryingDraft ? messages.slice(0, -2) : messages
      const descriptors = retainAttachments(files, conversationId)
      const nextMessages = appendUserMessagePair(history, text)
      nextMessages[nextMessages.length - 2].versions[0].attachments = descriptors
      try {
        validateMessageAttachments(nextMessages)
      } catch (error) {
        const retainedIds = new Set(messages.flatMap((message) =>
          message.versions.flatMap((version) => version.attachments?.map((item) => item.id) ?? [])))
        releaseAttachments(descriptors.filter((descriptor) => !retainedIds.has(descriptor.id)))
        throw error
      }
      const owner = useAuthStore.getState().auth.user?.id
      const submittedConversation = conversationId
      updateMessages(nextMessages)
      let accepted = false
      try {
        accepted = await sendChat(nextMessages)
      } catch {
        // Keep this exact draft for an explicit retry, including thrown failures.
      }
      if (!mounted.current || activeConversation.current !== submittedConversation || owner !== useAuthStore.getState().auth.user?.id) return false
      rejectedDraft.current = accepted ? null : {
        userKey: nextMessages[nextMessages.length - 2].key,
        assistantKey: nextMessages[nextMessages.length - 1].key,
        text,
        ids: descriptors.map((descriptor) => descriptor.id),
      }
      return accepted
    },
    [conversationId, messages, updateMessages, sendChat]
  )

  const handleRegenerateMessage = useCallback(
    (message: Message) => {
      const nextMessages = createRegeneratedMessages(messages, message.key)
      if (!nextMessages) return
      try {
        validateMessageAttachments(nextMessages)
      } catch (error) {
        toast.error(t(error instanceof Error ? error.message : 'Operation failed'))
        return
      }
      updateMessages(nextMessages)
      releaseRemovedMessageAttachments(messages, nextMessages)
      void sendChat(nextMessages)
    },
    [messages, updateMessages, sendChat, t]
  )

  const handleEditMessage = useCallback((message: Message) => {
    setEditingMessageKey(message.key)
  }, [])

  const handleEditOpenChange = useCallback((open: boolean) => {
    if (!open) {
      setEditingMessageKey(null)
    }
  }, [])

  const applyEdit = useCallback(
    (newContent: string, shouldSubmit: boolean) => {
      if (!editingMessageKey) return

      const editResult = applyMessageEdit(
        messages,
        editingMessageKey,
        newContent,
        shouldSubmit
      )
      if (!editResult) return

      if (editResult.shouldSend) {
        try {
          validateMessageAttachments(editResult.messages)
        } catch (error) {
          toast.error(t(error instanceof Error ? error.message : 'Operation failed'))
          return
        }
      }
      setEditingMessageKey(null)
      updateMessages(editResult.messages)
      releaseRemovedMessageAttachments(messages, editResult.messages)

      if (editResult.shouldSend) {
        void sendChat(editResult.messages)
      }
    },
    [editingMessageKey, messages, updateMessages, sendChat, t]
  )

  const handleDeleteMessage = useCallback(
    (message: Message) => {
      const nextMessages = removeMessageByKey(messages, message.key)
      updateMessages(nextMessages)
      releaseRemovedMessageAttachments(messages, nextMessages)
    },
    [messages, updateMessages]
  )

  const attachmentActions = {
    replace: (messageKey: string, files: FileUIPart[]): boolean => {
      if (!mounted.current || sessionOwner.current !== useAuthStore.getState().auth.user?.id) return false
      const target = messages.find((message) => message.key === messageKey)
      if (!target) return false
      try {
        const descriptors = retainAttachments(files, conversationId)
        const nextMessages = messages.map((message) => message.key === messageKey
          ? {
              ...message,
              versions: [{ ...message.versions[0], attachments: descriptors }, ...message.versions.slice(1)],
            }
          : message)
        updateMessages(nextMessages)
        releaseRemovedMessageAttachments(messages, nextMessages)
        return true
      } catch (error) {
        toast.error(t(error instanceof Error ? error.message : 'Operation failed'))
        return false
      }
    },
    remove: (messageKey: string, attachmentId: string) => {
      if (!mounted.current || sessionOwner.current !== useAuthStore.getState().auth.user?.id) return
      const target = messages.find((message) => message.key === messageKey)
      const previous = target?.versions[0]?.attachments ?? []
      const nextMessages = messages.map((message) => message.key === messageKey
        ? {
            ...message,
            versions: [{ ...message.versions[0], attachments: previous.filter((item) => item.id !== attachmentId) }, ...message.versions.slice(1)],
          }
        : message)
      updateMessages(nextMessages)
      releaseRemovedMessageAttachments(messages, nextMessages)
    },
  }

  return {
    attachmentActions,
    editingMessageKey,
    handleSendMessage,
    handleRegenerateMessage,
    handleEditMessage,
    handleEditOpenChange,
    applyEdit,
    handleDeleteMessage,
  }
}
