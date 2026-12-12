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
import { z } from 'zod'

import type {
  Message,
  ParameterEnabled,
  PlaygroundConfig,
  PlaygroundConversation,
  PlaygroundProject,
} from '../../types'
import {
  MAX_CONVERSATION_TITLE_CHARS,
  MAX_PROJECT_NAME_CHARS,
  conversationSchema,
  messagesSchema,
  parameterEnabledSchema,
  playgroundConfigSchema,
  projectSchema,
} from '../storage/storage-schema'
import {
  ZIP_MAX_ENTRIES,
  ZIP_MAX_FILE_BYTES,
  ZipError,
  createStoredZip,
  isZipBytes,
  readZip,
  type ZipInputFile,
} from './zip'

export const ARCHIVE_FORMAT = 'new-api-playground'
export const ARCHIVE_VERSION = 2
export const LEGACY_ARCHIVE_VERSION = 1

export const MAX_ARCHIVE_SESSIONS = 100
export const MAX_ARCHIVE_PROJECTS = 100
export const MAX_ARCHIVE_MANIFEST_BYTES = 256 * 1024

const conversationFileNamePattern = /^conversation-\d{6}\.json$/

export type ArchiveErrorCode =
  | 'unsupported'
  | 'invalid'
  | 'too-large'
  | 'unsupported-compression'

export class ArchiveError extends Error {
  readonly code: ArchiveErrorCode

  constructor(code: ArchiveErrorCode, message: string) {
    super(message)
    this.name = 'ArchiveError'
    this.code = code
  }
}

export interface ArchiveSession {
  conversation: PlaygroundConversation
  messages: Message[]
  model: string
  parameters: Partial<Omit<PlaygroundConfig, 'channel_id'>>
  parameterEnabled: Partial<ParameterEnabled>
}

export interface ParsedArchive {
  version: number
  exportedAt: string
  sessions: ArchiveSession[]
  projects: PlaygroundProject[]
}

const manifestSessionSchema = z.object({
  id: z.string().min(1).max(128),
  file: z.string(),
})

const manifestSchema = z.object({
  format: z.literal(ARCHIVE_FORMAT),
  version: z.number().int().nonnegative(),
  exportedAt: z.string(),
  configurationScope: z.literal('playground').optional(),
  projects: z.array(projectSchema).max(MAX_ARCHIVE_PROJECTS).optional(),
  sessions: z.array(manifestSessionSchema).min(1).max(MAX_ARCHIVE_SESSIONS),
})

const sessionRecordSchema = z.object({
  ...conversationSchema.shape,
  messages: messagesSchema,
  model: z.string(),
  parameters: playgroundConfigSchema,
  parameterEnabled: parameterEnabledSchema,
})

const legacyArchiveSchema = z.object({
  version: z.literal(LEGACY_ARCHIVE_VERSION),
  exportedAt: z.string(),
  configurationScope: z.literal('playground'),
  sessions: z.array(sessionRecordSchema).min(1).max(MAX_ARCHIVE_SESSIONS),
})

const finiteTimestamp = (value: number): number => {
  if (!Number.isFinite(value) || value < 0 || value > 8.64e15) {
    throw new ArchiveError('invalid', 'Archive contains an invalid timestamp.')
  }
  return value
}

function formatConversationFile(index: number): string {
  return `conversation-${String(index + 1).padStart(6, '0')}.json`
}

function buildSessionPayload(session: ArchiveSession): string {
  return JSON.stringify(
    {
      ...session.conversation,
      messages: session.messages,
      model: session.model,
      parameters: session.parameters,
      parameterEnabled: session.parameterEnabled,
    },
    null,
    2
  )
}

/**
 * Build the ZIP file list for an export. The caller resolves messages first so
 * an unreadable chat aborts the whole export instead of emitting a partial
 * archive.
 */
export function buildSessionArchiveFiles(
  sessions: ArchiveSession[],
  projects: PlaygroundProject[]
): ZipInputFile[] {
  if (sessions.length === 0) {
    throw new ArchiveError('invalid', 'Nothing to export.')
  }
  if (sessions.length > MAX_ARCHIVE_SESSIONS) {
    throw new ArchiveError('too-large', 'Too many chats selected to export.')
  }

  const encoder = new TextEncoder()
  const referencedProjectIds = new Set(
    sessions
      .map((session) => session.conversation.projectId)
      .filter((id): id is string => Boolean(id))
  )
  const referencedProjects = projects.filter((project) =>
    referencedProjectIds.has(project.id)
  )
  if (referencedProjects.length > MAX_ARCHIVE_PROJECTS) {
    throw new ArchiveError('too-large', 'Too many projects to export.')
  }

  const manifest = {
    format: ARCHIVE_FORMAT,
    version: ARCHIVE_VERSION,
    exportedAt: new Date().toISOString(),
    configurationScope: 'playground',
    attachmentPolicy: 'descriptors-only',
    projects: referencedProjects.map((project) => ({
      id: project.id,
      name: project.name,
      createdAt: project.createdAt,
      updatedAt: project.updatedAt,
    })),
    sessions: sessions.map((session, index) => ({
      id: session.conversation.id,
      file: formatConversationFile(index),
    })),
  }

  const manifestBytes = encoder.encode(JSON.stringify(manifest, null, 2))
  if (manifestBytes.byteLength > MAX_ARCHIVE_MANIFEST_BYTES) {
    throw new ArchiveError('too-large', 'Archive manifest is too large.')
  }

  const files: ZipInputFile[] = [{ name: 'manifest.json', data: manifestBytes }]
  sessions.forEach((session, index) => {
    files.push({
      name: formatConversationFile(index),
      data: encoder.encode(buildSessionPayload(session)),
    })
  })
  if (files.length > ZIP_MAX_ENTRIES) {
    throw new ArchiveError('too-large', 'Archive has too many files.')
  }
  return files
}

export function createSessionArchiveBlob(
  sessions: ArchiveSession[],
  projects: PlaygroundProject[]
): Blob {
  const files = buildSessionArchiveFiles(sessions, projects)
  const bytes = createStoredZip(files)
  return new Blob([bytes as BlobPart], { type: 'application/zip' })
}

function decodeUtf8(data: Uint8Array): string {
  try {
    return new TextDecoder('utf-8', { fatal: true }).decode(data)
  } catch {
    throw new ArchiveError('invalid', 'Archive entry is not valid UTF-8.')
  }
}

function parseJson(text: string): unknown {
  try {
    return JSON.parse(text) as unknown
  } catch {
    throw new ArchiveError('invalid', 'Archive JSON is malformed.')
  }
}

function isValidSourceHref(href: string): boolean {
  try {
    const url = new URL(href)
    return (
      (url.protocol === 'http:' || url.protocol === 'https:') &&
      url.username === '' &&
      url.password === ''
    )
  } catch {
    return false
  }
}

/**
 * Bound and neutralize an imported message without rewriting its history: keep
 * every version and supplied timestamp, drop unsafe citation links, and turn a
 * captured pending snapshot into an inert complete record.
 */
function sanitizeArchiveMessage(message: Message): Message {
  const next: Message = {
    ...message,
    versions: message.versions,
  }
  if (next.sources) {
    next.sources = next.sources.filter((source) =>
      isValidSourceHref(source.href)
    )
  }
  if (next.status === 'loading' || next.status === 'streaming') {
    next.status = 'complete'
    next.isReasoningStreaming = false
    next.isContentComplete = true
    next.isReasoningComplete = true
  }
  return next
}

function toArchiveSession(
  record: z.infer<typeof sessionRecordSchema>
): ArchiveSession {
  finiteTimestamp(record.createdAt)
  finiteTimestamp(record.updatedAt)
  return {
    conversation: {
      id: record.id,
      title: record.title.slice(0, MAX_CONVERSATION_TITLE_CHARS),
      createdAt: record.createdAt,
      updatedAt: record.updatedAt,
      ...(record.archived === undefined ? {} : { archived: record.archived }),
      ...(record.titleCustom === undefined
        ? {}
        : { titleCustom: record.titleCustom }),
      ...(record.projectId === undefined
        ? {}
        : { projectId: record.projectId }),
      ...(record.configurationSnapshot === undefined
        ? {}
        : { configurationSnapshot: record.configurationSnapshot }),
    },
    messages: (record.messages as Message[]).map(sanitizeArchiveMessage),
    model: record.model,
    parameters: record.parameters,
    parameterEnabled: record.parameterEnabled as ParameterEnabled,
  }
}

function parseLegacyJson(text: string): ParsedArchive {
  const value = parseJson(text)
  const parsed = legacyArchiveSchema.safeParse(value)
  if (!parsed.success) {
    // A future archive version must fail loudly instead of downgrading.
    const version = (value as { version?: unknown } | null)?.version
    if (typeof version === 'number' && version > LEGACY_ARCHIVE_VERSION) {
      throw new ArchiveError(
        'unsupported',
        'This export was created by a newer version.'
      )
    }
    throw new ArchiveError('invalid', 'JSON export does not match its schema.')
  }

  const sessions = parsed.data.sessions.map(toArchiveSession)
  const projectIds = new Set(
    sessions
      .map((session) => session.conversation.projectId)
      .filter((id): id is string => Boolean(id))
  )
  return {
    version: parsed.data.version,
    exportedAt: parsed.data.exportedAt,
    sessions,
    projects: packLegacyProjects(projectIds),
  }
}

/**
 * Legacy JSON exports carry no project records, so each distinct source
 * project becomes a fresh synthetic group rather than merging with a local
 * project of the same id or name.
 */
function packLegacyProjects(projectIds: Set<string>): PlaygroundProject[] {
  const now = Date.now()
  return [...projectIds].map((id) => ({
    id,
    name: id,
    createdAt: now,
    updatedAt: now,
  }))
}

async function parseZipArchive(bytes: Uint8Array): Promise<ParsedArchive> {
  let entries: { name: string; data: Uint8Array }[]
  try {
    entries = await readZip(bytes)
  } catch (error) {
    if (error instanceof ZipError && error.code === 'unsupported') {
      throw new ArchiveError('unsupported-compression', error.message)
    }
    if (error instanceof ZipError && error.code === 'too-large') {
      throw new ArchiveError('too-large', error.message)
    }
    if (error instanceof ZipError) {
      throw new ArchiveError('invalid', error.message)
    }
    throw error
  }

  const manifestEntry = entries.find((entry) => entry.name === 'manifest.json')
  if (!manifestEntry) {
    throw new ArchiveError('invalid', 'Archive is missing its manifest.')
  }
  if (manifestEntry.data.byteLength > MAX_ARCHIVE_MANIFEST_BYTES) {
    throw new ArchiveError('too-large', 'Archive manifest is too large.')
  }
  const manifest = manifestSchema.safeParse(
    parseJson(decodeUtf8(manifestEntry.data))
  )
  if (!manifest.success) {
    throw new ArchiveError('invalid', 'Archive manifest is malformed.')
  }
  if (manifest.data.version > ARCHIVE_VERSION) {
    throw new ArchiveError(
      'unsupported',
      'This export was created by a newer version.'
    )
  }
  if (manifest.data.version !== ARCHIVE_VERSION) {
    throw new ArchiveError('unsupported', 'Unsupported archive version.')
  }

  const byName = new Map(entries.map((entry) => [entry.name, entry]))
  const seenIds = new Set<string>()
  const seenFiles = new Set<string>(['manifest.json'])
  const sessions: ArchiveSession[] = []
  for (const manifestSession of manifest.data.sessions) {
    if (!conversationFileNamePattern.test(manifestSession.file)) {
      throw new ArchiveError('invalid', 'Archive lists an invalid file name.')
    }
    if (seenFiles.has(manifestSession.file)) {
      throw new ArchiveError(
        'invalid',
        'Archive lists a duplicate session file.'
      )
    }
    seenFiles.add(manifestSession.file)
    const entry = byName.get(manifestSession.file)
    if (!entry) {
      throw new ArchiveError('invalid', 'Archive is missing a session file.')
    }
    if (seenIds.has(manifestSession.id)) {
      throw new ArchiveError('invalid', 'Archive lists a duplicate chat id.')
    }
    seenIds.add(manifestSession.id)
    const record = sessionRecordSchema.safeParse(
      parseJson(decodeUtf8(entry.data))
    )
    if (!record.success) {
      throw new ArchiveError('invalid', 'Archive session is malformed.')
    }
    if (record.data.id !== manifestSession.id) {
      throw new ArchiveError('invalid', 'Archive session id does not match.')
    }
    sessions.push(toArchiveSession(record.data))
  }
  if (seenFiles.size !== entries.length) {
    throw new ArchiveError('invalid', 'Archive contains unreferenced files.')
  }

  const projectIds = new Set<string>()
  const projects: PlaygroundProject[] = []
  for (const project of manifest.data.projects ?? []) {
    finiteTimestamp(project.createdAt)
    finiteTimestamp(project.updatedAt)
    if (projectIds.has(project.id)) {
      throw new ArchiveError('invalid', 'Archive lists a duplicate project.')
    }
    projectIds.add(project.id)
    projects.push({
      id: project.id,
      name: project.name.slice(0, MAX_PROJECT_NAME_CHARS),
      createdAt: project.createdAt,
      updatedAt: project.updatedAt,
    })
  }

  return {
    version: manifest.data.version,
    exportedAt: manifest.data.exportedAt,
    sessions,
    projects,
  }
}

/** Parse a `.zip` or legacy `.json` playground export. */
export async function parseSessionArchive(
  bytes: Uint8Array
): Promise<ParsedArchive> {
  if (bytes.byteLength > ZIP_MAX_FILE_BYTES) {
    throw new ArchiveError('too-large', 'Archive exceeds the file size limit.')
  }
  if (isZipBytes(bytes)) {
    return parseZipArchive(bytes)
  }
  return parseLegacyJson(decodeUtf8(bytes))
}
