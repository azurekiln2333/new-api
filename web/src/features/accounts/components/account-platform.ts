/**
 * Maps an account platform onto the shared lobe icon key used by
 * `@/components/provider-badge` (`getLobeIcon`). The `.Color` variant matches
 * the channel type logo; unknown platforms fall back to the first letter of
 * their label inside `getLobeIcon`.
 */
const PLATFORM_ICON_KEYS: Record<string, string> = {
  anthropic: 'Claude',
  openai: 'OpenAI',
  gemini: 'Gemini',
  google: 'Google',
  azure: 'Azure',
  aws: 'Aws',
  bedrock: 'Aws',
  deepseek: 'DeepSeek',
  xai: 'XAI',
  mistral: 'Mistral',
  cohere: 'Cohere',
  ollama: 'Ollama',
  perplexity: 'Perplexity',
  openrouter: 'OpenRouter',
  qwen: 'Qwen',
  moonshot: 'Moonshot',
  minimax: 'Minimax',
  doubao: 'Doubao',
  volcengine: 'Volcengine',
  siliconflow: 'SiliconCloud',
  sub2api: 'Sub2API',
  sglang: 'SGLang',
  kimi: 'Kimi',
  antigravity: 'Antigravity',
  vertex: 'VertexAI',
}

const PLATFORM_LABELS: Record<string, string> = {
  anthropic: 'Claude',
  openai: 'Codex',
  kimi: 'Kimi',
  antigravity: 'Antigravity',
  gemini: 'Gemini',
  vertex: 'Vertex AI',
  xai: 'xAI',
  cnb: 'CNB',
  sub2api: 'Sub2API site',
  newapi: 'New API site',
}

/** Platforms a new credential can be created for in the console drawer. */
export const CREATABLE_PLATFORMS: readonly { value: string; label: string }[] =
  [
    { value: 'anthropic', label: 'Claude' },
    { value: 'openai', label: 'Codex' },
    { value: 'cnb', label: 'CNB' },
  ]

/** Platforms a check-in site account can be created for. */
export const SITE_ACCOUNT_PLATFORMS: readonly {
  value: 'sub2api' | 'newapi'
  label: string
}[] = [
  { value: 'sub2api', label: 'Sub2API site' },
  { value: 'newapi', label: 'New API site' },
]

export function canonicalPlatform(raw: string): string {
  const lower = (raw || '').toLowerCase()
  if (lower === 'claude' || lower === 'anthropic') return 'anthropic'
  if (lower === 'codex' || lower === 'openai') return 'openai'
  return lower
}

export function formatPlatformLabel(platform: string): string {
  const canonical = canonicalPlatform(platform)
  return PLATFORM_LABELS[canonical] ?? platform
}

/**
 * Icon keys whose `.Color` logo is drawn for a dark background only: Kimi's
 * glyph is a white-filled letter, invisible on a light theme. These use the
 * monochrome variant (`currentColor`) so they stay visible in both themes.
 */
const MONOCHROME_ICON_KEYS = new Set(['Kimi'])

/** Shared `ProviderBadge` icon key: `.Color` for dedicated logos, monochrome for dark-only glyphs, null for the first-letter fallback. */
export function platformIconKey(platform: string): string | null {
  const key = PLATFORM_ICON_KEYS[canonicalPlatform(platform)]
  if (!key) return null
  return MONOCHROME_ICON_KEYS.has(key) ? key : `${key}.Color`
}

/** Platforms always offered in the toolbar filter, even before data loads. */
export const KNOWN_PLATFORM_FILTERS: readonly string[] = [
  'anthropic',
  'openai',
  'cnb',
]
