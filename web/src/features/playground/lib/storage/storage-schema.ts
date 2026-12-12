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

import { REASONING_EFFORT_OPTIONS } from '../parameters/playground-parameters'

const reasoningEffortSchema = z.enum(
  REASONING_EFFORT_OPTIONS.map((option) => option.value)
)

export const STORAGE_VERSION = 1
export const MAX_STORED_MESSAGES = 100
export const MAX_STORED_MESSAGES_BYTES = 1024 * 1024
export const MAX_LOADED_MESSAGES_CHARS = 120_000
export const MAX_LOADED_MESSAGE_CHARS = 40_000
export const MAX_CONVERSATION_TITLE_CHARS = 80
export const MAX_PROJECT_NAME_CHARS = 80

export const playgroundConfigSchema = z.object({
  model: z.string().optional(),
  group: z.string().optional(),
  temperature: z.number().optional(),
  top_p: z.number().optional(),
  max_tokens: z.number().optional(),
  frequency_penalty: z.number().optional(),
  presence_penalty: z.number().optional(),
  seed: z.number().nullable().optional(),
  // Configs written before this field existed simply omit it, and the loader
  // falls back to the default value.
  reasoning_effort: reasoningEffortSchema.optional(),
  stream: z.boolean().optional(),
  web_search: z.boolean().optional(),
})

export const parameterEnabledSchema = z.object({
  temperature: z.boolean().optional(),
  top_p: z.boolean().optional(),
  max_tokens: z.boolean().optional(),
  frequency_penalty: z.boolean().optional(),
  presence_penalty: z.boolean().optional(),
  seed: z.boolean().optional(),
  reasoning_effort: z.boolean().optional(),
})

const messageRoleSchema = z.enum(['user', 'assistant', 'system'])
const messageStatusSchema = z.enum([
  'loading',
  'streaming',
  'complete',
  'error',
])

const attachmentSchema = z.object({
  id: z.string().min(1).max(128),
  filename: z.string().max(255),
  mediaType: z.string().max(64),
  size: z
    .number()
    .int()
    .min(0)
    .max(2 * 1024 * 1024),
})

const messageVersionSchema = z.object({
  id: z.string(),
  content: z.string(),
  // Zod strips unknown properties, so neither URLs nor encoded bytes persist.
  attachments: z.array(attachmentSchema).max(4).optional(),
})

const sourceSchema = z.object({
  href: z.string(),
  title: z.string(),
})

const reasoningSchema = z.object({
  content: z.string(),
  duration: z.number(),
  startedAt: z.number().optional(),
  completedAt: z.number().optional(),
  durationMs: z.number().optional(),
})

const messageSchema = z.object({
  key: z.string(),
  from: messageRoleSchema,
  versions: z.array(messageVersionSchema).min(1),
  createdAt: z.number().optional(),
  startedAt: z.number().optional(),
  completedAt: z.number().optional(),
  durationMs: z.number().optional(),
  sources: z.array(sourceSchema).optional(),
  reasoning: reasoningSchema.optional(),
  isReasoningStreaming: z.boolean().optional(),
  isReasoningComplete: z.boolean().optional(),
  isContentComplete: z.boolean().optional(),
  status: messageStatusSchema.optional(),
  errorCode: z.string().nullable().optional(),
})

export const messagesSchema = z.array(messageSchema)

export const conversationSchema = z.object({
  id: z.string().min(1),
  title: z.string(),
  createdAt: z.number(),
  updatedAt: z.number(),
  archived: z.boolean().optional(),
  titleCustom: z.boolean().optional(),
  projectId: z.string().min(1).optional(),
  configurationSnapshot: z
    .object({
      scope: z.literal('playground'),
      exportedAt: z.string(),
      model: z.string(),
      parameters: playgroundConfigSchema,
      parameterEnabled: parameterEnabledSchema,
    })
    .optional(),
})

export const projectSchema = z.object({
  id: z.string().min(1),
  name: z.string(),
  createdAt: z.number(),
  updatedAt: z.number(),
})

export const conversationIndexSchema = z.object({
  conversations: z.array(conversationSchema),
  activeId: z.string().nullable().optional(),
  // Chats written before projects existed simply have no entry here.
  projects: z.array(projectSchema).optional(),
})
