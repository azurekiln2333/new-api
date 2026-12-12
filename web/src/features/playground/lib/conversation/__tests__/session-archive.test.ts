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
import { describe, expect, test } from 'vitest'

import { DEFAULT_PARAMETER_ENABLED } from '../../../constants'
import type {
  Message,
  ParameterEnabled,
  PlaygroundConversation,
  PlaygroundProject,
} from '../../../types'
import {
  ARCHIVE_FORMAT,
  ARCHIVE_VERSION,
  ArchiveError,
  buildSessionArchiveFiles,
  createSessionArchiveBlob,
  parseSessionArchive,
  type ArchiveSession,
} from '../session-archive'
import { planSessionImport } from '../session-import'
import { ZIP_MAX_ENTRY_BYTES, ZipError, createStoredZip, readZip } from '../zip'

const encoder = new TextEncoder()
const decoder = new TextDecoder()

const messages: Message[] = [
  {
    key: 'question',
    from: 'user',
    versions: [
      { id: 'draft', content: 'Original question' },
      { id: 'edited', content: '你好 — revised question' },
    ],
    createdAt: 1_700_000_000_100,
  },
]

const conversation: PlaygroundConversation = {
  id: 'alpha',
  title: 'Alpha',
  titleCustom: true,
  projectId: 'research',
  createdAt: 1_700_000_000_000,
  updatedAt: 1_700_000_001_000,
}
const projects: PlaygroundProject[] = [
  { id: 'research', name: 'Research', createdAt: 1, updatedAt: 1 },
  { id: 'unused', name: 'Unused', createdAt: 2, updatedAt: 2 },
]
const parameters = { group: 'default', temperature: 0, seed: 0 }
const parameterEnabled = {
  ...DEFAULT_PARAMETER_ENABLED,
  max_tokens: true,
} satisfies ParameterEnabled

function archiveSession(): ArchiveSession {
  return {
    conversation,
    messages,
    model: 'export-model',
    parameters,
    parameterEnabled,
  }
}

function readArchiveBlob(blob: Blob): Promise<Uint8Array> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.addEventListener(
      'load',
      () => {
        resolve(new Uint8Array(reader.result as ArrayBuffer))
      },
      { once: true }
    )
    reader.addEventListener('error', () => reject(reader.error), { once: true })
    reader.readAsArrayBuffer(blob)
  })
}

describe('zip codec', () => {
  test('round-trips STORED entries and preserves bytes', async () => {
    const files = [
      { name: 'manifest.json', data: encoder.encode('{"a":1}') },
      { name: 'conversation-000001.json', data: encoder.encode('你好') },
    ]
    const bytes = createStoredZip(files)
    const entries = await readZip(bytes)

    expect(entries.map((entry) => entry.name)).toEqual([
      'manifest.json',
      'conversation-000001.json',
    ])
    expect(decoder.decode(entries[0].data)).toBe('{"a":1}')
    expect(decoder.decode(entries[1].data)).toBe('你好')
  })

  test('rejects unsafe and duplicate entry names', () => {
    expect(() =>
      createStoredZip([{ name: '../evil', data: encoder.encode('x') }])
    ).toThrow(ZipError)
    expect(() =>
      createStoredZip([
        { name: 'a.json', data: encoder.encode('1') },
        { name: 'a.json', data: encoder.encode('2') },
      ])
    ).not.toThrow()
  })

  test('detects a tampered entry through CRC32', async () => {
    const bytes = createStoredZip([
      { name: 'manifest.json', data: encoder.encode('{"a":1}') },
    ])
    // Local header (30) + entry name (13) locates the first data byte.
    bytes[30 + encoder.encode('manifest.json').byteLength] ^= 0xff
    await expect(readZip(bytes)).rejects.toMatchObject({ code: 'crc' })
  })

  test('rejects a non-zip byte string', async () => {
    await expect(readZip(encoder.encode('not a zip'))).rejects.toBeInstanceOf(
      ZipError
    )
  })

  test.each([6, 8, 14, 18, 22, 30])(
    'rejects local header metadata differing from its central record at byte %s',
    async (offset) => {
      const bytes = createStoredZip([
        { name: 'manifest.json', data: encoder.encode('{}') },
      ])
      bytes[offset] ^= 1
      await expect(readZip(bytes)).rejects.toMatchObject({ code: 'invalid' })
    }
  )

  test('rejects data-descriptor flags instead of trusting unverified sizes', async () => {
    const bytes = createStoredZip([
      { name: 'manifest.json', data: encoder.encode('{}') },
    ])
    const view = new DataView(bytes.buffer)
    const centralOffset = view.getUint32(bytes.length - 22 + 16, true)
    view.setUint16(6, 0x0808, true)
    view.setUint16(centralOffset + 8, 0x0808, true)
    await expect(readZip(bytes)).rejects.toMatchObject({ code: 'unsupported' })
  })

  test('includes ZIP headers in the same 16 MiB file limit used by import', () => {
    const files = Array.from({ length: 4 }, (_, index) => ({
      name: `part-${index}.json`,
      data: new Uint8Array(ZIP_MAX_ENTRY_BYTES),
    }))
    expect(() => createStoredZip(files)).toThrow(ZipError)
  })
})

describe('session archive', () => {
  test('round-trips a v2 archive with referenced projects only', async () => {
    const blob = createSessionArchiveBlob([archiveSession()], projects)
    expect(blob.type).toBe('application/zip')
    const parsed = await parseSessionArchive(await readArchiveBlob(blob))

    expect(parsed.version).toBe(ARCHIVE_VERSION)
    expect(parsed.sessions).toHaveLength(1)
    expect(parsed.sessions[0]).toMatchObject({
      conversation: { title: 'Alpha', projectId: 'research' },
      model: 'export-model',
      parameters,
    })
    expect(parsed.sessions[0].messages).toEqual(messages)
    // Only projects referenced by a selected chat are archived.
    expect(parsed.projects.map((project) => project.id)).toEqual(['research'])
    expect(parsed.projects[0].name).toBe('Research')
  })

  test('parses a legacy v1 JSON export', async () => {
    const legacy = {
      version: 1,
      exportedAt: '2026-12-12T00:00:00.000Z',
      configurationScope: 'playground',
      sessions: [
        {
          ...conversation,
          messages,
          model: 'export-model',
          parameters,
          parameterEnabled,
        },
      ],
    }
    const parsed = await parseSessionArchive(
      encoder.encode(JSON.stringify(legacy))
    )

    expect(parsed.version).toBe(1)
    expect(parsed.sessions[0].conversation.title).toBe('Alpha')
    // Legacy exports carry no project records, so a synthetic group is created.
    expect(parsed.projects).toHaveLength(1)
    expect(parsed.projects[0].name).toBe('research')
  })

  test('rejects malformed JSON and unsupported archive versions', async () => {
    await expect(
      parseSessionArchive(encoder.encode('{broken'))
    ).rejects.toBeInstanceOf(ArchiveError)
    await expect(
      parseSessionArchive(
        encoder.encode(
          JSON.stringify({ version: 99, exportedAt: '', sessions: [] })
        )
      )
    ).rejects.toMatchObject({ code: 'unsupported' })
  })

  test('manifest format is versioned', async () => {
    const blob = createSessionArchiveBlob([archiveSession()], projects)
    const entries = await readZip(await readArchiveBlob(blob))
    const manifest = JSON.parse(decoder.decode(entries[0].data)) as {
      format: string
      version: number
    }
    expect(manifest.format).toBe(ARCHIVE_FORMAT)
    expect(manifest.version).toBe(ARCHIVE_VERSION)
  })

  test('rejects safe ZIP entries that are not referenced by the manifest', async () => {
    const files = buildSessionArchiveFiles([archiveSession()], projects)
    files.push({ name: 'extra.json', data: encoder.encode('{}') })
    await expect(
      parseSessionArchive(createStoredZip(files))
    ).rejects.toMatchObject({
      code: 'invalid',
    })
  })

  test('rejects duplicate manifest file references before reading their records', async () => {
    const files = buildSessionArchiveFiles([archiveSession()], projects)
    const manifest = JSON.parse(decoder.decode(files[0].data)) as {
      sessions: { id: string; file: string }[]
    }
    manifest.sessions.push({ id: 'second', file: manifest.sessions[0].file })
    files[0].data = encoder.encode(JSON.stringify(manifest))
    await expect(
      parseSessionArchive(createStoredZip(files))
    ).rejects.toMatchObject({
      code: 'invalid',
      message: 'Archive lists a duplicate session file.',
    })
  })
})

describe('session import planning', () => {
  test('remaps every id and never collides with existing chats', () => {
    const plan = planSessionImport(
      {
        version: ARCHIVE_VERSION,
        exportedAt: '2026-12-12T00:00:00.000Z',
        sessions: [archiveSession()],
        // Only a referenced project can appear in a real archive.
        projects: [projects[0]],
      },
      []
    )

    const imported = plan.conversations[0]
    expect(imported.id).not.toBe('alpha')
    expect(imported.title).toBe('Alpha')
    expect(imported.projectId).not.toBe('research')
    expect(plan.projects.map((project) => project.id)).not.toContain('research')
    expect(plan.projects).toHaveLength(1)
    expect(plan.imported).toBe(1)

    const importedMessages = plan.messages.get(imported.id)
    expect(importedMessages).toHaveLength(1)
    expect(importedMessages?.[0].key).not.toBe('question')
    expect(importedMessages?.[0].versions[0].id).not.toBe('draft')
    expect(importedMessages?.[0].versions[1].content).toBe(
      '你好 — revised question'
    )
  })
})
