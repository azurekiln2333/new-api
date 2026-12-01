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
import { nanoid } from 'nanoid'
import { createContext, useCallback, useEffect, useRef } from 'react'

import type { PromptInputFile } from '@/components/ai-elements/prompt-input'
import { useAuthStore } from '@/stores/auth-store'

import type { Message, PlaygroundAttachment } from '../../types'

export const ATTACHMENT_MAX_FILES = 4
export const ATTACHMENT_MAX_FILE_BYTES = 2 * 1024 * 1024
export const ATTACHMENT_MAX_SEND_BYTES = 4 * 1024 * 1024
export const ATTACHMENT_MAX_TAB_BYTES = 16 * 1024 * 1024
export const ATTACHMENT_IDLE_MS = 30 * 60 * 1000
export const ATTACHMENT_MEDIA_TYPES = [
  'image/png',
  'image/jpeg',
  'image/webp',
  'image/gif',
  'application/pdf',
  'text/plain',
] as const
export const ATTACHMENT_ACCEPT = ATTACHMENT_MEDIA_TYPES.join(',')
export const ATTACHMENT_UNAVAILABLE =
  'Attachments are unavailable. Reselect or remove them before sending.'
export const ATTACHMENT_LIMIT_ERROR =
  'Use up to 4 attachments, 2 MiB each and 4 MiB total including chat history.'
export const ATTACHMENT_TYPE_ERROR =
  'Supported attachments: PNG, JPEG, WebP, GIF, PDF and plain text.'
export const ATTACHMENT_MEMORY_ERROR =
  'Attachment memory is full. Remove attachments or wait for expiry.'

interface StoredAttachment {
  descriptor: PlaygroundAttachment
  owner: number
  dataUrl: string
  touchedAt: number
  conversationId?: string | null
}

export const AttachmentActionsContext = createContext<{
  replace: (messageKey: string, files: FileUIPart[]) => boolean
  remove: (messageKey: string, attachmentId: string) => void
} | null>(null)

const attachments = new Map<string, StoredAttachment>()
const draftBytes = new Map<string, number>()
let expiryTimer: ReturnType<typeof setTimeout> | undefined
let revision = 0
const listeners = new Set<() => void>()

function notify(): void {
  revision += 1
  for (const listener of listeners) listener()
}

function scheduleExpiry(): void {
  if (expiryTimer !== undefined) clearTimeout(expiryTimer)
  expiryTimer = undefined
  if (attachments.size === 0) return
  let earliest = Date.now()
  for (const entry of attachments.values()) earliest = Math.min(earliest, entry.touchedAt)
  expiryTimer = setTimeout(
    expireAttachments,
    Math.max(0, earliest + ATTACHMENT_IDLE_MS - Date.now())
  )
}

function expireAttachments(): void {
  const now = Date.now()
  let changed = false
  for (const [id, entry] of attachments) {
    if (now - entry.touchedAt >= ATTACHMENT_IDLE_MS) {
      attachments.delete(id)
      changed = true
    }
  }
  if (changed) notify()
  scheduleExpiry()
}

// Account changes release all bytes; an earlier account can never resolve them.
useAuthStore.subscribe((state, previous) => {
  if (state.auth.user?.id === previous.auth.user?.id) return
  attachments.clear()
  draftBytes.clear()
  if (expiryTimer !== undefined) clearTimeout(expiryTimer)
  expiryTimer = undefined
  notify()
})

export function subscribeAttachments(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function attachmentRevision(): number {
  return revision
}

export function resolveAttachment(
  descriptor: PlaygroundAttachment,
  touch = false
): string | undefined {
  const owner = useAuthStore.getState().auth.user?.id
  const entry = attachments.get(descriptor.id)
  if (
    !entry ||
    owner == null ||
    entry.owner !== owner ||
    entry.descriptor.size !== descriptor.size ||
    entry.descriptor.mediaType !== descriptor.mediaType ||
    entry.descriptor.filename !== descriptor.filename ||
    Date.now() - entry.touchedAt >= ATTACHMENT_IDLE_MS
  ) {
    return undefined
  }
  if (touch) {
    entry.touchedAt = Date.now()
    scheduleExpiry()
  }
  return entry.dataUrl
}

export function releaseAttachments(descriptors: PlaygroundAttachment[]): void {
  let changed = false
  for (const descriptor of descriptors) {
    changed = attachments.delete(descriptor.id) || changed
  }
  if (changed) {
    scheduleExpiry()
    notify()
  }
}

export function releaseRemovedMessageAttachments(
  previous: Message[],
  next: Message[]
): void {
  const retained = new Set(next.flatMap((message) =>
    message.versions.flatMap((version) => version.attachments?.map((item) => item.id) ?? [])))
  releaseAttachments(previous.flatMap((message) =>
    message.versions.flatMap((version) => version.attachments ?? []))
    .filter((descriptor) => !retained.has(descriptor.id)))
}

export function releaseConversationAttachments(conversationId: string): void {
  releaseAttachments([...attachments.values()]
    .filter((entry) => entry.conversationId === conversationId)
    .map((entry) => entry.descriptor))
}

/** Validate the encoded representation and derive decoded bytes, never trust metadata. */
export function inspectAttachment(part: FileUIPart): number {
  if (!ATTACHMENT_MEDIA_TYPES.some((type) => type === part.mediaType)) {
    throw new Error(ATTACHMENT_TYPE_ERROR)
  }
  const prefix = `data:${part.mediaType};base64,`
  if (!part.url.startsWith(prefix)) throw new Error(ATTACHMENT_TYPE_ERROR)
  const encoded = part.url.slice(prefix.length)
  if (encoded.length > 4 * Math.ceil(ATTACHMENT_MAX_FILE_BYTES / 3)) {
    throw new Error(ATTACHMENT_LIMIT_ERROR)
  }
  if (encoded.length === 0 || encoded.length % 4 !== 0 || !/^[A-Za-z0-9+/]*={0,2}$/.test(encoded)) {
    throw new Error(ATTACHMENT_TYPE_ERROR)
  }
  let size: number
  try {
    const decoded = atob(encoded)
    if (btoa(decoded) !== encoded) throw new Error(ATTACHMENT_TYPE_ERROR)
    size = decoded.length
  } catch {
    throw new Error(ATTACHMENT_TYPE_ERROR)
  }
  if (size > ATTACHMENT_MAX_FILE_BYTES) throw new Error(ATTACHMENT_LIMIT_ERROR)
  return size
}

export function useAttachmentDraft() {
  const ids = useRef(new Set<string>())
  const owner = useRef(useAuthStore.getState().auth.user?.id)
  const onFilesChange = useCallback((files: PromptInputFile[]) => {
    for (const id of ids.current) draftBytes.delete(id)
    if (owner.current !== useAuthStore.getState().auth.user?.id) return
    ids.current = new Set(files.map((file) => file.id))
    for (const file of files) draftBytes.set(file.id, file.size ?? 0)
  }, [])
  useEffect(
    () => () => {
      for (const id of ids.current) draftBytes.delete(id)
    },
    []
  )
  return onFilesChange
}

function attachmentMemoryBytes(): number {
  let total = 0
  for (const entry of attachments.values()) total += entry.descriptor.size
  for (const [id, size] of draftBytes) {
    if (!attachments.has(id)) total += size
  }
  return total
}

export function validateDraftCapacity(incoming: File[]): string | undefined {
  if (useAuthStore.getState().auth.user?.id == null) return ATTACHMENT_UNAVAILABLE
  expireAttachments()
  const incomingSize = incoming.reduce((sum, file) => sum + file.size, 0)
  if (attachmentMemoryBytes() + incomingSize > ATTACHMENT_MAX_TAB_BYTES) {
    return ATTACHMENT_MEMORY_ERROR
  }
  return undefined
}

export function retainAttachments(
  parts: (FileUIPart & { id?: string })[],
  conversationId?: string | null
): PlaygroundAttachment[] {
  const owner = useAuthStore.getState().auth.user?.id
  if (owner == null) throw new Error(ATTACHMENT_UNAVAILABLE)
  expireAttachments()
  if (parts.length > ATTACHMENT_MAX_FILES) throw new Error(ATTACHMENT_LIMIT_ERROR)
  const sizes = parts.map(inspectAttachment)
  const total = sizes.reduce((sum, size) => sum + size, 0)
  if (
    total > ATTACHMENT_MAX_SEND_BYTES
  ) {
    throw new Error(ATTACHMENT_LIMIT_ERROR)
  }
  const ids = parts.map((part) => part.id).filter((id) => id !== undefined)
  if (new Set(ids).size !== ids.length) throw new Error(ATTACHMENT_TYPE_ERROR)
  const additionalBytes = parts.reduce((sum, part, index) => {
    const existingSize = part.id
      ? (attachments.get(part.id)?.descriptor.size ??
        draftBytes.get(part.id) ??
        0)
      : 0
    return sum + Math.max(0, sizes[index] - existingSize)
  }, 0)
  if (attachmentMemoryBytes() + additionalBytes > ATTACHMENT_MAX_TAB_BYTES) {
    throw new Error(ATTACHMENT_MEMORY_ERROR)
  }
  const descriptors = parts.map((part, index) => ({
    id: part.id ?? nanoid(),
    filename: (part.filename || 'attachment').slice(0, 255),
    mediaType: part.mediaType,
    size: sizes[index],
  }))
  for (let index = 0; index < parts.length; index++) {
    const existing = attachments.get(descriptors[index].id)
    if (existing && (existing.dataUrl !== parts[index].url ||
      existing.descriptor.filename !== descriptors[index].filename ||
      existing.descriptor.mediaType !== descriptors[index].mediaType)) {
      throw new Error(ATTACHMENT_TYPE_ERROR)
    }
  }
  for (let index = 0; index < parts.length; index++) {
    const descriptor = descriptors[index]
    attachments.set(descriptor.id, {
      descriptor,
      owner,
      dataUrl: parts[index].url,
      touchedAt: Date.now(),
      conversationId,
    })
  }
  scheduleExpiry()
  notify()
  return descriptors
}

export function validateDraftSend(
  messages: Message[],
  text: string,
  files: PromptInputFile[]
): void {
  const latestUser = messages.at(-2)
  const previousFiles = latestUser?.versions[0]?.attachments ?? []
  const retrying =
    latestUser?.from === 'user' &&
    latestUser.versions[0]?.content === text &&
    previousFiles.length === files.length &&
    files.every((file, index) => file.id === previousFiles[index]?.id)
  const history = retrying ? messages.slice(0, -2) : messages
  validateMessageAttachments(history)
  const descriptors = history.flatMap(
    (message) => message.versions[0]?.attachments ?? []
  )
  const bytes =
    descriptors.reduce((sum, item) => sum + item.size, 0) +
    files.reduce((sum, file) => sum + (file.size ?? 0), 0)
  if (
    descriptors.length + files.length > ATTACHMENT_MAX_FILES ||
    bytes > ATTACHMENT_MAX_SEND_BYTES
  ) {
    throw new Error(ATTACHMENT_LIMIT_ERROR)
  }
}

export function validateMessageAttachments(messages: Message[]): void {
  let count = 0
  let size = 0
  for (const message of messages) {
    for (const descriptor of message.versions[0]?.attachments ?? []) {
      count += 1
      size += descriptor.size
      if (!resolveAttachment(descriptor)) throw new Error(ATTACHMENT_UNAVAILABLE)
      if (count > ATTACHMENT_MAX_FILES || size > ATTACHMENT_MAX_SEND_BYTES) {
        throw new Error(ATTACHMENT_LIMIT_ERROR)
      }
    }
  }
}
