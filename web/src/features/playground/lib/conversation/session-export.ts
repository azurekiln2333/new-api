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
import dayjs from 'dayjs'

import { downloadBlob } from '@/lib/download'

import type {
  Message,
  ParameterEnabled,
  PlaygroundConfig,
  PlaygroundConversation,
  PlaygroundProject,
} from '../../types'
import {
  createSessionArchiveBlob,
  type ArchiveSession,
} from './session-archive'

/**
 * Download the selected conversations as a single ZIP archive without
 * switching chats or flushing pending saves.
 */
export function downloadPlaygroundSessions(
  conversations: PlaygroundConversation[],
  getMessages: (conversationId: string) => Message[],
  projects: PlaygroundProject[],
  config: PlaygroundConfig,
  parameterEnabled: ParameterEnabled
): void {
  if (conversations.length === 0) return

  const { model, ...parameters } = config
  // Channel pins are ephemeral and are not part of the saved configuration.
  delete parameters.channel_id

  // The playground stores one shared configuration, not historical settings
  // per chat, so the archive marks that scope instead of claiming historical
  // request values.
  const sessions: ArchiveSession[] = conversations.map((conversation) => ({
    conversation,
    messages: getMessages(conversation.id),
    model: conversation.configurationSnapshot?.model ?? model,
    parameters: conversation.configurationSnapshot?.parameters ?? parameters,
    parameterEnabled:
      conversation.configurationSnapshot?.parameterEnabled ?? parameterEnabled,
  }))

  const now = dayjs()
  const filename = `playground-sessions-${now.format('YYYYMMDD-HHmmss')}.zip`
  downloadBlob(filename, createSessionArchiveBlob(sessions, projects))
}
