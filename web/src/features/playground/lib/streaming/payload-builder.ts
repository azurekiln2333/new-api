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
  ChatCompletionRequest,
  Message,
  PlaygroundConfig,
  ParameterEnabled,
} from '../../types'
import {
  ATTACHMENT_UNAVAILABLE,
  resolveAttachment,
  validateMessageAttachments,
} from '../input/playground-attachments'
import { formatMessageForAPI, isValidMessage } from '../message/message-utils'

/**
 * Build API request payload from messages and config
 */
export function buildChatCompletionPayload(
  messages: Message[],
  config: PlaygroundConfig,
  parameterEnabled: ParameterEnabled
): ChatCompletionRequest {
  // Count every attachment occurrence actually resent, not only the new draft.
  const validMessages = messages.filter(isValidMessage)
  validateMessageAttachments(validMessages)
  const processedMessages = validMessages.map((message) => {
    const formatted = formatMessageForAPI(message)
    const attachments = message.versions[0]?.attachments ?? []
    if (attachments.length === 0) return formatted
    formatted.content = [{ type: 'text', text: message.versions[0].content }]
    for (const attachment of attachments) {
      const dataUrl = resolveAttachment(attachment, true)
      if (!dataUrl) throw new Error(ATTACHMENT_UNAVAILABLE)
      formatted.content.push(
        attachment.mediaType.startsWith('image/')
          ? { type: 'image_url', image_url: { url: dataUrl } }
          : {
              type: 'file',
              file: { filename: attachment.filename, file_data: dataUrl },
            }
      )
    }
    return formatted
  })

  const payload: ChatCompletionRequest = {
    model: config.model,
    group: config.group,
    messages: processedMessages,
    stream: config.stream,
  }

  if (config.channel_id !== undefined && config.channel_id > 0) {
    payload.channel_id = config.channel_id
  }

  if (config.web_search) {
    payload.web_search_options = { search_context_size: 'medium' }
  }

  if (parameterEnabled.temperature) {
    payload.temperature = config.temperature
  }

  if (parameterEnabled.top_p) {
    payload.top_p = config.top_p
  }

  if (parameterEnabled.max_tokens) {
    payload.max_tokens = config.max_tokens
  }

  if (parameterEnabled.frequency_penalty) {
    payload.frequency_penalty = config.frequency_penalty
  }

  if (parameterEnabled.presence_penalty) {
    payload.presence_penalty = config.presence_penalty
  }

  if (parameterEnabled.seed && config.seed !== null) {
    payload.seed = config.seed
  }

  if (parameterEnabled.reasoning_effort) {
    payload.reasoning_effort = config.reasoning_effort
  }

  return payload
}
