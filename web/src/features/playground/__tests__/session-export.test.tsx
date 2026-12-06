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
import {
  act,
  cleanup,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { ConversationPanel } from '../components/conversations'
import { DEFAULT_PARAMETER_ENABLED, STORAGE_KEYS } from '../constants'
import { usePlaygroundState } from '../hooks/use-playground-state'
import {
  saveConfig,
  saveConversationIndex,
  saveConversationMessages,
  saveParameterEnabled,
} from '../lib/storage/storage'
import type {
  Message,
  ParameterEnabled,
  PlaygroundConversation,
  PlaygroundProject,
} from '../types'

type Download = { filename: string; blob: Blob }
type ExportedSession = PlaygroundConversation & {
  messages: Message[]
  model: string
  parameters: typeof parameters
  parameterEnabled: ParameterEnabled
}
type SessionExport = {
  version: number
  exportedAt: string
  configurationScope: string
  sessions: ExportedSession[]
}

const parameters = {
  group: 'default',
  temperature: 0,
  top_p: 0.8,
  max_tokens: 1024,
  frequency_penalty: 0,
  presence_penalty: 0,
  seed: 0,
  reasoning_effort: 'low' as const,
  stream: false,
  web_search: true,
}
const enabled = {
  ...DEFAULT_PARAMETER_ENABLED,
  max_tokens: true,
  seed: true,
}
const conversations: PlaygroundConversation[] = [
  {
    id: 'alpha',
    title: 'Alpha',
    titleCustom: true,
    projectId: 'research',
    createdAt: 1_700_000_000_000,
    updatedAt: 1_700_000_001_000,
  },
  {
    id: 'beta',
    title: 'Beta',
    titleCustom: true,
    createdAt: 1_700_000_002_000,
    updatedAt: 1_700_000_003_000,
  },
  {
    id: 'archived',
    title: 'Archived research',
    projectId: 'research',
    archived: true,
    createdAt: 1_700_000_004_000,
    updatedAt: 1_700_000_005_000,
  },
]
const projects: PlaygroundProject[] = [
  { id: 'research', name: 'Research', createdAt: 1, updatedAt: 1 },
  { id: 'empty', name: 'Empty', createdAt: 2, updatedAt: 2 },
]
const histories: Record<string, Message[]> = {
  alpha: [
    {
      key: 'question',
      from: 'user',
      versions: [
        { id: 'draft', content: 'Original question' },
        { id: 'edited', content: '你好 — revised question' },
      ],
      createdAt: 1_700_000_000_100,
    },
  ],
  beta: [
    {
      key: 'answer',
      from: 'assistant',
      versions: [{ id: 'answer-v1', content: 'Saved answer' }],
      reasoning: { content: 'Saved reasoning', duration: 1 },
      status: 'complete',
      createdAt: 1_700_000_002_100,
      completedAt: 1_700_000_002_200,
    },
  ],
  archived: [
    {
      key: 'long-saved-message',
      from: 'user',
      // The display loader truncates at 40,000 characters; export preserves
      // the complete saved history of inactive chats.
      versions: [{ id: 'long-v1', content: 'x'.repeat(40_001) }],
      createdAt: 1_700_000_004_100,
    },
  ],
}
let downloads: Download[] = []

function StatefulPanel() {
  const state = usePlaygroundState()
  if (state.isLoadingMessages) return null
  return (
    <ConversationPanel
      activeConversationId={state.activeConversationId}
      conversations={state.conversations}
      projects={state.projects}
      onArchive={state.archiveConversation}
      onCreate={state.createConversation}
      onCreateProject={state.createProject}
      onDelete={state.deleteConversation}
      onDeleteProject={state.deleteProject}
      onExport={state.exportConversations}
      onMoveToProject={state.moveConversationToProject}
      onRename={state.renameConversation}
      onRenameProject={state.renameProject}
      onSelect={state.switchConversation}
    />
  )
}

function readDownload(download: Download): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.addEventListener('load', () => resolve(String(reader.result)), {
      once: true,
    })
    reader.addEventListener('error', () => reject(reader.error), { once: true })
    reader.readAsText(download.blob)
  })
}

beforeEach(() => {
  localStorage.clear()
  useAuthStore.getState().auth.reset()
  useAuthStore.getState().auth.setUser({ id: 1, username: 'A', role: 1 })
  saveConfig({ model: 'export-model', ...parameters })
  saveParameterEnabled(enabled)
  expect(
    saveConversationIndex({ conversations, projects, activeId: 'alpha' })
  ).toBe('ok')
  for (const [id, messages] of Object.entries(histories)) {
    expect(saveConversationMessages(id, messages)).toBe('ok')
  }

  downloads = []
  let currentBlob: Blob
  vi.stubGlobal(
    'URL',
    Object.assign(class extends URL {}, {
      createObjectURL: vi.fn((blob: Blob) => {
        currentBlob = blob
        return 'blob:playground-export'
      }),
      revokeObjectURL: vi.fn(),
    })
  )
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
    this: HTMLAnchorElement
  ) {
    downloads.push({ filename: this.download, blob: currentBlob })
  })
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  localStorage.clear()
  useAuthStore.getState().auth.reset()
})

test('keyboard selection leaves the active chat unchanged', async () => {
  const user = userEvent.setup()
  render(<StatefulPanel />)
  const exportButton = await screen.findByRole('button', {
    name: 'Export selected chats',
  })
  expect(exportButton).toBeDisabled()
  await user.click(exportButton)
  expect(downloads).toHaveLength(0)

  const checkbox = screen.getByRole('checkbox', { name: 'Select chat: Alpha' })
  checkbox.focus()
  await user.keyboard(' ')
  expect(checkbox).toBeChecked()
  expect(exportButton).toBeEnabled()
  expect(screen.getByRole('button', { name: /^Alpha/ })).toHaveAttribute(
    'aria-current',
    'true'
  )
  await user.keyboard(' ')
  expect(checkbox).not.toBeChecked()
  expect(exportButton).toBeDisabled()
})

test('selected chats export one JSON and preserve navigation', async () => {
  const user = userEvent.setup()
  render(<StatefulPanel />)
  await user.click(
    await screen.findByRole('checkbox', {
      name: 'Select chat: Alpha',
    })
  )
  await user.click(screen.getByRole('checkbox', { name: 'Select chat: Beta' }))
  await user.click(
    screen.getByRole('button', {
      name: 'Export selected chats',
    })
  )

  expect(downloads).toHaveLength(1)
  expect(downloads[0].filename).toMatch(
    /^playground-sessions-\d{8}-\d{6}\.json$/
  )
  expect(downloads[0].blob.type).toBe('application/json;charset=utf-8')
  const payload = JSON.parse(await readDownload(downloads[0])) as SessionExport
  expect(payload).toEqual({
    version: 1,
    exportedAt: expect.any(String),
    configurationScope: 'playground',
    sessions: [
      {
        ...conversations[0],
        messages: histories.alpha,
        model: 'export-model',
        parameters,
        parameterEnabled: enabled,
      },
      {
        ...conversations[1],
        messages: histories.beta,
        model: 'export-model',
        parameters,
        parameterEnabled: enabled,
      },
    ],
  })
  expect(new Date(payload.exportedAt).toISOString()).toBe(payload.exportedAt)
  expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:playground-export')
  expect(screen.getByRole('button', { name: /^Alpha/ })).toHaveAttribute(
    'aria-current',
    'true'
  )
  expect(
    screen.getByRole('checkbox', {
      name: 'Select chat: Alpha',
    })
  ).toBeChecked()
  await user.click(screen.getByRole('button', { name: 'Clear selection' }))
  expect(
    screen.getByRole('button', {
      name: 'Export selected chats',
    })
  ).toBeDisabled()
  await user.click(screen.getByRole('button', { name: /^Beta/ }))
  expect(screen.getByRole('button', { name: /^Beta/ })).toHaveAttribute(
    'aria-current',
    'true'
  )
})

test.each([false, true])(
  'collapsed project export includes every saved session (archived-only: %s)',
  async (archivedOnly) => {
    const user = userEvent.setup()
    if (archivedOnly) {
      saveConversationIndex({
        conversations: conversations.map((item) => ({
          ...item,
          archived: item.projectId === 'research',
        })),
        projects,
        activeId: 'beta',
      })
    }
    render(<StatefulPanel />)
    await user.click(
      await screen.findByRole('checkbox', {
        name: 'Select chat: Beta',
      })
    )
    const header = screen.getByRole('button', { name: /^Research/ })
    await user.click(header)
    expect(header).toHaveAttribute('aria-expanded', 'false')
    const group = header.closest('[data-slot=collapsible]') as HTMLElement
    await user.click(
      within(group).getByRole('button', {
        name: 'More options',
      })
    )
    await user.click(
      await screen.findByRole('menuitem', {
        name: 'Export project',
      })
    )

    expect(downloads).toHaveLength(1)
    const text = await readDownload(downloads[0])
    const payload = JSON.parse(text) as SessionExport
    expect(payload.sessions.map((item) => item.id)).toEqual([
      'alpha',
      'archived',
    ])
    expect(payload.sessions[0].messages).toEqual(histories.alpha)
    expect(payload.sessions[1].messages).toEqual(histories.archived)
    expect(payload.sessions[1]).toMatchObject({
      ...conversations[2],
      model: 'export-model',
      parameters,
      parameterEnabled: enabled,
    })
    expect(header).toHaveAttribute('aria-expanded', 'false')
    expect(
      screen.getByRole('checkbox', {
        name: 'Select chat: Beta',
      })
    ).toBeChecked()
  }
)

test('empty project export is disabled and creates no download', async () => {
  const user = userEvent.setup()
  render(<StatefulPanel />)
  const header = await screen.findByRole('button', { name: /^Empty/ })
  const group = header.closest('[data-slot=collapsible]') as HTMLElement
  await user.click(within(group).getByRole('button', { name: 'More options' }))
  const exportItem = await screen.findByRole('menuitem', {
    name: 'Export project',
  })
  expect(exportItem).toHaveAttribute('aria-disabled', 'true')
  await user.click(exportItem)
  expect(downloads).toHaveLength(0)
  expect(URL.createObjectURL).not.toHaveBeenCalled()
})

test('export includes unsaved active and inactive messages', async () => {
  const view = renderHook(() => usePlaygroundState())
  await waitFor(() => expect(view.result.current.isLoadingMessages).toBe(false))
  const originalSetItem = Storage.prototype.setItem
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (
    this: Storage,
    key: string,
    value: string
  ) {
    if (key.startsWith(`${STORAGE_KEYS.CONVERSATION_MESSAGES}:`)) {
      throw new DOMException('quota exceeded', 'QuotaExceededError')
    }
    originalSetItem.call(this, key, value)
  })
  const pendingAlpha: Message[] = [
    {
      key: 'unsaved-alpha',
      from: 'user',
      versions: [{ id: 'pending-a', content: 'Unsaved inactive message' }],
    },
  ]
  const pendingBeta: Message[] = [
    {
      key: 'unsaved-beta',
      from: 'user',
      versions: [{ id: 'pending-b', content: 'Unsaved active message' }],
    },
  ]
  act(() => view.result.current.updateMessages(pendingAlpha))
  act(() => view.result.current.switchConversation('beta'))
  act(() => view.result.current.updateMessages(pendingBeta))
  act(() => view.result.current.exportConversations(['alpha', 'beta']))

  expect(downloads).toHaveLength(1)
  const payload = JSON.parse(await readDownload(downloads[0])) as SessionExport
  expect(payload.sessions[0].messages).toEqual(pendingAlpha)
  expect(payload.sessions[1].messages).toEqual(pendingBeta)
  expect(view.result.current.activeConversationId).toBe('beta')
  expect(view.result.current.messages).toEqual(pendingBeta)
  view.unmount()
})

test('unreadable history aborts export and allows retry', async () => {
  const user = userEvent.setup()
  const errorToast = vi.spyOn(toast, 'error').mockImplementation(() => 'error')
  localStorage.setItem(
    `${STORAGE_KEYS.CONVERSATION_MESSAGES}:beta:1`,
    '{broken'
  )
  render(<StatefulPanel />)
  await user.click(
    await screen.findByRole('checkbox', {
      name: 'Select chat: Alpha',
    })
  )
  await user.click(screen.getByRole('checkbox', { name: 'Select chat: Beta' }))
  await user.click(
    screen.getByRole('button', {
      name: 'Export selected chats',
    })
  )

  expect(downloads).toHaveLength(0)
  expect(errorToast).toHaveBeenCalledWith('Operation failed')
  saveConversationMessages('beta', histories.beta)
  await user.click(
    screen.getByRole('button', {
      name: 'Export selected chats',
    })
  )
  expect(downloads).toHaveLength(1)
})
