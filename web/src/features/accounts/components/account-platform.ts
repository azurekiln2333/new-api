/**
 * Shared account-platform presentation helpers for the unified credentials
 * view. Keep this module free of feature-specific imports so the list, cards,
 * details dialog and toolbar filters all agree on one canonical label.
 */
const PLATFORM_LABELS: Record<string, string> = {
  anthropic: 'Claude',
  openai: 'Codex',
  cnb: 'CNB',
}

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

/** Platforms always offered in the toolbar filter, even before data loads. */
export const KNOWN_PLATFORM_FILTERS: readonly string[] = [
  'anthropic',
  'openai',
  'cnb',
]
