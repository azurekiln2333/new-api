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
import { createSessionArchiveBlob } from '../lib/conversation/session-archive'
import { readZip } from '../lib/conversation/zip'
import {
  loadConversationMessages,
  loadConversationMessagesForExport,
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
  projects: PlaygroundProject[]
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

function readDownload(download: Download): Promise<Uint8Array> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.addEventListener('load', () => {
      resolve(new Uint8Array(reader.result as ArrayBuffer))
    })
    reader.addEventListener('error', () => reject(reader.error), { once: true })
    reader.readAsArrayBuffer(download.blob)
  })
}

async function createImportFile(blob: Blob, filename: string): Promise<File> {
  const bytes = await readDownload({ filename, blob })
  const file = new File([bytes as BlobPart], filename, { type: blob.type })
  Object.defineProperty(file, 'arrayBuffer', {
    value: async () => (await readDownload({ filename, blob: file })).buffer,
  })
  return file
}

async function readSessionExport(download: Download): Promise<SessionExport> {
  const entries = await readZip(await readDownload(download))
  const byName = new Map(entries.map((entry) => [entry.name, entry.data]))
  const manifestEntry = byName.get('manifest.json')
  if (!manifestEntry) throw new Error('archive is missing its manifest')
  const decoder = new TextDecoder()
  const manifest = JSON.parse(decoder.decode(manifestEntry)) as {
    version: number
    exportedAt: string
    configurationScope: string
    projects: PlaygroundProject[]
    sessions: { id: string; file: string }[]
  }
  return {
    version: manifest.version,
    exportedAt: manifest.exportedAt,
    configurationScope: manifest.configurationScope,
    projects: manifest.projects,
    sessions: manifest.sessions.map((item) => {
      const data = byName.get(item.file)
      if (!data) throw new Error(`archive is missing ${item.file}`)
      return JSON.parse(decoder.decode(data)) as ExportedSession
    }),
  }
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

test('selected chats export one ZIP and preserve navigation', async () => {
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
    /^playground-sessions-\d{8}-\d{6}\.zip$/
  )
  expect(downloads[0].blob.type).toBe('application/zip')
  const payload = await readSessionExport(downloads[0])
  expect(payload.version).toBe(2)
  expect(payload.configurationScope).toBe('playground')
  expect(new Date(payload.exportedAt).toISOString()).toBe(payload.exportedAt)
  // Only projects referenced by a selected chat are archived.
  expect(payload.projects).toEqual([projects[0]])
  expect(payload.sessions).toEqual([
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
  ])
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
    const payload = await readSessionExport(downloads[0])
    expect(payload.sessions.map((item) => item.id)).toEqual([
      'alpha',
      'archived',
    ])
    expect(payload.projects).toEqual([projects[0]])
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
  const payload = await readSessionExport(downloads[0])
  expect(payload.sessions[0].messages).toEqual(pendingAlpha)
  expect(payload.sessions[1].messages).toEqual(pendingBeta)
  expect(view.result.current.activeConversationId).toBe('beta')
  expect(view.result.current.messages).toEqual(pendingBeta)
  view.unmount()
})

test('export deduplicates requested IDs, ignores missing IDs and preserves each chat snapshot', async () => {
  const snapshot = {
    scope: 'playground' as const,
    exportedAt: '2026-12-12T00:00:00.000Z',
    model: 'archived-model',
    parameters: { temperature: 0, seed: null, stream: false },
    parameterEnabled: { temperature: false },
  }
  saveConversationIndex({
    conversations: conversations.map((item) =>
      item.id === 'alpha' ? { ...item, configurationSnapshot: snapshot } : item
    ),
    projects,
    activeId: 'beta',
  })
  const view = renderHook(() => usePlaygroundState())
  await waitFor(() => expect(view.result.current.isLoadingMessages).toBe(false))
  act(() =>
    view.result.current.exportConversations(['missing', 'alpha', 'alpha'])
  )

  expect(downloads).toHaveLength(1)
  const payload = await readSessionExport(downloads[0])
  expect(payload.projects).toEqual([projects[0]])
  expect(payload.sessions).toHaveLength(1)
  expect(payload.sessions[0]).toEqual({
    ...conversations[0],
    configurationSnapshot: snapshot,
    messages: histories.alpha,
    model: snapshot.model,
    parameters: snapshot.parameters,
    parameterEnabled: snapshot.parameterEnabled,
  })
  expect(view.result.current.activeConversationId).toBe('beta')
  expect(view.result.current.config.model).toBe('export-model')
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

test('imports a ZIP export as fresh chats without touching existing ones', async () => {
  const view = renderHook(() => usePlaygroundState())
  await waitFor(() => expect(view.result.current.isLoadingMessages).toBe(false))
  const activeBefore = view.result.current.activeConversationId

  const importedConversation: PlaygroundConversation = {
    id: 'imported',
    title: 'Imported chat',
    projectId: 'imported-project',
    createdAt: 1_700_000_100_000,
    updatedAt: 1_700_000_100_000,
  }
  const importedMessages: Message[] = [
    {
      key: 'imported-message',
      from: 'user',
      versions: [{ id: 'v1', content: 'Imported question' }],
      createdAt: 1_700_000_100_100,
    },
  ]
  const blob = createSessionArchiveBlob(
    [
      {
        conversation: importedConversation,
        messages: importedMessages,
        model: 'export-model',
        parameters,
        parameterEnabled: enabled,
      },
    ],
    [
      {
        id: 'imported-project',
        name: 'Imported project',
        createdAt: 1,
        updatedAt: 1,
      },
    ]
  )
  const file = await createImportFile(blob, 'export.zip')

  let outcome: unknown
  await act(async () => {
    outcome = await view.result.current.importConversations(file)
  })

  expect(outcome).toEqual({ status: 'ok', imported: 1, projectsCreated: 1 })
  const imported = view.result.current.conversations.find(
    (item) => item.title === 'Imported chat'
  )
  expect(imported).toBeDefined()
  // The imported id is remapped so it can never collide with existing data.
  expect(imported?.id).not.toBe('imported')
  expect(view.result.current.activeConversationId).toBe(activeBefore)
  const saved = loadConversationMessages(imported?.id ?? '')
  expect(saved?.[0].key).not.toBe('imported-message')
  expect(saved?.[0].versions[0].content).toBe('Imported question')
  view.unmount()
})

test.each(['account-switch', 'account-switch-back', 'unmount'] as const)(
  'cancels a pending file read on %s without writing imported data',
  async (change) => {
    const view = renderHook(() => usePlaygroundState())
    await waitFor(() =>
      expect(view.result.current.isLoadingMessages).toBe(false)
    )
    const before = Object.fromEntries(Object.entries(localStorage))
    let finishRead!: (bytes: ArrayBuffer) => void
    const file = new File(['pending'], 'pending.json')
    Object.defineProperty(file, 'arrayBuffer', {
      value: () =>
        new Promise<ArrayBuffer>((resolve) => {
          finishRead = resolve
        }),
    })
    const outcome = view.result.current.importConversations(file)
    if (change === 'unmount') {
      view.unmount()
    } else {
      act(() =>
        useAuthStore.getState().auth.setUser({ id: 2, username: 'B', role: 1 })
      )
      if (change === 'account-switch-back') {
        act(() =>
          useAuthStore
            .getState()
            .auth.setUser({ id: 1, username: 'A', role: 1 })
        )
      }
    }
    let result: unknown
    await act(async () => {
      finishRead(new TextEncoder().encode('{}').buffer)
      result = await outcome
    })
    expect(result).toEqual({ status: 'cancelled' })
    expect(Object.fromEntries(Object.entries(localStorage))).toEqual(before)
  }
)

test('imported long multi-version history and settings survive selection, reload and export', async () => {
  const importedMessages: Message[] = [
    {
      key: 'complete-history',
      from: 'assistant',
      status: 'complete',
      versions: Array.from({ length: 51 }, (_, index) => ({
        id: `version-${index}`,
        content: index === 0 ? 'x'.repeat(40_001) : 'y'.repeat(2_000),
      })),
      sources: Array.from({ length: 51 }, (_, index) => ({
        href: `https://example.com/${index}`,
        title: `Source ${index}`,
      })),
    },
  ]
  const sourceConfig = { temperature: 0, seed: null, stream: false }
  const blob = createSessionArchiveBlob(
    [
      {
        conversation: {
          ...conversations[0],
          id: 'long-import',
          title: 'Long import',
        },
        messages: importedMessages,
        model: 'original-import-model',
        parameters: sourceConfig,
        parameterEnabled: { temperature: false },
      },
    ],
    projects
  )
  const file = await createImportFile(blob, 'long.zip')
  const view = renderHook(() => usePlaygroundState())
  await waitFor(() => expect(view.result.current.isLoadingMessages).toBe(false))
  await act(async () => {
    expect(await view.result.current.importConversations(file)).toMatchObject({
      status: 'ok',
    })
  })
  const importedConversation = view.result.current.conversations.find(
    (item) => item.title === 'Long import'
  )
  if (!importedConversation) throw new Error('Long import was not created')
  const importedId = importedConversation.id
  act(() => view.result.current.switchConversation(importedId))
  expect(
    view.result.current.messages[0].versions.map((version) => version.content)
  ).toEqual(importedMessages[0].versions.map((version) => version.content))
  expect(view.result.current.messages[0].sources).toEqual(
    importedMessages[0].sources
  )
  expect(view.result.current.config.model).toBe('export-model')
  view.unmount()
  const reloaded = renderHook(() => usePlaygroundState())
  await waitFor(() =>
    expect(reloaded.result.current.isLoadingMessages).toBe(false)
  )
  expect(reloaded.result.current.messages[0].versions).toHaveLength(51)
  expect(reloaded.result.current.messages[0].versions[0].content).toHaveLength(
    40_001
  )
  act(() => reloaded.result.current.exportConversations([importedId]))
  const exported = await readSessionExport(downloads[0])
  expect(exported.sessions[0].model).toBe('original-import-model')
  expect(exported.sessions[0].parameters).toEqual(sourceConfig)
  expect(exported.sessions[0].parameterEnabled).toEqual({ temperature: false })
  expect(
    loadConversationMessagesForExport(importedId)[0].versions
  ).toHaveLength(51)
})

test('stabilizes a streamed imported chat on reload without trimming its history', async () => {
  const importedMessages: Message[] = [
    {
      key: 'imported-history',
      from: 'user',
      versions: Array.from({ length: 51 }, (_, index) => ({
        id: 'version-' + index,
        content: index === 0 ? 'x'.repeat(40_001) : 'version ' + index,
      })),
      sources: Array.from({ length: 51 }, (_, index) => ({
        href: 'https://example.com/' + index,
        title: 'Source ' + index,
      })),
    },
  ]
  const blob = createSessionArchiveBlob(
    [
      {
        conversation: {
          ...conversations[0],
          id: 'streamed-import',
          title: 'Streamed import',
        },
        messages: importedMessages,
        model: 'export-model',
        parameters,
        parameterEnabled: enabled,
      },
    ],
    projects
  )
  const file = await createImportFile(blob, 'streamed-import.zip')
  const view = renderHook(() => usePlaygroundState())
  await waitFor(() => expect(view.result.current.isLoadingMessages).toBe(false))
  await act(async () => {
    expect(await view.result.current.importConversations(file)).toMatchObject({
      status: 'ok',
    })
  })
  const importedConversation = view.result.current.conversations.find(
    (item) => item.title === 'Streamed import'
  )
  if (!importedConversation) throw new Error('Streamed import was not created')
  const importedId = importedConversation.id
  act(() => view.result.current.switchConversation(importedId))
  const pendingMessages: Message[] = [
    ...importedMessages,
    {
      key: 'pending-reply',
      from: 'assistant',
      versions: [
        { id: 'pending-version', content: 'A persisted partial reply' },
        { id: 'previous-version', content: 'A retained previous reply' },
      ],
      status: 'streaming',
      isContentComplete: false,
    },
  ]
  act(() => view.result.current.updateMessages(pendingMessages))
  await waitFor(() => {
    const saved = localStorage.getItem(
      STORAGE_KEYS.CONVERSATION_MESSAGES + ':' + importedId + ':1'
    )
    expect(saved).toContain('streaming')
  })
  view.unmount()

  const reloaded = renderHook(() => usePlaygroundState())
  await waitFor(() =>
    expect(reloaded.result.current.isLoadingMessages).toBe(false)
  )
  act(() => reloaded.result.current.switchConversation(importedId))
  expect(reloaded.result.current.messages.at(-1)).toMatchObject({
    key: 'pending-reply',
    status: 'complete',
    versions: [
      { content: 'A persisted partial reply' },
      { content: 'A retained previous reply' },
    ],
  })
  expect(reloaded.result.current.messages[0].versions).toHaveLength(51)
  expect(reloaded.result.current.messages[0].versions[0].content).toHaveLength(
    40_001
  )
  expect(reloaded.result.current.messages[0].sources).toHaveLength(51)
  expect(loadConversationMessagesForExport(importedId).at(-1)?.status).toBe(
    'complete'
  )
  reloaded.unmount()
})

test('rejects over-limit message counts before writing any imported chat', async () => {
  const blob = createSessionArchiveBlob(
    [
      {
        conversation: { ...conversations[0], id: 'too-many' },
        messages: Array.from({ length: 101 }, (_, index) => ({
          key: `message-${index}`,
          from: 'user' as const,
          versions: [{ id: `v-${index}`, content: 'Preserve every message' }],
        })),
        model: 'export-model',
        parameters,
        parameterEnabled: enabled,
      },
    ],
    projects
  )
  const file = await createImportFile(blob, 'too-many.zip')
  const view = renderHook(() => usePlaygroundState())
  await waitFor(() => expect(view.result.current.isLoadingMessages).toBe(false))
  const before = Object.fromEntries(Object.entries(localStorage))
  await act(async () => {
    expect(await view.result.current.importConversations(file)).toEqual({
      status: 'error',
      code: 'too-large',
    })
  })
  expect(Object.fromEntries(Object.entries(localStorage))).toEqual(before)
})

test('failed final index write removes only new histories and preserves existing chats', async () => {
  const blob = createSessionArchiveBlob(
    [
      {
        conversation: {
          ...conversations[0],
          id: 'rollback-source',
          title: 'Rollback import',
        },
        messages: histories.alpha,
        model: 'import-model',
        parameters,
        parameterEnabled: enabled,
      },
    ],
    projects
  )
  const file = await createImportFile(blob, 'rollback.zip')
  const view = renderHook(() => usePlaygroundState())
  await waitFor(() => expect(view.result.current.isLoadingMessages).toBe(false))
  const before = Object.fromEntries(Object.entries(localStorage))
  const originalSetItem = Storage.prototype.setItem
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (
    this: Storage,
    key: string,
    value: string
  ) {
    if (key === STORAGE_KEYS.CONVERSATIONS + ':1') {
      throw new DOMException('quota exceeded', 'QuotaExceededError')
    }
    originalSetItem.call(this, key, value)
  })
  await act(async () => {
    expect(await view.result.current.importConversations(file)).toEqual({
      status: 'error',
      code: 'storage',
    })
  })
  expect(Object.fromEntries(Object.entries(localStorage))).toEqual(before)
  expect(
    view.result.current.conversations.some(
      (item) => item.title === 'Rollback import'
    )
  ).toBe(false)
})
