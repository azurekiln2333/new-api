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
import { act, renderHook, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { STORAGE_KEYS } from '../../constants'
import { groupConversationsByProject } from '../../lib/state/playground-state-utils'
import { loadConversationIndex } from '../../lib/storage/storage'
import { buildChatCompletionPayload } from '../../lib/streaming/payload-builder'
import type { Message } from '../../types'
import { usePlaygroundState } from '../use-playground-state'

function userMessage(content: string, key: string): Message {
  return { key, from: 'user', versions: [{ id: `${key}-v`, content }] }
}

async function renderPlaygroundState() {
  const view = renderHook(() => usePlaygroundState())
  await waitFor(() => {
    expect(view.result.current.isLoadingMessages).toBe(false)
  })

  return view
}

beforeEach(() => {
  localStorage.clear()
  useAuthStore.getState().auth.reset()
  useAuthStore.getState().auth.setUser({ id: 1, username: 'A', role: 1 })
})

afterEach(() => {
  localStorage.clear()
  useAuthStore.getState().auth.reset()
})

describe('usePlaygroundState conversations', () => {
  test('creates and restores an empty project without adding or switching chats', async () => {
    const view = await renderPlaygroundState()
    const conversations = view.result.current.conversations
    const activeId = view.result.current.activeConversationId
    let projectId: string | null = null

    act(() => {
      projectId = view.result.current.createProject('  Research  ')
    })

    expect(projectId).not.toBeNull()
    expect(view.result.current.conversations).toEqual(conversations)
    expect(view.result.current.activeConversationId).toBe(activeId)
    expect(view.result.current.messages).toEqual([])
    expect(
      groupConversationsByProject(
        view.result.current.conversations,
        view.result.current.projects
      )[0]
    ).toEqual({ projectId, name: 'Research', conversations: [] })
    view.unmount()

    const reloaded = await renderPlaygroundState()
    expect(reloaded.result.current.conversations).toEqual(conversations)
    expect(reloaded.result.current.activeConversationId).toBe(activeId)
    expect(
      groupConversationsByProject(
        reloaded.result.current.conversations,
        reloaded.result.current.projects
      )[0]
    ).toEqual({ projectId, name: 'Research', conversations: [] })
    reloaded.unmount()
  })

  test('createConversation(projectId) starts a fresh grouped chat instead of reusing the empty draft', async () => {
    const view = await renderPlaygroundState()
    const before = view.result.current.conversations
    let projectId: string | null = null
    act(() => {
      projectId = view.result.current.createProject('Research')
    })

    let createdId = ''
    act(() => {
      createdId = view.result.current.createConversation(projectId)
    })

    const created = view.result.current.conversations.find(
      (conversation) => conversation.id === createdId
    )
    expect(created).toMatchObject({ id: createdId, projectId })
    expect(view.result.current.activeConversationId).toBe(createdId)
    expect(view.result.current.conversations).toHaveLength(before.length + 1)
    view.unmount()

    const reloaded = await renderPlaygroundState()
    expect(
      reloaded.result.current.conversations.find(
        (conversation) => conversation.id === createdId
      )?.projectId
    ).toBe(projectId)
    reloaded.unmount()
  })

  test('deleting a project ungroups its chat and preserves saved messages', async () => {
    const view = await renderPlaygroundState()
    const conversationId = view.result.current.activeConversationId ?? ''
    const messages = [userMessage('Keep this history', 'keep')]
    let projectId: string | null = null
    act(() => {
      projectId = view.result.current.createProject('Research')
    })
    act(() => {
      view.result.current.moveConversationToProject(conversationId, projectId)
      view.result.current.updateMessages(messages)
    })
    expect(view.result.current.conversations[0].projectId).toBe(projectId)

    act(() => {
      view.result.current.deleteProject(projectId ?? '')
    })

    expect(view.result.current.projects).toEqual([])
    expect(view.result.current.conversations).toHaveLength(1)
    expect(view.result.current.conversations[0].projectId).toBeUndefined()
    expect(view.result.current.activeConversationId).toBe(conversationId)
    expect(view.result.current.messages).toEqual(messages)
    view.unmount()

    const reloaded = await renderPlaygroundState()
    expect(reloaded.result.current.projects).toEqual([])
    expect(reloaded.result.current.conversations).toHaveLength(1)
    expect(reloaded.result.current.conversations[0].projectId).toBeUndefined()
    expect(reloaded.result.current.messages).toEqual(messages)
    reloaded.unmount()
  })

  test('keeps a new project in memory without replacing an index with unsaved message changes', async () => {
    const view = await renderPlaygroundState()
    const conversationId = view.result.current.activeConversationId ?? ''
    const durableIndex = loadConversationIndex()
    const messages = [userMessage('Do not lose unsaved history', 'pending')]
    const originalSetItem = Storage.prototype.setItem
    const setItem = vi
      .spyOn(Storage.prototype, 'setItem')
      .mockImplementation(function (this: Storage, key, value) {
        if (key.startsWith(`${STORAGE_KEYS.CONVERSATION_MESSAGES}:`)) {
          throw new DOMException('quota exceeded', 'QuotaExceededError')
        }
        originalSetItem.call(this, key, value)
      })

    act(() => {
      view.result.current.updateMessages(messages)
    })
    let pendingConversationId = ''
    act(() => {
      view.result.current.createProject('Pending project')
      pendingConversationId = view.result.current.createConversation()
    })

    expect(view.result.current.storageFailure).toBe('quota')
    expect(pendingConversationId).not.toBe(conversationId)
    expect(view.result.current.activeConversationId).toBe(pendingConversationId)
    expect(view.result.current.projects[0].name).toBe('Pending project')
    expect(loadConversationIndex()).toEqual(durableIndex)
    act(() => {
      view.result.current.switchConversation(conversationId)
    })
    expect(view.result.current.activeConversationId).toBe(conversationId)
    expect(view.result.current.messages).toEqual(messages)

    setItem.mockRestore()
    // Selecting the active chat is a no-op, not a retry of pending writes.
    act(() => {
      view.result.current.switchConversation(conversationId)
    })
    expect(view.result.current.storageFailure).toBe('quota')
    expect(loadConversationIndex()).toEqual(durableIndex)
    act(() => {
      view.result.current.switchConversation(pendingConversationId)
    })
    expect(view.result.current.storageFailure).toBeNull()
    expect(view.result.current.activeConversationId).toBe(pendingConversationId)
    act(() => {
      view.result.current.switchConversation(conversationId)
    })
    expect(view.result.current.messages).toEqual(messages)
    view.unmount()
    const reloaded = await renderPlaygroundState()
    expect(reloaded.result.current.activeConversationId).toBe(conversationId)
    expect(reloaded.result.current.messages).toEqual(messages)
    expect(reloaded.result.current.projects).toEqual([
      expect.objectContaining({ name: 'Pending project' }),
    ])
    reloaded.unmount()
  })

  test('keeps channel pins ephemeral and clears them atomically when changing groups', async () => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'admin', role: 100 })
    const view = await renderPlaygroundState()
    act(() => {
      view.result.current.updateConfig('channel_id', 12)
    })
    expect(view.result.current.config.channel_id).toBe(12)
    expect(localStorage.getItem(`${STORAGE_KEYS.CONFIG}:1`)).not.toContain(
      'channel_id'
    )
    act(() => {
      view.result.current.updateConfig('group', 'another-group')
    })
    expect(view.result.current.config.group).toBe('another-group')
    expect(view.result.current.config.channel_id).toBeUndefined()
    view.unmount()
  })

  test.each([
    {
      name: 'another administrator signs in',
      user: { id: 2, username: 'B', role: 100 },
    },
    {
      name: 'the role loses administrator status despite a custom grant',
      user: {
        id: 1,
        username: 'A',
        role: 1,
        permissions: { admin_permissions: { channel: { read: true } } },
      },
    },
    {
      name: 'channel permission is revoked',
      user: {
        id: 1,
        username: 'A',
        role: 10,
        permissions: { admin_permissions: { channel: { read: false } } },
      },
    },
    {
      name: 'the administrator role changes',
      user: { id: 1, username: 'A', role: 100 },
    },
  ])(
    'clears the pin before building a request when $name',
    async ({ user }) => {
      const administrator = {
        id: 1,
        username: 'A',
        role: 10,
        permissions: { admin_permissions: { channel: { read: true } } },
      }
      useAuthStore.getState().auth.setUser(administrator)
      const view = await renderPlaygroundState()
      act(() => view.result.current.updateConfig('channel_id', 12))
      expect(view.result.current.config.channel_id).toBe(12)

      act(() => useAuthStore.getState().auth.setUser(user))
      expect(view.result.current.config.channel_id).toBeUndefined()
      expect(
        buildChatCompletionPayload(
          [userMessage('hello', 'next-request')],
          view.result.current.config,
          view.result.current.parameterEnabled
        )
      ).not.toHaveProperty('channel_id')

      act(() => useAuthStore.getState().auth.setUser(administrator))
      expect(view.result.current.config.channel_id).toBeUndefined()
      view.unmount()
    }
  )

  test('ignores a restored or manually assigned pin for an ordinary user', async () => {
    localStorage.setItem(
      `${STORAGE_KEYS.CONFIG}:1`,
      JSON.stringify({
        version: 1,
        data: { group: 'default', channel_id: 12 },
      })
    )
    const view = await renderPlaygroundState()
    expect(view.result.current.config.channel_id).toBeUndefined()
    act(() => view.result.current.updateConfig('channel_id', 12))
    expect(view.result.current.config.channel_id).toBeUndefined()
    view.unmount()
  })

  test('shows legacy history and a warning when migration storage is full', async () => {
    const messages = [userMessage('keep legacy history', 'legacy')]
    localStorage.setItem(
      `${STORAGE_KEYS.MESSAGES}:1`,
      JSON.stringify({ version: 1, data: messages })
    )
    const setItem = vi
      .spyOn(Storage.prototype, 'setItem')
      .mockImplementation(() => {
        throw new DOMException('quota exceeded', 'QuotaExceededError')
      })

    const view = await renderPlaygroundState()

    expect(view.result.current.messages).toEqual(messages)
    expect(view.result.current.storageFailure).toBe('quota')
    expect(localStorage.getItem(`${STORAGE_KEYS.MESSAGES}:1`)).not.toBeNull()
    setItem.mockRestore()
    view.unmount()
    expect(localStorage.getItem(`${STORAGE_KEYS.MESSAGES}:1`)).toBeNull()

    const reloaded = await renderPlaygroundState()
    expect(reloaded.result.current.messages).toEqual(messages)
    reloaded.unmount()
  })

  test('preserves unsaved messages across chat switches and retries them after storage recovers', async () => {
    const view = await renderPlaygroundState()
    const firstId = view.result.current.activeConversationId ?? ''
    act(() => {
      view.result.current.updateMessages([userMessage('first', 'first')])
    })
    let secondId = ''
    act(() => {
      secondId = view.result.current.createConversation()
    })
    act(() => {
      view.result.current.updateMessages([userMessage('second', 'second')])
    })
    act(() => {
      view.result.current.switchConversation(firstId)
    })

    const originalSetItem = Storage.prototype.setItem
    const setItem = vi
      .spyOn(Storage.prototype, 'setItem')
      .mockImplementation(function (this: Storage, key, value) {
        if (key.startsWith(`${STORAGE_KEYS.CONVERSATION_MESSAGES}:`)) {
          throw new DOMException('quota exceeded', 'QuotaExceededError')
        }
        originalSetItem.call(this, key, value)
      })
    const firstUpdate = [userMessage('unsaved first', 'first-new')]
    const secondUpdate = [userMessage('unsaved second', 'second-new')]
    act(() => {
      view.result.current.updateMessages(firstUpdate)
    })
    act(() => {
      view.result.current.switchConversation(secondId)
    })
    act(() => {
      view.result.current.updateMessages(secondUpdate)
    })
    act(() => {
      view.result.current.switchConversation(firstId)
    })

    expect(view.result.current.storageFailure).toBe('quota')
    expect(view.result.current.messages).toEqual(firstUpdate)
    act(() => {
      view.result.current.switchConversation(secondId)
    })
    expect(view.result.current.messages).toEqual(secondUpdate)

    setItem.mockRestore()
    act(() => {
      view.result.current.switchConversation(firstId)
    })
    expect(view.result.current.storageFailure).toBeNull()
    view.unmount()

    const reloaded = await renderPlaygroundState()
    expect(reloaded.result.current.messages).toEqual(firstUpdate)
    act(() => {
      reloaded.result.current.switchConversation(secondId)
    })
    expect(reloaded.result.current.messages).toEqual(secondUpdate)
    reloaded.unmount()
  })

  test('keeps each chat history separate and restores it after a reload', async () => {
    const view = await renderPlaygroundState()
    const firstId = view.result.current.activeConversationId

    act(() => {
      view.result.current.updateMessages([
        userMessage('first chat message', 'first'),
      ])
    })

    let secondId = ''
    act(() => {
      secondId = view.result.current.createConversation()
    })
    act(() => {
      view.result.current.updateMessages([
        userMessage('second chat message', 'second'),
      ])
    })

    expect(secondId).not.toBe(firstId)
    expect(view.result.current.messages[0].key).toBe('second')

    act(() => {
      view.result.current.switchConversation(firstId ?? '')
    })
    expect(view.result.current.messages[0].key).toBe('first')

    view.unmount()

    const reloaded = await renderPlaygroundState()
    expect(reloaded.result.current.conversations).toHaveLength(2)
    expect(reloaded.result.current.activeConversationId).toBe(firstId)
    expect(reloaded.result.current.messages[0].key).toBe('first')

    act(() => {
      reloaded.result.current.switchConversation(secondId)
    })
    expect(reloaded.result.current.messages[0].key).toBe('second')
  })

  test('deleting the active chat opens the remaining one', async () => {
    const view = await renderPlaygroundState()
    const firstId = view.result.current.activeConversationId ?? ''

    act(() => {
      view.result.current.updateMessages([userMessage('keep me', 'keep')])
    })
    let secondId = ''
    act(() => {
      secondId = view.result.current.createConversation()
    })

    act(() => {
      view.result.current.deleteConversation(secondId)
    })

    expect(view.result.current.conversations).toHaveLength(1)
    expect(view.result.current.activeConversationId).toBe(firstId)
    expect(view.result.current.messages[0].key).toBe('keep')
  })

  test('archiving the only open chat starts a new empty chat', async () => {
    const view = await renderPlaygroundState()
    const archivedId = view.result.current.activeConversationId ?? ''

    act(() => {
      view.result.current.updateMessages([userMessage('archived chat', 'a')])
    })
    act(() => {
      view.result.current.archiveConversation(archivedId, true)
    })

    const conversations = view.result.current.conversations
    expect(conversations).toHaveLength(2)
    expect(
      conversations.find((conversation) => conversation.id === archivedId)
        ?.archived
    ).toBe(true)
    expect(
      conversations.find((conversation) => conversation.id === archivedId)
        ?.title
    ).toBe('archived chat')
    expect(view.result.current.activeConversationId).not.toBe(archivedId)
    expect(view.result.current.messages).toEqual([])
    view.unmount()

    const reloaded = await renderPlaygroundState()
    expect(
      reloaded.result.current.conversations.find(
        (conversation) => conversation.id === archivedId
      )?.title
    ).toBe('archived chat')
    reloaded.unmount()
  })
})
