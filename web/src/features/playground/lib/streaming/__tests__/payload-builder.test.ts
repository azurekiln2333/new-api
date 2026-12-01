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
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { DEFAULT_CONFIG, DEFAULT_PARAMETER_ENABLED } from '../../../constants'
import type {
  Message,
  ParameterEnabled,
  PlaygroundConfig,
} from '../../../types'
import {
  ATTACHMENT_IDLE_MS,
  ATTACHMENT_LIMIT_ERROR,
  ATTACHMENT_UNAVAILABLE,
  retainAttachments,
  resolveAttachment,
  releaseAttachments,
  releaseConversationAttachments,
  releaseRemovedMessageAttachments,
} from '../../input/playground-attachments'
import {
  applyMessageEdit,
  createRegeneratedMessages,
} from '../../message/conversation-message-utils'
import { getMessageContent } from '../../message/message-utils'
import {
  loadConversationMessages,
  saveConversationMessages,
} from '../../storage/storage'
import { buildChatCompletionPayload } from '../payload-builder'

const originalAuth = useAuthStore.getState().auth

beforeEach(() => {
  localStorage.clear()
  useAuthStore
    .getState()
    .auth.setUser({ id: 101, username: 'attachments', role: 1 })
})

afterEach(() => {
  useAuthStore.getState().auth.setUser(null)
  useAuthStore.setState({ auth: originalAuth })
  localStorage.clear()
  vi.useRealTimers()
})

function inlineFile(
  mediaType: string,
  filename: string,
  bytes = 'file'
): FileUIPart {
  return {
    type: 'file',
    mediaType,
    filename,
    url: `data:${mediaType};base64,${btoa(bytes)}`,
  }
}

function attachmentMessage(files: FileUIPart[], key = 'user'): Message {
  return {
    key,
    from: 'user',
    versions: [
      { id: key, content: 'Describe', attachments: retainAttachments(files) },
    ],
  }
}

const messages: Message[] = [
  { key: 'm1', from: 'user', versions: [{ id: 'm1-v1', content: 'hi' }] },
]

function payloadFor(
  config: Partial<PlaygroundConfig>,
  parameterEnabled: Partial<ParameterEnabled> = {}
) {
  return buildChatCompletionPayload(
    messages,
    { ...DEFAULT_CONFIG, ...config },
    { ...DEFAULT_PARAMETER_ENABLED, ...parameterEnabled }
  )
}

describe('buildChatCompletionPayload reasoning effort', () => {
  test('sends the configured reasoning effort only when the parameter is enabled', () => {
    expect(
      payloadFor({ reasoning_effort: 'high' }, { reasoning_effort: true })
        .reasoning_effort
    ).toBe('high')

    expect(
      'reasoning_effort' in
        payloadFor({ reasoning_effort: 'high' }, { reasoning_effort: false })
    ).toBe(false)
    expect('reasoning_effort' in payloadFor({ reasoning_effort: 'high' })).toBe(
      false
    )
  })

  test('existing users keep sending no reasoning effort with the default config', () => {
    const payload = payloadFor({})

    expect(DEFAULT_CONFIG.reasoning_effort).toBe('medium')
    expect(DEFAULT_PARAMETER_ENABLED.reasoning_effort).toBe(false)
    expect('reasoning_effort' in payload).toBe(false)
  })
})

test('inline image and document parts preserve exact wire names, text copy and edit/regenerate history', () => {
  const image = inlineFile('image/png', 'image.png')
  const document = inlineFile('application/pdf', 'notes.pdf')
  const user = attachmentMessage([image, document])
  const reply: Message = {
    key: 'reply',
    from: 'assistant',
    versions: [{ id: 'reply', content: 'answer' }],
  }
  const history = [user, reply]
  const payload = buildChatCompletionPayload(
    history,
    DEFAULT_CONFIG,
    DEFAULT_PARAMETER_ENABLED
  )
  expect(payload.messages[0]).toEqual({
    role: 'user',
    content: [
      { type: 'text', text: 'Describe' },
      { type: 'image_url', image_url: { url: image.url } },
      {
        type: 'file',
        file: { filename: 'notes.pdf', file_data: document.url },
      },
    ],
  })
  expect(getMessageContent(user)).toBe('Describe')
  const edited = applyMessageEdit(history, user.key, 'Updated text', true)
  expect(edited).not.toBeNull()
  const regenerated = createRegeneratedMessages(history, reply.key)
  expect(regenerated).not.toBeNull()
  if (edited === null || regenerated === null) {
    throw new Error('Expected edited and regenerated message histories')
  }
  expect(
    buildChatCompletionPayload(
      edited.messages,
      DEFAULT_CONFIG,
      DEFAULT_PARAMETER_ENABLED
    ).messages[0].content
  ).toEqual([
    { type: 'text', text: 'Updated text' },
    { type: 'image_url', image_url: { url: image.url } },
    { type: 'file', file: { filename: 'notes.pdf', file_data: document.url } },
  ])
  expect(
    buildChatCompletionPayload(
      regenerated,
      DEFAULT_CONFIG,
      DEFAULT_PARAMETER_ENABLED
    ).messages[0]
  ).toEqual(payload.messages[0])
})

test('saved histories contain descriptors only and lost bytes block replay after account change', () => {
  const user = attachmentMessage([inlineFile('text/plain', 'notes.txt')])
  const descriptor = user.versions[0].attachments?.[0]
  if (!descriptor) throw new Error('Expected the saved attachment descriptor')
  expect(saveConversationMessages('chat', [user])).toBe('ok')
  const saved = Array.from({ length: localStorage.length }, (_, index) => {
    const key = localStorage.key(index)
    if (key === null) throw new Error('Expected the saved conversation key')
    return localStorage.getItem(key)
  }).join('')
  expect(saved).toContain('notes.txt')
  expect(saved).not.toContain('base64')
  expect(saved).not.toContain('file_data')
  const restored = loadConversationMessages('chat')
  expect(restored?.[0].versions[0].attachments).toEqual([descriptor])
  if (restored === null) {
    throw new Error('Expected the restored message history')
  }
  useAuthStore.getState().auth.setUser({ id: 102, username: 'other', role: 1 })
  expect(resolveAttachment(descriptor)).toBeUndefined()
  expect(() =>
    buildChatCompletionPayload(
      restored,
      DEFAULT_CONFIG,
      DEFAULT_PARAMETER_ENABLED
    )
  ).toThrow(ATTACHMENT_UNAVAILABLE)
})

test('idle expiry releases only expired media and a newer attachment remains usable', () => {
  vi.useFakeTimers()
  const oldMessage = attachmentMessage([inlineFile('image/jpeg', 'old.jpg')])
  vi.advanceTimersByTime(ATTACHMENT_IDLE_MS - 1000)
  const liveMessage = attachmentMessage(
    [inlineFile('image/webp', 'live.webp')],
    'live'
  )
  vi.advanceTimersByTime(1000)
  expect(() =>
    buildChatCompletionPayload(
      [oldMessage],
      DEFAULT_CONFIG,
      DEFAULT_PARAMETER_ENABLED
    )
  ).toThrow(ATTACHMENT_UNAVAILABLE)
  expect(
    buildChatCompletionPayload(
      [liveMessage],
      DEFAULT_CONFIG,
      DEFAULT_PARAMETER_ENABLED
    ).messages
  ).toHaveLength(1)
})

test('actual resent attachment count and decoded byte limits include earlier messages', () => {
  const twoMiB = 'x'.repeat(2 * 1024 * 1024)
  const image = inlineFile('image/gif', 'limit.gif', twoMiB)
  const first = attachmentMessage([image], 'first')
  const second = attachmentMessage([image], 'second')
  expect(
    buildChatCompletionPayload(
      [first, second],
      DEFAULT_CONFIG,
      DEFAULT_PARAMETER_ENABLED
    ).messages
  ).toHaveLength(2)
  const extra = attachmentMessage(
    [inlineFile('text/plain', 'extra.txt', 'x')],
    'extra'
  )
  expect(() =>
    buildChatCompletionPayload(
      [first, second, extra],
      DEFAULT_CONFIG,
      DEFAULT_PARAMETER_ENABLED
    )
  ).toThrow(ATTACHMENT_LIMIT_ERROR)
  expect(() =>
    retainAttachments([inlineFile('text/plain', 'oversized.txt', `${twoMiB}x`)])
  ).toThrow(ATTACHMENT_LIMIT_ERROR)
  const tiny = attachmentMessage([inlineFile('text/plain', 'tiny.txt', 'x')])
  expect(
    buildChatCompletionPayload(
      [tiny, tiny, tiny, tiny],
      DEFAULT_CONFIG,
      DEFAULT_PARAMETER_ENABLED
    ).messages
  ).toHaveLength(4)
  expect(() =>
    buildChatCompletionPayload(
      [tiny, tiny, tiny, tiny, tiny],
      DEFAULT_CONFIG,
      DEFAULT_PARAMETER_ENABLED
    )
  ).toThrow(ATTACHMENT_LIMIT_ERROR)
})

test('the finite tab budget rejects new bytes without evicting earlier live attachments', () => {
  const file = inlineFile(
    'application/pdf',
    'limit.pdf',
    'x'.repeat(2 * 1024 * 1024)
  )
  const batches = [0, 1, 2, 3].map((index) =>
    attachmentMessage([file, file], `batch-${index}`)
  )
  expect(() =>
    retainAttachments([inlineFile('text/plain', 'extra.txt', 'x')])
  ).toThrow('Attachment memory is full')
  const descriptor = batches[0].versions[0].attachments?.[0]
  if (!descriptor) throw new Error('Expected the live attachment descriptor')
  expect(resolveAttachment(descriptor)).toBe(file.url)
})

test.each([
  inlineFile('image/svg+xml', 'unsafe.svg'),
  { ...inlineFile('image/png', 'bad.png'), url: 'data:image/png;base64,!!!!' },
  {
    ...inlineFile('text/plain', 'bad.txt'),
    url: 'https://example.invalid/file',
  },
  inlineFile('text/plain', 'empty.txt', ''),
  {
    ...inlineFile('text/plain', 'trailing-bits.txt'),
    url: 'data:text/plain;base64,Zh==',
  },
])(
  'unsupported or malformed attachment $filename fails before request construction',
  (file) => {
    expect(() => retainAttachments([file])).toThrow()
  }
)

test('text-only content stays a string and descriptors never serialize transient payload fields', () => {
  expect(payloadFor({}).messages[0]).toEqual({ role: 'user', content: 'hi' })
  const file = inlineFile('text/plain', 'notes.txt')
  const message = attachmentMessage([file])
  const descriptor = message.versions[0].attachments?.[0]
  if (!descriptor) {
    throw new Error('Expected the transient attachment descriptor')
  }
  Object.assign(descriptor, {
    url: file.url,
    file_data: file.url,
    bytes: 'private-bytes',
  })
  expect(saveConversationMessages('metadata', [message])).toBe('ok')
  const restored = loadConversationMessages('metadata')
  if (restored === null) {
    throw new Error('Expected the restored message history')
  }
  expect(restored[0].versions[0].attachments).toEqual([
    {
      id: descriptor.id,
      filename: 'notes.txt',
      mediaType: 'text/plain',
      size: 4,
    },
  ])
  releaseAttachments([descriptor])
  expect(() =>
    buildChatCompletionPayload(
      restored,
      DEFAULT_CONFIG,
      DEFAULT_PARAMETER_ENABLED
    )
  ).toThrow(ATTACHMENT_UNAVAILABLE)
  const edited = applyMessageEdit(
    restored,
    message.key,
    'Edited after reload',
    true
  )
  const regenerated = createRegeneratedMessages(restored, message.key)
  if (edited === null || regenerated === null) {
    throw new Error('Expected edited and regenerated message histories')
  }
  for (const replay of [edited.messages, regenerated]) {
    expect(() =>
      buildChatCompletionPayload(
        replay,
        DEFAULT_CONFIG,
        DEFAULT_PARAMETER_ENABLED
      )
    ).toThrow(ATTACHMENT_UNAVAILABLE)
  }
})

test('removing one occurrence preserves shared versions and deleting a conversation releases its media only', () => {
  const [descriptor] = retainAttachments(
    [inlineFile('text/plain', 'shared.txt')],
    'first-chat'
  )
  const first: Message = {
    key: 'first',
    from: 'user',
    versions: [{ id: 'first', content: 'One', attachments: [descriptor] }],
  }
  const second: Message = {
    key: 'second',
    from: 'user',
    versions: [{ id: 'second', content: 'Two', attachments: [descriptor] }],
  }
  const [other] = retainAttachments(
    [inlineFile('text/plain', 'other.txt')],
    'other-chat'
  )
  releaseRemovedMessageAttachments([first, second], [second])
  expect(resolveAttachment(descriptor)).toBeDefined()
  releaseConversationAttachments('first-chat')
  expect(resolveAttachment(descriptor)).toBeUndefined()
  expect(resolveAttachment(other)).toBeDefined()
})

test('web search is off by default and only sends intent when enabled', () => {
  expect(DEFAULT_CONFIG.web_search).toBe(false)
  expect(payloadFor({})).not.toHaveProperty('web_search_options')
  expect(payloadFor({ web_search: true }).web_search_options).toEqual({
    search_context_size: 'medium',
  })
  expect(payloadFor({ web_search: false })).not.toHaveProperty(
    'web_search_options'
  )
})
