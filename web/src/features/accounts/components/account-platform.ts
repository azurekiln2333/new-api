export function canonicalPlatform(raw: string): string {
  const lower = raw.toLowerCase()
  if (lower === 'claude' || lower === 'anthropic') return 'anthropic'
  if (lower === 'codex' || lower === 'openai') return 'openai'
  return lower
}

export function formatPlatformLabel(platform: string): string {
  const canonical = canonicalPlatform(platform)
  if (canonical === 'anthropic') return 'Claude'
  if (canonical === 'openai') return 'Codex'
  return platform
}
