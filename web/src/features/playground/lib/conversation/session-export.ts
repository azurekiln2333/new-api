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
} from '../../types'

/** Export history without switching chats or flushing pending saves. */
export function downloadPlaygroundSessions(
  conversations: PlaygroundConversation[],
  getMessages: (conversationId: string) => Message[],
  config: PlaygroundConfig,
  parameterEnabled: ParameterEnabled
): void {
  if (conversations.length === 0) return

  const { model, ...parameters } = config
  // Channel pins are ephemeral and are not part of the saved configuration.
  delete parameters.channel_id
  const now = dayjs()
  const payload = {
    version: 1,
    exportedAt: now.toISOString(),
    // The playground stores one shared configuration, not historical settings
    // per chat. Mark its scope rather than claiming historical request values.
    configurationScope: 'playground',
    sessions: conversations.map((conversation) => ({
      ...conversation,
      messages: getMessages(conversation.id),
      model,
      parameters,
      parameterEnabled,
    })),
  }
  const filename = `playground-sessions-${now.format('YYYYMMDD-HHmmss')}.json`
  const blob = new Blob([JSON.stringify(payload, null, 2)], {
    type: 'application/json;charset=utf-8',
  })
  downloadBlob(filename, blob)
}
