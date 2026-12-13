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
export type CCSwitchApiFormat =
  | 'anthropic'
  | 'openai_chat'
  | 'openai_responses'
  | 'gemini_native'

const ALL_FORMATS: readonly CCSwitchApiFormat[] = [
  'anthropic',
  'openai_chat',
  'openai_responses',
  'gemini_native',
]
const NON_GEMINI_FORMATS: readonly CCSwitchApiFormat[] = [
  'anthropic',
  'openai_chat',
  'openai_responses',
]
const GEMINI_FORMATS: readonly CCSwitchApiFormat[] = ['gemini_native']

// Keep the protocol matrix aligned with CC Switch deeplink/provider.rs. These
// are provider-import defaults, not a claim that every client supports every API.
export const CC_SWITCH_APPS = {
  claude: {
    label: 'Claude Code',
    apiFormat: 'anthropic',
    apiFormats: ALL_FORMATS,
    requiredModel: false,
  },
  codex: {
    label: 'Codex',
    apiFormat: 'openai_responses',
    apiFormats: NON_GEMINI_FORMATS,
    requiredModel: false,
  },
  gemini: {
    label: 'Gemini CLI',
    apiFormat: 'gemini_native',
    apiFormats: GEMINI_FORMATS,
    requiredModel: false,
  },
  'claude-desktop': {
    label: 'Claude Desktop',
    apiFormat: 'anthropic',
    apiFormats: ALL_FORMATS,
    requiredModel: false,
  },
  agy: {
    label: 'Antigravity CLI',
    apiFormat: 'gemini_native',
    apiFormats: GEMINI_FORMATS,
    requiredModel: false,
  },
  grokbuild: {
    label: 'Grok Build',
    apiFormat: 'openai_responses',
    apiFormats: NON_GEMINI_FORMATS,
    requiredModel: false,
  },
  opencode: {
    label: 'OpenCode',
    apiFormat: 'openai_chat',
    apiFormats: ALL_FORMATS,
    // Import creates a new provider ID. CC Switch cannot activate a new
    // OpenCode provider without at least one model in its live definition.
    requiredModel: true,
  },
  openclaw: {
    label: 'OpenClaw',
    apiFormat: 'openai_chat',
    apiFormats: ALL_FORMATS,
    requiredModel: false,
  },
  hermes: {
    label: 'Hermes',
    apiFormat: 'openai_chat',
    apiFormats: NON_GEMINI_FORMATS,
    requiredModel: false,
  },
  pi: {
    label: 'Pi',
    apiFormat: 'openai_chat',
    apiFormats: ALL_FORMATS,
    requiredModel: true,
  },
  mcode: {
    label: 'MiniMax Code',
    apiFormat: 'openai_chat',
    apiFormats: NON_GEMINI_FORMATS,
    requiredModel: true,
  },
  kimi: {
    label: 'Kimi',
    apiFormat: 'openai_chat',
    apiFormats: ALL_FORMATS,
    requiredModel: true,
  },
  dsh: {
    label: 'DeepSeek Harness',
    apiFormat: 'openai_chat',
    apiFormats: NON_GEMINI_FORMATS,
    requiredModel: true,
  },
  omp: {
    label: 'OMP',
    apiFormat: 'openai_chat',
    apiFormats: ALL_FORMATS,
    requiredModel: true,
  },
} as const

export type CCSwitchApp = keyof typeof CC_SWITCH_APPS

export function requiresCCSwitchModel(
  app: CCSwitchApp,
  apiFormat: CCSwitchApiFormat,
  models: Record<string, string> = {}
): boolean {
  if (CC_SWITCH_APPS[app].requiredModel) return true
  // Desktop can map all families to the first supplied model. A family alias
  // therefore satisfies its non-Anthropic import even without Primary Model.
  return (
    app === 'claude-desktop' &&
    apiFormat !== 'anthropic' &&
    !['haikuModel', 'sonnetModel', 'opusModel'].some((field) =>
      Boolean(models[field]?.trim())
    )
  )
}

export function buildCCSwitchURL(options: {
  app: CCSwitchApp
  apiFormat: CCSwitchApiFormat
  name: string
  models: Record<string, string>
  apiKey: string
  serverAddress: string
}): string {
  const server = new URL(options.serverAddress)
  if (
    !['https:', 'http:'].includes(server.protocol) ||
    server.username ||
    server.password
  ) {
    throw new Error('Invalid API address')
  }
  // ServerAddress can already be an OpenAI base. Strip only its terminal API
  // version, leaving any gateway prefix intact for the native formats.
  server.pathname = server.pathname
    .replace(/\/+$/, '')
    .replace(/\/(?:v1|v1beta)$/i, '')
  server.hash = ''
  server.search = ''
  const homepage = server.toString().replace(/\/$/, '')
  const config = CC_SWITCH_APPS[options.app]
  if (!config.apiFormats.some((format) => format === options.apiFormat)) {
    throw new Error('Invalid API format')
  }
  // OpenCode's Anthropic SDK expects /v1 in its base; Claude Code, Desktop,
  // Hermes and Pi append that version themselves. Preserve gateway prefixes.
  const versioned =
    options.apiFormat === 'openai_chat' ||
    options.apiFormat === 'openai_responses' ||
    (options.app === 'opencode' && options.apiFormat === 'anthropic')
  let endpoint = versioned ? `${homepage}/v1` : homepage
  // These Gemini SDKs treat baseUrl as already versioned, unlike Gemini CLI
  // and CC Switch's native-to-native router, which append /v1beta themselves.
  if (
    options.apiFormat === 'gemini_native' &&
    ['opencode', 'openclaw', 'pi', 'omp'].includes(options.app)
  ) {
    endpoint = `${homepage}/v1beta`
  }
  const key = options.apiKey.trim()
  if (!key) throw new Error('API key is required')
  if (!options.name.trim()) throw new Error('Please enter a name')
  if (
    requiresCCSwitchModel(options.app, options.apiFormat, options.models) &&
    !options.models.model?.trim()
  ) {
    throw new Error('Please select a primary model')
  }

  const params = new URLSearchParams({
    resource: 'provider',
    app: options.app,
    name: options.name.trim(),
    endpoint,
    apiKey: key.startsWith('sk-') ? key : `sk-${key}`,
    apiFormat: options.apiFormat,
    homepage,
    enabled: 'true',
  })
  const modelKeys =
    options.app === 'claude' || options.app === 'claude-desktop'
      ? ['model', 'haikuModel', 'sonnetModel', 'opusModel']
      : ['model']
  for (const field of modelKeys) {
    const value = options.models[field]?.trim()
    if (value) params.set(field, value)
  }
  return `ccswitch://v1/import?${params.toString()}`
}
