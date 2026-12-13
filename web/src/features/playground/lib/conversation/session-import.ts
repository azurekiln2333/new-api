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
import type {
  Message,
  PlaygroundConversation,
  PlaygroundProject,
} from '../../types'
import {
  MAX_STORED_MESSAGES,
  MAX_STORED_MESSAGES_BYTES,
  STORAGE_VERSION,
} from '../storage/storage-schema'
import { createConversationId } from './conversation-utils'
import { ArchiveError, type ParsedArchive } from './session-archive'

export interface SessionImportPlan {
  conversations: PlaygroundConversation[]
  projects: PlaygroundProject[]
  /** New history keyed by the remapped conversation id. */
  messages: Map<string, Message[]>
  imported: number
  projectsCreated: number
}

function remapAttachmentIds(message: Message): Message {
  const versions = message.versions.map((version) => {
    if (!version.attachments || version.attachments.length === 0) {
      return { ...version, id: createConversationId() }
    }
    return {
      ...version,
      id: createConversationId(),
      // Keep descriptor metadata only; a fresh id prevents the imported record
      // from binding to live attachment bytes in the current tab.
      attachments: version.attachments.map((attachment) => ({
        ...attachment,
        id: createConversationId(),
      })),
    }
  })
  return {
    ...message,
    key: createConversationId(),
    versions,
  }
}

/**
 * Plan a safe import: every imported conversation, project, message, version
 * and attachment descriptor gets a fresh id, so nothing can collide with or
 * overwrite existing chats. Source timestamps and titles are preserved.
 */
export function planSessionImport(
  archive: ParsedArchive,
  existingProjects: PlaygroundProject[]
): SessionImportPlan {
  const projectIdMap = new Map<string, string>()
  const nextProjects = existingProjects.map((project) => ({ ...project }))

  const registerProject = (
    sourceId: string,
    name: string,
    createdAt: number,
    updatedAt: number
  ) => {
    if (projectIdMap.has(sourceId)) return
    const project: PlaygroundProject = {
      id: createConversationId(),
      name,
      createdAt,
      updatedAt,
    }
    projectIdMap.set(sourceId, project.id)
    nextProjects.push(project)
  }

  for (const project of archive.projects) {
    registerProject(
      project.id,
      project.name,
      project.createdAt,
      project.updatedAt
    )
  }

  const conversations: PlaygroundConversation[] = []
  const messages = new Map<string, Message[]>()

  for (const session of archive.sessions) {
    const source = session.conversation
    const id = createConversationId()
    const conversation: PlaygroundConversation = {
      id,
      title: source.title,
      createdAt: source.createdAt,
      updatedAt: source.updatedAt,
      configurationSnapshot: source.configurationSnapshot ?? {
        scope: 'playground',
        exportedAt: archive.exportedAt,
        model: session.model,
        parameters: session.parameters,
        parameterEnabled: session.parameterEnabled,
      },
      ...(source.archived === undefined ? {} : { archived: source.archived }),
      ...(source.titleCustom === undefined
        ? {}
        : { titleCustom: source.titleCustom }),
    }
    if (source.projectId) {
      // A source project absent from the manifest still becomes a fresh group
      // instead of binding an orphan to an unrelated local project.
      registerProject(
        source.projectId,
        source.projectId,
        source.createdAt,
        source.updatedAt
      )
      conversation.projectId = projectIdMap.get(source.projectId)
    }
    conversations.push(conversation)
    const history = session.messages.map(remapAttachmentIds)
    if (
      history.length > MAX_STORED_MESSAGES ||
      JSON.stringify({ version: STORAGE_VERSION, data: history }).length >
        MAX_STORED_MESSAGES_BYTES
    ) {
      throw new ArchiveError(
        'too-large',
        'Chat history exceeds browser storage limits.'
      )
    }
    messages.set(id, history)
  }

  return {
    conversations,
    projects: nextProjects,
    messages,
    imported: conversations.length,
    projectsCreated: nextProjects.length - existingProjects.length,
  }
}
